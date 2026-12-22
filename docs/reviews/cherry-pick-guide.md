# Hardening fixes: ordered cherry-pick series

## Baseline

Merge commit **`757333dd`** merges `tentallaum-review` (`3d4236d3`) into `redis-instance` after squashed PR #460 (`407c0bef`). Its tree exactly equals `3d4236d3`; it contains no additional fix work.

The following **13 ordinary commits** contain the fixes and regression tests. They are separate from the merge so they can be cherry-picked without a merge-mainline choice.

## Order

| Order | Commit | Change |
|---|---|---|
| 1 | `9cc91a33` | Beast-home/path consistency, expanded worker/Git paths, teardown alias protection |
| 2 | `69065a7e` | Scalar-port compatibility, legacy Redis deletion migration, required ACL grant |
| 3 | `7ab633b8` | Legacy PostgreSQL schema/data reconciliation and upgrade fixtures |
| 4 | `d677a8e7` | Hidden-account access and one-time grant-bound password resets |
| 5 | `47825e78` | Redeploy configuration/history preservation, missing authors, fixed scores, lifetime metadata |
| 6 | `24a62223` | Legacy Compose-stage recovery and archive root traversal permissions |
| 7 | `bb9003bf` | Stable public-only static mount, permissions, publication reconciliation and purge |
| 8 | `a6b9e8d1` | Bounded subprocess cancellation and inherited output-pipe waits |
| 9 | `52de9109` | Cancellable SSH exec setup and explicit attachment-only timeout contract |
| 10 | `afc59b3b` | Local Docker rollback identity, durable cleanup retry and port ownership |
| 11 | `b07a4362` | SSE/HTTP shutdown ordering and cancellable health sweeps |
| 12 | `1127060f` | Correct commit/verify Swagger annotations |
| 13 | `88d1dcdb` | Bounded worker failure history |

Keep this order for the complete series. In particular, configuration refresh uses the status predicate introduced by commit 4, and runtime cleanup assumes the cache compatibility behavior from commit 2. Tests are in the same commit as the behavior they cover.

## Applying to the branch destined for #462

First inspect the destination and ensure a clean working tree. These commits are based on the standalone combined implementation. A Hydra/checker/player-SSH branch may need semantic adaptations; a textual cherry-pick success does not establish compatibility. Do not blindly replace destination files with the standalone versions.

When the destination has a compatible baseline, the complete **fix-only** range is:

```sh
git cherry-pick 757333dd..88d1dcdb
```

That range excludes the merge and includes all 13 fix commits. Alternatively, apply the table's hashes individually in order. Do not cherry-pick `757333dd` merely to obtain the fixes. A subsequent documentation commit is optional for runtime behavior.

No destination cherry-pick or push was performed while preparing this series.

## Verification

Each of the 13 committed snapshots passed `go test ./... -run '^$'` from its own isolated `git archive` export. This checks that an intermediate commit does not secretly depend on later working-tree changes; it is a compile check, not a full test run per snapshot.

The complete implementation passed the full uncached test suite, full race suite, repository-wide vet, shell syntax checks, stubbed teardown regression tests and whitespace checks. On this macOS host, tests use `TMPDIR=/private/tmp` to avoid the pre-existing `/var` versus `/private/var` temporary-path expectation mismatch.

After applying to the actual #462 destination, run:

```sh
go test -count=1 ./...
go test -race -count=1 ./...
go vet ./...
bash -n scripts/teardown.sh redis/bootstrap.sh scripts/test/test_teardown_paths.sh
bash scripts/test/test_teardown_paths.sh
```

Then execute the opt-in Redis, PostgreSQL, and Docker/worker/static-serving integration tests against disposable services. **Those service-backed tests have not run here**; their skips must not be treated as passes.

Read `hardening-fix-status.md` before upgrading existing state. It documents the mandatory saved-ACL update, database maintenance window, static-container recreation, deliberate reset-token invalidation, and remaining exec/rollback limitations. Earlier reviews remain historical findings, not current verification claims.
