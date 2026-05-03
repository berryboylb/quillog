# Quillog

Quillog is a file-based key-value store inspired by the Bitcask storage model.
It uses an append-only log file on disk for durability and an in-memory hash map
(the "keydir") for fast O(1) lookups.