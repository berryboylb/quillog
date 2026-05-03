package quillog

// ─────────────────────────────────────────────
// ON-DISK ENTRY FORMAT
// ─────────────────────────────────────────────
// Every entry written to the log file has this exact layout:
//
//  HEADER (always 17 bytes, fixed):
//  ┌────────────┬─────────────┬────────┬──────────────┐
//  │ key_len    │ value_len   │ flags  │ expires_at   │
//  │ int32 (4B) │ int32 (4B)  │ uint8  │ int64 (8B)   │
//  └────────────┴─────────────┴────────┴──────────────┘
//
//  BODY (variable length):
//  ┌──────────────────┬───────────────────┐
//  │ key  (key_len B) │ value (val_len B) │
//  └──────────────────┴───────────────────┘
//
//  Total entry size = 17 + key_len + value_len
//
//  FLAGS byte:
//    bit 0 (0x01) = tombstone. value_len will be 0. On replay, DELETE from keydir.
//    bit 1 (0x02) = has expiry. expires_at holds Unix nanoseconds.
//    bits 2-7     = reserved, always 0 for now.
//
//  KEYDIR entry points to the START of the value, not the start of the entry:
//    Offset = entry_start + 17 + key_len
//    Size   = value_len
//
// ─────────────────────────────────────────────

const headerSize = 17 // 4 + 4 + 1 + 8