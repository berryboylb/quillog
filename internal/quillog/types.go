package quillog

import (
	"os"
	"sync"
)

// Quillog is the core database struct.
// It holds everything needed to read, write, and track data.
// Think of it as the "handle" to your database — one per open database file.
type Quillog struct {
	// Path is the absolute or relative path to the .db file on disk.
	// Example: "/var/data/myapp.db"
	Path string

	// file is the open OS file handle. Kept open for the lifetime of the process
	// so we avoid the overhead of opening and closing on every operation.
	// Opened with O_APPEND | O_RDWR | O_CREATE flags.
	File *os.File 

	// keydir is the in-memory index. Maps every live key to its location on disk.
	// This entire map lives in RAM. A lookup here is nanoseconds.
	// If a key is not in this map, it does not exist in the database — period.
	// We do NOT go to disk to check. The map is the truth for existence.
	Keydir map[string]KeydirEntry 

	// mu is a read-write mutex for concurrency safety.
	// Multiple goroutines can read (GET) at the same time.
	// Only one goroutine can write (SET/DELETE) at a time.
	Mu sync.RWMutex 

	// currentOffset tracks the byte position at the end of the file.
	// After every write, we advance this by the number of bytes written.
	// This is how we know the offset to store in the keydir for each new entry.
	CurrentOffset int64 

	// stopReaper is a channel that signals the background expiry goroutine to stop.
    // Close() closes this channel, which the goroutine detects and exits cleanly.
    // Without this, the goroutine runs forever even after the database is closed —
    // that is a goroutine leak.
    stopReaper chan struct{}
}

// KeydirEntry is what the in-memory index stores for each live key.
// It does NOT store the value — only where to find it on disk.
// Keeping values off RAM is what allows quillog to store datasets larger than RAM.
type KeydirEntry struct {
	// Offset is the byte position in the file where this entry's value begins.
	Offset int64

	// Size is how many bytes to read from Offset to get the full value.
	Size int32

	// ExpiresAt is a Unix timestamp. Zero means the key never expires.
	// Checked on every GET — if time.Now() is past this, treat as not found.
	ExpiresAt int64
}

// QuillogSetOptions carries optional metadata for a SET operation.
type QuillogSetOptions struct {
	ExpiresIn int // is a duration after which this key is considered dead.
	// Example: 5 * time.Minute
	// Zero value means the key lives forever.
	// time.Duration  ← will live here
}
