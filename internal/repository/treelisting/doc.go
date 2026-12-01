// Package treelisting is the binary encoding of one directory listing: the
// entries of a single directory, as a future trees.entries column will hold
// them (one immutable row per distinct directory content, shared by every
// commit and every path holding that content).
//
// GROUNDWORK: no storage uses this format yet. Today's server still stores
// tree_nodes / files / file_chunks rows; the codec lands first so the storage
// change can be reviewed on its own.
//
// The package is pure (it imports internal/domain only) so the free sqlite
// repositories and the enterprise postgres ones share one implementation.
//
// # What a listing holds
//
// A listing is a list of entries sorted bytewise by name, names unique across
// files and sub-directories together. An entry is either
//
//   - a sub-directory: name, mode, child tree id, child tree hash; or
//   - a file: name, raw stored mode, content id, file hash, size in bytes,
//     binary flag and encoding (the files.encoding values, "raw", "zstd" or any
//     other string, the empty one included).
//
// The listing does not define the tree hash: internal/treehash stays the
// authority. Everything treehash.TreeHash covers (names, file hashes and mode
// classes, sub-directory hashes) is in a listing, and so is everything readers
// return today that the hash does not cover (raw mode, size, binary flag,
// encoding, directory mode).
//
// # Name validity
//
// The codec owns structure only: a name must be non-empty and hold no '/',
// and names must be strictly increasing. The semantic rules
// (domain.ValidatePathSegment: ".", "..", '\\', NUL, the metadata directory,
// case-fold collisions) are the caller's, enforced where names are admitted
// (push validation): the codec has to store every tree the server holds,
// including names admitted under older rules. Names may hold any other bytes,
// non-UTF-8 included, and have no length limit beyond the input.
//
// # Wire layout, version 1
//
// All integers are unsigned LEB128 varints in their minimal form ("uvarint"),
// except the restart offsets, which are fixed 4-byte little endian.
//
//	listing  = version count entry* restart*
//	version  = 0x01                       (1 byte)
//	count    = uvarint                    number of entries
//	entry    = tag shared suffixLen suffix mode id hash [file fields]
//	tag      = 1 byte
//	           bit 0     kind: 0 file, 1 directory
//	           bit 1     binary flag (files only)
//	           bits 2..7 encoding code (files only): 0 "raw", 1 "zstd",
//	                     63 other (spelled out, see below), 2..62 reserved
//	           a directory's bits 1..7 are zero
//	shared   = uvarint   bytes the name shares with the previous name
//	suffixLen= uvarint   >= 1
//	suffix   = suffixLen bytes; name = previous[:shared] + suffix
//	mode     = uvarint   raw stored mode
//	id       = uvarint   child tree id (directory) or content id (file), <= MaxInt64
//	hash     = 32 bytes  child tree hash or file hash
//	file fields (files only):
//	size     = uvarint   size in bytes, <= MaxInt64
//	encLen encName       only when the encoding code is 63: uvarint length and
//	                     the bytes; never "raw" or "zstd", which have codes
//	restart  = 4 bytes LE, offset of entry 16*j (j = 1, 2, ...) from the
//	           first entry's tag; there are (count-1)/16 of them (none for an
//	           empty listing or one of 16 entries or fewer)
//
// Names are front-coded: neighbours in a sorted listing share prefixes. Every
// 16th entry (a restart point, entry 0 included) has shared = 0 and so carries
// its whole name, which lets Find binary-search the restart points and decode
// at most 16 entries instead of the whole listing. The restart table costs 4
// bytes per 16 entries plus the prefix the restart names repeat.
//
// # Invariants (enforced by Encode and by every decode)
//
//   - names non-empty, no '/', strictly increasing bytewise;
//   - shared is the longest common prefix with the previous name (0 at restart
//     points), so a suffix never repeats a shared byte;
//   - mode, id and size fit in int64 (and mode in int), never negative;
//   - a directory has no size, binary flag or encoding;
//   - varints are minimal, nothing follows the restart table, and restart
//     offsets point exactly at the entries they name.
//
// Together these make the encoding canonical: a listing has exactly one
// encoding, so Encode is deterministic and Decode accepts only bytes Encode
// produces. Decoding is strict and safe on hostile input: any violation is an
// error wrapping ErrCorrupt, never a panic, and no allocation is sized by an
// untrusted length beyond what the input bytes can hold.
//
// # Compatibility
//
// Version 1 is frozen: a new layout (for example a paged one, where a huge
// directory is split into pages referenced from a small root listing) gets a
// new version byte and never changes version 1. Decoders report an unknown
// version byte as *UnsupportedVersionError, distinct from corruption, so a
// reader can tell "newer format" from "damaged row". The golden test pins the
// bytes of a small listing.
package treelisting
