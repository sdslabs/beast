# Combined-branch hardening fixes — implementation status

## Merge state

- Working branch: `redis-instance`, originally `407c0bef` (squashed PR #460).
- Merged: `tentallaum-review` at `3d4236d3`, in merge commit `757333dd`.
- Verified `407c0bef` has exactly the tree of `c69b83b3`, which is an ancestor of the combined branch. There were no unique incoming #460 tree changes to preserve outside that target.
- Resolved 41 conflicted files and removed two auto-retained files deleted by the target. The staged merge baseline exactly matched target tree `b71abc1aa7fc31e6a2ccfbe179446e88de9dc1ba` before fixes.
- Merge is committed separately from 13 ordered fix commits (`9cc91a33` through `88d1dcdb`). Fixes include their regression tests. See `cherry-pick-guide.md` for the exact sequence and dependencies. No push performed.

This is an implementation checklist, not proof of deployment readiness. Original review documents remain historical snapshots.

## Original PR #460 observations

| Original ID | Implementation |
|---|---|
| R1 | Canonical teardown path validation before deletion/process operations; root/home/protected paths and ancestor aliases rejected. Stubbed destructive-operation regression tests. |
| R2 | Already superseded by explicit Dockerfile/Compose workflow; no generated launchers restored. Existing images still need compatibility validation. |
| R3 | Persisted instance decoder accepts scalar and array ports; preserves explicit default or falls back to first port. |
| R4 | Notification titles remain nonunique; legacy title uniqueness removed without deleting history. |
| R5 | Missing authors can enter the password-authorized creation branch; genuine database errors propagate. |
| R6 | Atomic legacy list-to-set cleanup migration preserves original queued JSON, validates before mutations, and retains conflicting data for reconciliation. |
| R7 | Legacy `IMAGE_NA_` image placeholders normalized before ordinary runtime operations. |
| R8 | Validated worker map values and Git remote paths written back to aggregate config. |
| R9 | Go honors `BEAST_HOME`; component-wise resolution matches teardown around symlinks, `..`, and missing suffixes. |
| R10 | SSE signaled before HTTP draining; timeout closes active connections and joins handlers before dependency cleanup. |
| R11 | Health cancellation propagated through sweeps, database reads, TCP/Docker HTTP/SSH probes and worker joins. |
| R12 | **Contract narrowed, not command termination:** exec timeout is explicitly attachment-only. API warns that the command may continue; shared challenge containers are not killed. |
| R13 | Remote exec uses context-aware SSH connection/handshake/session setup cancellation. |
| R14 | Fixed-score edits update points and fixed bounds together; dynamic bounds remain enforced. |
| R15 | Command helpers bound pipe waits; supported Unix targets cancel process groups. Non-Unix targets retain direct-child cancellation with bounded pipe draining. |
| R16 | Fresh bounded local Docker rollback context; uncertain cleanup returns actual runtime identity. Manager retains ports and pending retry metadata, blocks replacement while cleanup is pending, and releases by owner index rather than replaying historical ports. See residual limits below. |
| R17 | Static server mounts a stable public-only root, not per-challenge directory inodes. Startup reconciles publications; purge removes public copies even when staging is missing. |
| R18 | Retains selected-public-file normalization to 0644; also explicitly normalizes directory traversal permissions. |
| R19 | Shared access predicate permits normal/hidden statuses 0/2 and rejects banned/unknown values, without dropping role/ownership checks. |
| R20 | Commit and verify Swagger annotations match actual routes; annotation regression test. |
| R21 | Synchronized diagnostic history bounded to the latest 1,000 errors; snapshots remain copied. |
| R22 | Reset JWT bound to a particular verified grant; password update and exact-grant consumption share one locked database transaction. Legacy reset tokens without grant identity fail closed. |

## Additional combined-branch findings

IDs here refer to `gqvz-commit-review.md`.

| Finding | Implementation |
|---|---|
| R1 / R2 | Scalar-port decoding and deletion-list migration described above. |
| R3 | Transactional updates refresh flags, descriptions, asset links, ownership, tags and other mutable configuration while retaining identity/history. Existing scoring values remain unchanged on redeploy. Purchased hints retain their IDs and cannot be removed or have text/price changed by redeploy; such changes reject the transaction. |
| R4 | Old Compose stages recover validated port variables from staged archives/unpacked sources; unrecoverable stages return actionable restage errors. |
| R5 | Placeholder normalization described above. |
| R6 / R7 | Data reconciliation precedes model unique-index creation: preserve winning submission and aggregate attempts; remove old global port constraints and backfill worker ownership. Partial schemas get structural preparation or actionable errors for populated rows without identifiable ownership. |
| R8 | Archive extraction remains private until success, then makes the root traversable (0755) for supported bind mounts. |
| R9 | Explicit 0755 public directories despite restrictive controller umask. |
| R10 | Metadata resolves staged explicit lifetime/current global fallback consistently with spawning. Broken stage entries are omitted from collection responses; direct details return 503 rather than inventing a lifetime or failing unrelated entries. |

## Mandatory upgrade procedure

1. **Back up PostgreSQL, Redis, staged definitions and public assets.** Stop old controller binaries before upgrading; old list-producing controllers must not run against the converted deletion set.
2. **Update the Redis service ACL before cleanup starts.** Legacy list migration requires `+lrange`. Fresh bootstrap and `beast init` provisioning include it, but saved ACL files are deliberately not overwritten on restart. With Redis administrator credentials, add `+lrange` to the configured service user and persist via `ACL SAVE`, or rerun administrative service-user provisioning. Verify effective rules; do not assume image restart updates saved ACLs. Do not flush Redis or delete pending work as migration.
3. **Run database startup migration during a maintenance window.** Reconciliation takes exclusive table locks. Resolve actionable errors about populated legacy rows lacking ownership instead of guessing hosts or dropping history.
4. Convert removed generated-environment configuration to explicit Dockerfile/Compose definitions and declared downloads. Preserve the existing TLS/CORS/credential requirements. This patch does not restore Hydra/checker/player-SSH workflows.
5. **Recreate an existing static-server container once** so it binds the new `$BEAST_HOME/public-assets` root. Future new/restaged challenge publications then require no mount refresh. Never bind the private staging tree into the public server.
6. Restart OTP/password-reset workflows: old reset JWTs without a grant ID are intentionally invalid. Ordinary access-token purpose checks remain separate.
7. Run the opt-in integration suites against disposable, isolated test services before deploying the final merged result. Never enable test database flush options on a production Redis instance.

## Verification and remaining limits

- Coordinator ran the complete uncached unit suite, complete race suite, repository-wide vet, shell syntax checks, stubbed teardown tests, and staged/unstaged whitespace checks successfully. Commands use `TMPDIR=/private/tmp` on macOS to avoid the existing `/var` versus `/private/var` path assertion mismatch. After committing, every fix snapshot also passed a repository-wide compile check (`go test ./... -run '^$'`) from an isolated `git archive` export. Final checks should be rerun after any further edits.
- New PostgreSQL and Redis tests cover legacy fixtures, repeated upgrades, mixed stored formats, reset replay/rollback/locking, redeploy preservation and rollback ownership. **These service-backed cases skipped here** because no test services were configured; Docker/SSH/nginx deployment scenarios were not run. Package success is not evidence that skipped integrations passed.
- Local rollback retry persistence is post-creation, not a precreation journal. A crash/Redis outage before the retry write can still leave a runtime/reservation without a durable retry record. No full crash-consistent deployment protocol was added.
- Remote creation uncertainty is not solved by the local R16 fix. An interrupted SSH transport cannot prove whether a remote creation completed.
- Exec attachment cancellation does not terminate arbitrary in-container commands. Descendants deliberately escaping a Unix process group are outside the host-command cancellation guarantee.
- Lifecycle locking is process-local; this is not a multi-controller coordination implementation. A handler ignoring cancellation can delay safe joining rather than allowing dependencies to close beneath it.
- Filesystem validation assumes paths are not concurrently replaced by another actor. No broad hostile-filesystem race-hardening framework was introduced.
