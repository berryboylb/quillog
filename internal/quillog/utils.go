package quillog

import (
	"encoding/binary"
	"io"
	"os"
)

func replayLog(file *os.File, keydir map[string]KeydirEntry) (int64, error) {

	// We start at the very beginning of the file — byte zero.
	// This variable tracks where we are on the "road" at all times.
	// Every time we read bytes, we move offset forward by exactly how many we read.
	offset := int64(0)

	for {
		// ── STEP 1: Read the header ──────────────────────────────────────────
		// The header is always exactly headerSize (17) bytes.
		// We read it into a fixed-size buffer.
		// If we get io.EOF here, it means we've reached the end of the file
		// cleanly — replay is complete, this is not an error.
		// If we get any other error, something is wrong (corrupted file, disk
		// issue) and we return it.
		header := make([]byte, headerSize) // headerSize = 17, defined in format.go
		_, err := file.ReadAt(header, offset)
		if err == io.EOF {
			break // clean end of file — we are done
		}
		if err != nil {
			return 0, err
		}

		// ── STEP 2: Decode the header fields ────────────────────────────────
		// encoding/binary reads multi-byte integers from a byte slice.
		// BigEndian means the most significant byte comes first —
		// this is the standard network/file byte order.
		//
		// header layout:
		//   bytes 0–3:   key_len    (int32)
		//   bytes 4–7:   value_len  (int32)
		//   byte  8:     flags      (uint8)
		//   bytes 9–16:  expires_at (int64)
		keyLen   := int32(binary.BigEndian.Uint32(header[0:4]))
		valueLen := int32(binary.BigEndian.Uint32(header[4:8]))
		flags    := header[8]
		expiresAt := int64(binary.BigEndian.Uint64(header[9:17]))

		// ── STEP 3: Read the key ─────────────────────────────────────────────
		// We now know exactly how many bytes the key occupies: keyLen.
		// It starts immediately after the header.
		keyBytes := make([]byte, keyLen)
		_, err = file.ReadAt(keyBytes, offset+headerSize)
		if err != nil {
			return 0, err
		}
		key := string(keyBytes)

		// ── STEP 4: Calculate where the value lives on disk ──────────────────
		// We do NOT read the value. We only record its location.
		// This is the entire point: values stay on disk, only their address
		// lives in RAM. GET will seek here later when a caller asks for it.
		//
		//   value starts at: current offset + header (17) + key (keyLen)
		//   value is:        valueLen bytes long
		valueOffset := offset + headerSize + int64(keyLen)

		// ── STEP 5: Apply this entry to the keydir ───────────────────────────
		// Check the tombstone bit (bit 0 of flags).
		// A tombstone means this key was deleted — remove it from keydir.
		// Otherwise, upsert the keydir. If this key appeared before,
		// this newer entry simply overwrites it — that is how updates work.
		isTombstone := flags&0x01 != 0

		if isTombstone {
			// This entry is a delete. Wipe it from the keydir.
			// The old value bytes are now orphaned on disk until compaction.
			delete(keydir, key)
		} else {
			keydir[key] = KeydirEntry{
				Offset:    valueOffset,
				Size:      valueLen,
				ExpiresAt: expiresAt,
			}
		}

		// ── STEP 6: Advance offset to the next entry ─────────────────────────
		// Total size of this entry = header + key + value.
		// This is pure arithmetic — no scanning, no searching.
		// After this line we are standing at the exact start of the next entry.
		offset += headerSize + int64(keyLen) + int64(valueLen)
	}

	// offset is now sitting at the end of the file.
	// We return it so NewQuillog can set currentOffset = this value,
	// meaning the next SET will append starting exactly here.
	return offset, nil
}