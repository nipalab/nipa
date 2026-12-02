# Nipa Performance & Capacity

Benchmarks, load scenarios and SaaS capacity planning for both editions.
This doc defines what to measure, how to reproduce it, and which numbers a
release must ratify; it complements `docs/OBSERVABILITY.md` (what the server
exposes) and `docs/CLOUD_STORAGE_QUOTA.md` (metering).

**Status:** harness implemented (2026-10-15) — upload bench, clone bench,
GB-scale memory check, package micro-benchmarks and the `tests/load` scenarios
all run today. SLO targets and the capacity envelope are **proposals to
ratify before v0.1.0**; the baseline table at the bottom is filled by the
release run.

**Scope decisions:**

- Client-side measurement first: the benches drive the real client usecase
  graph (chunking, transfer limiter, materialization), not a synthetic HTTP
  load generator, because that is what users experience.
- The free `nipad` is deliberately single-instance SQLite; its ceiling is a
  documented envelope, not a scalability target.
- SaaS shape = `nipad-ee` (postgres + S3) behind a TLS reverse proxy, N pods,
  one postgres cluster and one S3 bucket. Capacity work targets that shape.
- CDN/edge caching and per-tenant request rate limiting are post-beta.

## Current state (audit)

| Area | State |
|---|---|
| Upload bench | `internal/e2e/bench_test.go` `TestEndToEnd_UploadThroughput` — `make bench-upload mb=512`, text/binary/packed, logs MiB/s, encoding, chunk/put counts |
| Download bench | `TestEndToEnd_CloneThroughput` — `make bench-download mb=512`, times a fresh clone plus a no-op update |
| GB-scale check | `TestEndToEnd_GBScaleMemoryCeiling` — `make bench-scale gb=2`, pushes + clones one N-GiB file and asserts peak heap growth stays below the file size (streaming, not buffering) |
| Fuzzing | `make fuzz FUZZTIME=1m` — chunker encode/decode round trip, Myers edit script, text merge identities, ignore matcher, `ParseNipaUrl`; seeds run in every `go test` |
| Micro-benchmarks | `internal/chunker`, `internal/diff`, `internal/treehash` — `make bench-unit` (encode, Myers diff, tree hashing) |
| Load scenarios | `tests/load` — `make load-test args='-scenario push|clone|mixed ...'`, see `tests/load/README.md` |
| Transfer tuning | Client adaptive limiters per direction: uploads 16 → range [4, 64], downloads 64 → range [4, 256]; hold on flat throughput, cut on errors or a drop below 70% of the recent best; pinned by `NIPA_UPLOAD_WORKERS` / `uploadWorkers` and `NIPA_DOWNLOAD_WORKERS` / `downloadWorkers` (`internal/client/grpc/transfer.go`) |
| Big-repo hygiene | `SaveTree` diffs against the stored rows and writes only the difference (~20 ms for 10k files and 5 changes, see "Wide-tree scale"), `stat_cache` keeps status/diff off the file system |
| Metrics | Request-duration histograms, DB-pool gauges/waits, chunk ops/bytes, verify failures (`docs/OBSERVABILITY.md`) |
| Postgres pool | Bounded by `DATABASE_MAX_OPEN_CONNS` (default 32, idle = open) and `DATABASE_CONN_MAX_LIFETIME_SECONDS`/`_IDLE_TIME_SECONDS` (`docs/POSTGRES.md`); per-deployment sizing still to be measured |
| Rate limiting | Token buckets per IP / account / user, memory or Redis store (`docs/RATE_LIMIT.md`) |

## Benchmarks

Run these on the release machine and paste the output into the release notes /
baseline table. They are skipped unless the env var is set, so CI stays fast.

| Target | What it measures | Baseline run |
|---|---|---|
| `make bench-upload mb=512` | hash+encode+presign+PUT+confirm for one 512 MiB file per class | release commit |
| `make bench-download mb=512` | manifest + chunk download + materialization (fresh clone) and a no-op update | release commit |
| `make bench-scale gb=2` | one 2 GiB binary: push/clone rates + peak heap vs file size | release commit |
| `make bench-unit` | chunker encode (text/packed/unknown), Myers diff, tree hash throughput | release commit |
| `make bench-scale-files files=10000` | wide-tree scale on SQLite: initial and one-file push, recursive manifest, commit and merge-request diff, clone, `ApplyPush` alone, `SaveTree` with 5 changes | per change that touches these paths |
| `make bench-scale-files-ee files=10000` | the same push/manifest/diff scenario and `ApplyPush` on postgres + MinIO (Docker); `NIPA_BENCH_LATENCY=500us` adds a one-way delay in front of postgres | per change that touches these paths |
| `make bench-small-change files=100000` | client-side cost of `nipa add` and of the local side of `nipa push` for one changed file in a working copy of N tracked text files (real localrepo, stubbed server; median of `NIPA_BENCH_RUNS`, default 5, with the costliest local calls) | per change that touches add, push or the post-push prune |
| `make bench-small-update files=100000` | `nipa update` and `nipa switch` across a handful of changed files in a clone of N files (1,676 directories), through a real server over loopback: a client without delta manifests vs the shipped one, unforced and forced, each split into time inside server calls and client-local time (median of `NIPA_BENCH_RUNS`, default 5) | per change that touches update, switch or the manifest paths |
| `go test ./internal/repository/sqlite -run '^$' -bench 'BenchmarkPush_OneFile\|BenchmarkImport_History'` | one-file push (usecase + sqlite repository) into a 63-file leaf and into a flat directory of 10,000 files, without and with a tree cache (`/cache`); one imported commit of 5 changed files on a 4,000-file tree | per change that touches the push write path |
| `make bench-manifest` | one full recursive manifest of a 1,649-directory / ~97.6k-file tree, per-directory walk vs the level-batched loader: Go benchmark on SQLite, then a timed harness on postgres (Docker) | per change that touches manifest loading or the tree queries |

Expected shape (loopback, modern laptop): encode is roughly 0.5–1 GiB/s for
packed/unknown binaries and BLAKE3 ~4 GiB/s, so network and disk dominate; the
material numbers to compare across releases are MiB/s and peak heap in
`bench-scale`. Always re-run with the same `NIPA_BENCH_WORKERS` when comparing.

### Wide-tree scale (10 directories, 10k single-chunk text files)

Baselines recorded 2026-11-02 on a Ryzen 7 6800H laptop, loopback, postgres 17
and MinIO in local containers. Use them to judge changes to the push write
path, manifest loading, diffs and `SaveTree`; the scenarios push all files,
then change one file inside a 1000-file directory.

| Step | SQLite (`nipad`) | Postgres + MinIO (`nipad-ee`) |
|---|---|---|
| Initial push | 2.6 s (was 3.4 s) | 16.2 s (was 30.3 s) |
| `ApplyPush` alone | 0.19 s (was 0.68 s) | 0.29 s (was 3.05 s) |
| One-file change push | 0.14 s (was 0.75 s) | 0.15 s (was 0.87 s) |
| Recursive manifest | 42 ms | 44 ms |
| Commit diff / merge-request diff | 12 ms / 12 ms (was 96 / 98) | 14 ms / 13 ms (was 96 / 99) |
| Fresh clone | 2.1 s | 2.6 s (was 3.3 s) |
| `SaveTree`, 5 changed files | 19 ms (was 0.85 s; 150k allocs) | n/a (client) |

Reading the numbers: the postgres push is dominated by chunk transfer to MinIO
on loopback. `ApplyPush` used to cost one statement per chunk, file and link, so
it was cheap on loopback but grew with every millisecond between the server and
postgres. It now resolves all chunks in one lookup and inserts files and links
in bulk (`internal/repository/pushbatch`), so it no longer depends on latency:

| `ApplyPush`, postgres, 2000 files | Before | After |
|---|---|---|
| Loopback | 0.47 s | 0.06 s |
| 0.5 ms round trip | 3.9 s | 0.09 s |
| 1 ms round trip | 7.0 s | 0.10 s |

`NIPA_BENCH_LATENCY` puts a precise one-way delay in front of postgres. At 10k
files and a 1 ms round trip `ApplyPush` now takes 0.34 s; the old code issued
about 30k statements, which extrapolates from the runs above to roughly 35 s of
apply time inside one transaction.

`SaveTree` compares the new tree with the stored rows in memory and writes only
the rows that differ, so 5 changed files cost a read of the stored rows plus
about a dozen writes instead of a rewrite of all 10k.

Commit and merge-request diffs no longer load whole manifests: they walk the
two trees in lockstep (`Branch.changedTreeEntries`) and skip every directory
pair whose stored hash is equal, so they cost the changed directories (here one
1000-file directory per side) instead of the repository. Merge and fast-forward
write checks and binary-lock planning (`commitChanges`) use the same walk, and
`VisibleChunks` skips directories it has already visited across the requested
commits. The stored hash is compared before permission filtering; both sides
use the same filter, so equal hashes stay equal after it.

### Push write path: only the change (2026-12-02)

A push hands the repository only the directories it rebuilds, each as a
change against its stored base listing (`docs/internals/server.md` "Tree
storage", "Writes"); unchanged files and sub-directories are carried over
from the base listing, so neither the usecase nor the repository reads,
looks up or upserts anything per unchanged sibling. Usecase plus sqlite
repository, same machine, the commit before and after:

| Benchmark | Before | After |
|---|---|---|
| One-file push into a 63-file leaf, 3 levels deep | 1.80 ms, 407 KB, 2,990 allocs | 1.2 ms, 149 KB, 907 allocs |
| One-file push into a flat directory of 10,000 files | 142 ms, 68.7 MB, 312,000 allocs | 22 ms, 15.2 MB, 750 allocs |
| Imported commit (5 files changed, 4,000-file tree) | 6.7 ms, 2.0 MB, 11,800 allocs | 3.1 ms, 0.69 MB, 1,530 allocs |

What is left for the wide directory is inherent to one listing per
directory: its listing is read and decoded twice (by the usecase to hash and
check the directory, by the transaction to merge), hashed twice and
rewritten as one blob; on sqlite most of the remaining time is the
`TreeInsertMany` JSON document carrying the 500 KB listing hex-encoded.

### Tree cache (2026-12-02)

Both servers keep decoded tree listings and content chunk lists in an
in-process cache bounded by `TREE_CACHE_BYTES` (default 256 MiB; design,
correctness argument and measurements in `docs/internals/server.md` "Tree
cache", postgres everyday-mix numbers in "Everyday mix cost"). Trees and
chunk lists are immutable rows, so the cache needs no invalidation; a push
caches the listings it wrote once it commits, so the next push and every
read of the new head find them. Same machine, median of 5, the commit
before, this one without a cache (`TREE_CACHE_BYTES=0`, the old path) and
with one:

| Benchmark (sqlite) | Before | No cache | Cache |
|---|---|---|---|
| `BenchmarkPush_OneFile/leaf63` (63-file leaf, 3 levels) | 1.38 ms, 150 KB, 913 allocs | 1.39 ms, 150 KB, 930 allocs | 0.92 ms, 115 KB, 681 allocs |
| `BenchmarkPush_OneFile/flat10000` (flat, 10,000 files) | 22.9 ms, 15.2 MB, 737 allocs | 22.1 ms, 15.1 MB, 746 allocs | 17.2 ms, 11.1 MB, 581 allocs |
| `BenchmarkLoadTreeManifest` per-directory (1,641 dirs, 97.6k files) | 450 ms, 206 MB, 1.79 M allocs | 455 ms, 200 MB, 1.79 M allocs | 67 ms, 75 MB, 0.41 M allocs |
| `BenchmarkLoadTreeManifest` level-batched | 356 ms, 222 MB, 1.55 M allocs | 357 ms, 218 MB, 1.55 M allocs | 79 ms, 70 MB, 0.33 M allocs |

Before and no-cache are within run-to-run noise (+-5% when interleaved).
With the cache the push reads no listing (the usecase's base reads and the
transaction's `TreeListingsForProject` are hits): one statement less in the
transaction and no listing statement before it. What is left of a warm
manifest load is building the caller's values (a fresh `File` per name and
chunk slice per file, so nothing the caller changes reaches the cache).

### Small change in a large working copy (100,000 tracked text files)

`nipa add` and `nipa push` of one file used to pay whole-repository local
costs. `TestSmallChangeScale` (`make bench-small-change files=100000`) builds
a full checkout of 100,000 tracked text files in a real localrepo (1,000
directories, a fresh `stat_cache` row and one cached object per file), edits
one file, and times the add and the push in process; the push figure excludes
the stubbed server's time. Recorded 2026-11-25 on the Ryzen 7 6800H laptop:

| Client-side cost, one changed file | Before | After |
|---|---|---|
| `nipa add <file>`, total | 439 ms | 0.7 ms |
| ... `LoadStatCache` (every fingerprint) | 263 ms | 0.07 ms (`StatEntries`, one row) |
| ... `Snapshot` (every file row) | 144 ms | 0.08 ms (`SnapshotFiles`, one row) |
| ... building the tracked / ignore-exempt sets | ~32 ms | not built |
| `nipa push`, local side, total | 526 ms | 19 ms |
| ... `Snapshot` (twice: staged base, then the prune) | 275 ms | 0.1 ms (`SnapshotFiles`) |
| ... `PruneObjects` (list the whole object cache) | 225 ms | 16 ms (`FilesWithChunk` for the one replaced chunk) + 0.07 ms (`RemoveObjects`) |
| ... `ApplyPush` | 0.7 ms | 0.9 ms |

What is left of the push is one filtered scan of the `files` table per
replaced chunk that is in the cache (`docs/internals/client.md`, "Post-push
prune"); it still grows with the repository, at about a twentieth of the old
sweep, and a push of binaries or of new files runs none.
`TestSmallChange_ReadsDoNotGrowWithTheRepository` asserts that neither command loads the
snapshot, the stat cache or the cache listing and that the by-path reads
return the same rows at 200 and 4,000 files. Directory adds read the range of
the snapshot below the directory; `nipa add .`, `status`, `diff`, and an
`update` or `switch` that cannot use a delta manifest still read everything
(next section).

### Small update in a large clone (100,000 files, 1,676 directories)

An update or switch whose target differs from the clone by a few files used
to fetch the whole manifest, compare it with every stored row and every
working file, and sweep the object cache. With delta manifests
(`docs/internals/client.md`, "Delta sync") the server sends the changed
directories and the client applies them to its rows.
`TestEndToEnd_SmallUpdateScale` (`make bench-small-update files=100000`)
pushes 100,000 single-chunk text files in 25 x 66 leaf directories to a real
SQLite `nipad` in process, keeps two clones, and for every run commits a
change of 5 files (3 modified, 1 added, 1 removed) before each timed command,
so every timed update is the first request for its commit. "Full" is the
client without the delta call (the code path before this change), "delta" the
shipped client. Recorded 2026-11-27, loopback gRPC, working copies and the
server database on tmpfs, median of 5 runs (10 for switch):

| 5 files differ, 100,000 files | Full manifest | Delta manifest |
|---|---|---|
| `nipa update`, total | 2,758 ms | 80 ms |
| ... inside server calls (server + transfer + decode) | 1,267 ms | 12 ms |
| ...... manifest | 645 ms | 6.3 ms |
| ...... chunk download of the changed files (incl. the server's `VisibleChunks` walk) | 622 ms | 4.9 ms (scope narrowed to the written files) |
| ... client-local | 1,490 ms | 68 ms |
| ...... `SaveSyncedTree` (diff every row) / `PlanTreeDelta` + `ApplyTreeDelta` | 618 ms | 6.3 ms |
| ...... `Snapshot` (every row) | 280 ms | not read |
| ...... `PruneObjects` (list the object cache) | 249 ms | not run (targeted prune) |
| `nipa switch`, total | 1,783 ms | 76 ms |
| ... inside server calls | 607 ms | 10 ms |
| ... client-local | 1,176 ms | 66 ms |
| `nipa update --force` (what the daemon runs), total | 2,613 ms | 433 ms |
| ... inside server calls | 1,247 ms | 14 ms |
| ... client-local | 1,366 ms | 419 ms (`Snapshot` 136 ms, prune scans ~60 ms, the remaining ~220 ms not broken down: it holds the stat of every tracked file) |
| `nipa switch --force`, total | 1,905 ms | 433 ms |
| `nipa update`, already at the head | 1.2 ms | 1.0 ms |

What is left client-side in the unforced delta case is the targeted prune
(about 60 of the 68 ms, measured in a second run): one filtered scan of the
`files` table (`FilesWithChunk`) per replaced or removed chunk that is in the
object cache, the same residue as after a push. (Since local repository format version 1 the
lookup is one seek per chunk in the `file_chunks` index instead of a scan,
`docs/internals/localrepo.md`.) A forced sync keeps its promise to restore every missing tracked file,
which costs the snapshot read and one stat per file. tmpfs flatters the stat
and directory-listing costs of the full path and of the forced one; the
server-side and row costs do not depend on it.

### Full manifest of a deep tree (1,649 directories, ~97.6k single-chunk files)

The wide-tree harness above has 10 directories, so it hides the cost that
dominated the 100k-file load test: `loadTreeManifest` used to issue three
statements per directory (files, chunks, children). It now loads a whole tree
level per batch (`docs/internals/protocol.md`, "Manifest loading is level by
level"). Recorded 2026-11-25 on the same Ryzen 7 6800H laptop, loopback,
postgres 17 in a local container, tree shape 8 x 5 x 40 leaf directories with
61 files each:

| Full recursive manifest | Per-directory (before) | Level-batched (after) |
|---|---|---|
| Repository calls / SQL statements | 3,298 / ~4,900 | 8 / ~19 |
| SQLite (`BenchmarkLoadTreeManifest`) | 604 ms | 489 ms |
| Postgres, loopback (`TestManifestLoadScale`, best of 3) | 1,026 ms | 423 ms |

SQLite has no round trip to save, so the gain there is the avoided statement
overhead; on postgres every avoided statement is a network round trip, so the
gap widens with the latency between the server and the database (the load test
measured ~3.6 s per manifest before). The batched loader allocates about a
third more in total per manifest (225 MB vs 167 MB on SQLite, from the larger
row slices sqlc grows per batch) with slightly fewer allocations; the retained
tree is the same and the transient part is bounded by `treeBatchSize` (500
directories per statement).

## Load scenarios (`tests/load`)

`make load-test args='-scenario push -clients 16 -duration 60s'` against a
staging-like server. The runner creates a seed branch plus one branch per
worker, one temp worktree per worker, records client-observed p50/p95/p99 per
operation and wire bytes, and scrapes the server's `/metrics` before/after
printing counter deltas.

| Scenario | Load shape | Watch |
|---|---|---|
| `push` | N workers, own branch, `-files` incompressible files per round | push p99, `nipa_db_pool_wait_*`, `SQLITE_BUSY` (free) |
| `clone` | N workers cloning the same branch repeatedly | clone p99, GET wire rate, server read amplification |
| `mixed` | half pushing, half reading (log/manifest/branches/no-op update) | read p99 vs write p99 interference |

Findings to record per run: max clean `-clients` per edition, error rate,
pool waits, wire throughput. On free this establishes the envelope; on ee it
is the pod-sizing input.

## SLO proposals (ratify at v0.1.0)

| Target | Proposal | Where measured |
|---|---|---|
| Manifest RPC, 10k files recursive | p95 < 1s, p99 < 2s | `tests/load -scenario mixed` |
| No-op update, 10k-file clone | < 1s | `make bench-download` |
| Push, single client on 1 GbE | ≥ 50 MiB/s wire | `make bench-upload` |
| Clone, 5 GiB repo on 1 GbE | ≥ 60% of link rate, no OOM | `make bench-download mb=...` |
| Server pod, 64 concurrent transfers | peak < 1 GiB | `bench-scale` + pod profiling |
| Browse REST endpoints | p99 < 500ms on a 100k-file project | `tests/load` metrics delta |
| ee error rate at design concurrency | < 0.1% | `tests/load` |

## ee / SaaS capacity

- **Scale-out shape.** `nipad-ee` keeps no per-instance state beyond the
  postgres pool and S3 client; every instance leases its snowflake node id
  (`ee/nodelease`, `SNOWFLAKE_LEASE_TTL_SECONDS`) so pods can be added or
  replaced freely. Storage and quota accounting live in postgres
  (`ee/storageusage`).
- **Postgres pool sizing is an open item.** The pool is bounded
  (`DATABASE_MAX_OPEN_CONNS`, default 32, idle = open; `docs/POSTGRES.md`)
  but the default is not yet tuned per deployment. Before beta, size it per
  pod so `pods × max_open + headroom < max_connections`; the
  `nipa_db_pool_*` gauges and `tests/load` pool-wait deltas verify the setting.
- **S3.** The enterprise store hands clients absolute presigned URLs
  (`DirectTransferStore`), so upload/download bytes bypass the server; pods
  mostly serve metadata. Watch egress cost and per-object request rate rather
  than pod bandwidth; chunk sizes (64 KiB text / 1 MiB unknown / 4 MiB packed)
  set the object-count factor, and text single-blob zstd keeps text objects
  few. A CDN in front of downloads is a post-beta optimization only if GET
  latency demands it.
- **Memory.** Both transfer directions are bounded (32 MiB push windows x 4
  uploaders, queue depth 2, ≤ 64 concurrent uploads and ≤ 256 concurrent downloads). `bench-scale` asserts heap does
  not scale with file size; pod limits should still be set from the `mixed`
  scenario peak, not guessed.
- **Quota enforcement under load.** `StorageLedger` headroom checks are
  advisory at presign and authoritative at confirm (`docs/CLOUD_STORAGE_QUOTA.md`); the load run should include a near-quota project to confirm 402s
  arrive before bytes are accepted, not after.
- **Background load.** Webhook and email dispatchers poll and retry; high
  concurrent MR activity multiplies deliveries. The `mixed` scenario plus a
  webhook subscriber is the next harness increment if delivery lag shows up.

## Web browse endpoints

`GET .../tree` (incl. `history=1`) and `GET .../blob` only load what they
return: `Branch.treeAt` reads one directory level through `shallowDirAt` when
the caller can read everything (restricted callers still take the full
filtered manifest path, because their tree hashes are computed over the
visible subset), the history walk compares stored child hashes one level per
commit, and `FileEntry` walks only the file's ancestors. `GetBlob` checks the
declared size (413) before reading chunks, serves `ETag` = file hash with
`If-None-Match` 304s, and `diff.LoadContent` preallocates from the file size.

### Deferred: simplify the `tree_nodes` content lookup

Superseded: both servers now store immutable per-project trees (one `trees`
row per distinct directory content, read by primary key; see
`docs/internals/server.md` "Tree storage"), and the queries below survive
only for the one-time conversion's verifier. Kept for the record:

Tree nodes are deduplicated by hash: identical subtrees share a hash, but only
one `tree_nodes` row holds the files and children. `TreeNodeGetChildByName`,
`TreeNodeListChildren`, `FileListByTree` and `ChunkListByTree`, and the
batched `TreeNodeListChildrenByTrees` / `FileListByTrees` the manifest loader
uses (`db/queries/sqlite/tree.sql` and the postgres twins) therefore resolve the
"content" row on every call with a `tree_nodes` self-join on `hash`, two
`EXISTS` probes and `ORDER BY id LIMIT 1`; `ChunkListByTree` nests it twice.

Not done because the shallow loads left only a handful of these queries per
request and the hash lookup is indexed; revisit if profiling shows it on large
directories or deep history walks. Plan:

1. Add `tree_nodes.content_id` (the row that holds the files/children, itself
   for the holder), set where push creates nodes in
   `internal/repository/sqlite` and `ee/repository/postgres`. Pre-release, so
   fold it into the initial migrations and recreate dev databases.
2. Rewrite the four queries to use `content_id` instead of the self-join and
   `EXISTS` probes; run `make sqlc`.
3. Cheap, independent step: fold `ChunkListByTree` into one
   `files JOIN file_chunks` query.
4. Cover with push and e2e tests on both editions; the write path is where a
   bug would corrupt trees.

Other deferred ideas: LRU cache of decoded chunks, cache of last-commit
results keyed by (project, commit, path, filter signature), TTL cache for
`resolveProject`.

## Free-edition envelope

SQLite + local chunks is single-instance by design (WAL, `busy_timeout(10s)`,
immediate transactions — see AGENTS.md). Use `tests/load -scenario push` to
find the clean concurrency for the target hardware; document the recommended
team/repo-size ceiling in the README at beta rather than promising SaaS
numbers. Users past the envelope should move to `nipad-ee`.

## Recorded baselines

Fill in on the release commit (one row per release; keep the machine notes).

| Date | Commit | `bench-upload` 512 MiB | `bench-download` 512 MiB | `bench-scale` 2 GiB (push/clone, peak heap) | Load: max clean clients (free/ee) |
|---|---|---|---|---|---|
|  |  |  |  |  |  |
