//go:build treeproto

// Package treeproto is a throwaway prototype and measurement harness for a
// Git-style tree storage on postgres (immutable per-project directory
// listings, shared file contents and content chunk lists) compared with
// today's tree_nodes / files / file_chunks layout.
//
// Everything lives in test files: nothing here is linked into a binary, it
// adds no migration and is not a sqlc input. The proposed tables are created
// in a private schema (tp) of a scratch database by the harness itself. Run
// it with NIPA_TREEPROTO_DSN pointing at a scratch postgres database, see
// bench_test.go. Delete the directory to remove the prototype.
//
// Enterprise Edition: see ee/LICENSE.
package treeproto
