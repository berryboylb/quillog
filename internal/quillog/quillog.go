package quillog

import (
	"errors"
	"fmt"
	"os"
	"time"
)

// quillog is a file-based key-value store inspired by the Bitcask storage model.
// It uses an append-only log file on disk for durability and an in-memory hash map
// (the "keydir") for fast O(1) lookups. Every GET is at most one disk seek + one read.
// Every SET is one sequential disk append — the fastest possible disk operation.
//
// The two layers:
//   RAM  → the keydir (map of key → where the value lives on disk)
//   DISK → the append-only log file (the source of truth)
//
// On startup, the log file is replayed from top to bottom to rebuild the keydir in RAM.
// This means startup time scales with file size — an important tradeoff to understand.

// NewQuillog opens (or creates) a database at the given path.
// This is more than a constructor — it does real work:
//  1. Opens or creates the file on disk
//  2. Replays the entire file from byte 0 to rebuild the keydir in RAM
//     (last entry for any key wins — this is how updates and deletes are resolved)
//  3. Sets currentOffset to the end of the file, ready for new appends
//  4. Starts the background expiry reaper goroutine
//
// Returns a ready-to-use *Quillog or an error if the file cannot be opened.
func NewQuillog(path string) (*Quillog, error) {
	// deal with empty string path
	if path == "" {
		return nil, errors.New("path cannot be empty string")
	}

	// Open path in append and read-write mode; create it if missing.
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_RDWR, 0644)
	if err != nil {
		return nil, fmt.Errorf("quillog: failed to open database file: %w", err)
	}

	keydir := make(map[string]KeydirEntry)
	
	// rebuild the entire file into memory hashmap
	currentOffset, err := replayLog(file, keydir)
	if err != nil {
		file.Close() // clean up the open handle before returning
		return nil, fmt.Errorf("quillog: failed to replay log: %w", err)
	}

	q := &Quillog{
		Path:          path,
		File:          file,
		Keydir:        keydir,
		CurrentOffset: currentOffset,
		stopReaper:    make(chan struct{}),
	}

	// Start the background goroutine that actively removes expired keys.
	// It receives a channel so we can signal it to stop cleanly on Close().
	go q.reapExpiredKeys()

	return q, nil
}

// reapExpiredKeys runs in the background and actively removes expired keys.
// It wakes up every 5 seconds, scans the keydir, and deletes any entry whose
// ExpiresAt has passed.
//
// Two reasons this exists alongside the lazy expiry check in Get:
//   1. Keys that are never read again would stay in RAM forever without this.
//   2. This keeps the keydir lean — important for memory usage over time.
//
// It stops when Close() closes the stopReaper channel, which makes the select
// fall into the second case and the function returns, ending the goroutine.
func (q *Quillog) reapExpiredKeys() {
	// ticker fires every 5 seconds — tunable, but 5s is a sensible default.
	// Too frequent wastes CPU scanning a potentially large keydir.
	// Too infrequent means expired keys linger in RAM longer than expected.
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop() // always clean up the ticker when this function exits

	for {
		select {
		case <-ticker.C:
			// Ticker fired — time to scan for expired keys.
			// We take a write lock because we are modifying the keydir.
			now := time.Now().UnixNano()

			q.Mu.Lock()
			for key, entry := range q.Keydir {
				// ExpiresAt == 0 means the key lives forever — skip it.
				// ExpiresAt > 0 and in the past means it has expired — remove it.
				if entry.ExpiresAt != 0 && now > entry.ExpiresAt {
					delete(q.Keydir, key)
				}
			}
			q.Mu.Unlock()

		case <-q.stopReaper:
			// Close() closed this channel — time to exit cleanly.
			// Returning here ends the goroutine. No leak.
			return
		}
	}
}

// Set writes a key-value pair to the database.
// If the key already exists, this is also an UPDATE — no separate update method needed.
// In an append-only model, a newer entry for the same key simply supersedes the old one.
// The keydir is updated to point to the new offset. The old bytes are orphaned until compaction.
//
// Internal write order (order matters for crash safety):
//  1. Acquire exclusive write lock
//  2. Encode the entry to bytes: [key_len][value_len][flags][expires_at][key][value]
//  3. Append encoded bytes to the file
//  4. Call file.Sync() to flush the OS buffer to physical disk — now it's durable
//  5. Update the keydir in RAM with the new offset and size
//  6. Release the lock
//
// Why Sync() before updating the keydir?
// If we update the keydir first and then crash before Sync(), RAM says the key exists
// but disk doesn't have it. Sync first — then update the index. Always.
func (c *Quillog) Set(key string, payload interface{}, options QuillogSetOptions) (bool, error) {
	return true, nil
}

// Get retrieves the value for a key.
// This is a two-step operation:
//  1. Check the keydir in RAM (nanoseconds) — if not found, return false immediately, no disk access
//  2. If found, check expiry — if expired, treat as not found (lazy expiry)
//  3. Seek to the stored offset in the file and read exactly Size bytes (one disk read)
//  4. Decode bytes back into the original value
//  5. Return the value
//
// We use a read lock here — multiple GETs can run simultaneously.
// The value is returned as interface{} because quillog is type-agnostic at storage level.
// Type assertion is the caller's responsibility: val.(string), val.([]byte), etc.
func (c *Quillog) Get(key string) (interface{}, bool) {
	return nil, false
}

// Delete marks a key as deleted.
// IMPORTANT: this does NOT remove bytes from the file. You cannot efficiently
// punch holes in the middle of an append-only log.
// Instead, it writes a TOMBSTONE entry — a special record that means "this key is gone."
// The keydir entry for this key is removed from RAM immediately.
// The orphaned bytes (original value + tombstone) are reclaimed during compaction.
//
// Why tombstones? Because if we only deleted from the keydir and crashed,
// on replay the key would come back to life. The tombstone on disk makes
// the deletion durable across restarts.
func (c *Quillog) Delete(key string) (bool, error) {
	return true, nil
}

// ClearAll wipes the entire database.
// The fast path here is: don't zero out the file byte by byte.
// Instead:
//  1. Acquire the write lock
//  2. Truncate the file to 0 bytes (one OS syscall — nearly instant regardless of file size)
//  3. Reset currentOffset to 0
//  4. Replace the keydir with a new empty map
//  5. Release the lock
//
// To the caller this is instant. The OS handles the truncation at the filesystem level.
// A new empty database file is now ready for writes.
func (c *Quillog) ClearAll() (bool, error) {
	return true, nil
}

// Close cleanly shuts down the database.
// You will need this — it is missing from your original design.
// Responsibilities:
//  1. Stop the background expiry reaper goroutine
//  2. Call file.Sync() one final time to flush any buffered writes
//  3. Close the file handle
//
// Failing to call Close() risks data loss on program exit.
// This follows the same pattern as sql.DB.Close() or os.File.Close().
func (c *Quillog) Close() error {
	return nil
}

// --- Background Goroutine (not a public method, runs inside NewQuillog) ---
//
// reapExpiredKeys is a goroutine started at open time.
// It runs on a ticker (e.g., every 30 seconds) and scans the keydir
// for entries whose ExpiresAt has passed, then deletes them.
// This is the ACTIVE expiry path. The GET method also does LAZY expiry
// (checking on read). Both are needed:
//   - Lazy expiry: free, but expired keys linger in RAM until accessed
//   - Active expiry: cleans up keys that are never read again
//
// This is exactly how Redis handles TTL — both lazy and active expiry together.
