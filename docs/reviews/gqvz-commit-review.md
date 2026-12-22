# Garvit / gqvz commit-by-commit review

## Scope

- Target: `tentallaum-review` at `3d4236d33ebac12cc8d9b8097d447b8e95a59b79`.
- Range: the 75 commits authored by `sharmagarvit614` reachable from `3d4236d3` but not `f72fb711`, plus the `f72fb711` Redis merge resolution.
- Includes the `b5957e8a` Redis merge and final `3d4236d3` merge. Other authors' history is context only, not a full audit.
- Review focus: breaking behavior, regressions, upgrade/deployment gotchas, and test gaps. No implementation changes requested.
- Review performed in the user's `tentallaum-review` checkout after they switched branches. No tracked source changes are made by reviewers.

## Method and status

Agents inspect each assigned commit's diff and relevant callers/tests, then trace concerns to the target tip. Findings distinguish current issues, subsequently fixed issues, intentional compatibility changes, and unverified risks. Each batch includes a per-commit coverage ledger. Static review is not proof of runtime correctness; verification limitations are recorded below.

Agent sections follow (append-only during review).

## Consolidated findings

Eight reviewer agents inspected the assigned commits individually. Their role prohibited file writes, so the coordinator appended their returned findings and generated the coverage ledgers below. Overlapping reports are deduplicated here; severity labels are normalized. Findings are source-traced unless explicitly stated otherwise, not live upgrade reproductions.

### R1 — P1: Persisted scalar instance ports cannot be decoded

- **Introduced by:** `90b9cd41` (batch 4).
- **Target:** `core/cache/instance.go:21`, `core/cache/instance.go:81`.
- **Trigger:** Upgrade with existing instance JSON containing `"port":31337`.
- **Impact/evidence:** The field becomes `[]uint32` without a legacy decoder. Direct JSON unmarshalling now fails; retrieval, teardown and expiry processing depend on that decoding. A legacy entry also fails `GetAllInstances`, blocking scans. Key-existence-based orphan checks still regard these runtimes as known.
- **Verification/fix direction:** Seed pre-change instance JSON alongside a new instance; verify retrieval, expiry, teardown and reconciliation. Accept both representations or migrate persisted records. Public API array responses are intentional; unreadable stored state is not resolved by documenting that API change.

### R2 — P2: Existing Redis deletion lists block the new set-based queue

- **Introduced by:** `1f0746b2` on the backdoor branch; equivalent `ee93d90e` on hardening (batches 2 and 3).
- **Target:** `core/cache/instance.go:294–298`, `core/cache/instance.go:323`; consumer `core/manager/health_check.go:272–275`.
- **Trigger:** Upgrade with a nonempty legacy list at `beast:instances:to_delete`.
- **Impact/evidence:** The same key changes from a list of serialized instances to a set of IDs. `SADD`/`SMEMBERS` return `WRONGTYPE`; pending reads abort the cleanup cycle and newly expired instances cannot enqueue. Durable metadata prevents orphan reconciliation from treating these workloads as unknown. No migration was found; current tests start from flushed Redis.
- **Verification/fix direction:** Preserve and migrate outstanding legacy records, or version the key and drain old work. Test cleanup and acknowledgement of both pre-upgrade queued work and newly expired instances. Do not simply delete the queue and lose ownership information.

### R3 — P2: Redeploy leaves changed challenge configuration stale

- **Introduced by:** `fd968b0a` (batch 8).
- **Target:** `core/manager/challenge.go:83–87`; `core/manager/utils.go:132`; flag consumer `api/submit.go:197`.
- **Trigger:** Change a source flag, description, prerequisites, hints, tags or ownership and redeploy.
- **Impact/evidence:** Redeploy now retains the database row to preserve solves, but `UpdateOrCreateChallengeDbEntry` only populates configuration when `challEntry.Name == ""`. Runtime/assets update while existing database configuration does not. A newly rotated runtime flag is rejected while the old database flag remains accepted. Existing redeploy integration coverage uses unchanged configuration.
- **Verification/fix direction:** Update allowed configuration/relations transactionally while retaining challenge identity, solve history and scoring state. Test changed flags/descriptions, rejection of the old flag, and preserved solves; explicitly define policies for points and purchased hints.

### R4 — P2: Existing Compose stages lack the newly mandatory ports sidecar

- **Introduced by:** `4ecf2f6c` (batch 4).
- **Target:** `core/config/challenge.go:412–415`; restoration caller at `core/config/challenge.go:300`.
- **Trigger:** Spawn or skip-stage deploy from a pre-change Compose stage without `compose-ports.json`.
- **Impact/evidence:** Runtime restoration unconditionally loads this new file, which only new staging writes. Existing archived Compose sources are insufficient; there is no backfill/missing-file recovery.
- **Verification/fix direction:** Test an old-stage fixture. Backfill validated metadata where possible, or require a clearly documented restage with an actionable upgrade error.

### R5 — P2: Legacy placeholder image IDs are now treated as real images

- **Introduced by:** `c69b83b3` (batch 6).
- **Target:** `core/manager/challenge.go:207–220`; `core/manager/pipeline.go:108–111`; inspection `pkg/cr/images.go:83–95`.
- **Trigger:** Existing database has an `IMAGE_NA_<name>` identifier for an unbuilt challenge.
- **Impact/evidence:** The removed validity helper excluded these placeholders; the replacement nonempty check attempts inspection/removal. Docker reports an error instead of proceeding to build. Neither the introducing migration nor target startup normalizes those values.
- **Verification/fix direction:** Seed a legacy placeholder and exercise ordinary deployment/direct rebuild. Normalize old placeholders to empty identifiers or recognize them during an upgrade window.

### R6 — P2: Duplicate legacy submissions can prevent startup

- **Introduced by:** `18a2fbee` (batch 7).
- **Target:** `core/database/challenges.go:74–77`; `core/database/database.go:105`.
- **Trigger:** Existing database has multiple `user_challenges` rows for one user/challenge pair.
- **Impact/evidence:** `AutoMigrate` creates the new composite unique index directly. PostgreSQL rejects duplicate data and initialization fails. The commit removes `MigrateSubmissionGuards`, including its winning-solve/attempt-preserving merge, without replacement. Fresh-schema tests do not cover this.
- **Verification/fix direction:** Provide a versioned migration or mandatory executable upgrade procedure; test preservation of attempts and solve state with duplicate solved/unsolved legacy rows. This is an upgrade incompatibility, not a fresh-install failure.

### R7 — P2: Legacy global port uniqueness survives the schema refactor

- **Introduced by:** `b01e0ded` (batch 7).
- **Target:** `core/database/ports.go:15–16`, `core/database/ports.go:43–45`; `core/database/database.go:105`.
- **Trigger:** Old database retains a global uniqueness constraint such as `ports_port_no_key`; distinct workers allocate the same numeric port.
- **Impact/evidence:** The new `(server, port_no)` index does not remove old global constraints. Recording the second deployment fails even though the ports are on separate hosts. Removed `MigratePortUniqueness` previously dropped old constraints/indexes and backfilled worker ownership; target initialization has no equivalent.
- **Verification/fix direction:** Test a populated legacy schema, remove legacy constraints through a versioned migration, backfill worker ownership, and verify cross-worker port reuse. Fresh-schema tests alone do not establish upgrade safety.

### R8 — P2: Extracted Compose context root remains mode 0700

- **Introduced by:** `6d780be2` on the reviewed branch; target retains equivalent extractor from `f78f66ed` (batch 1).
- **Target:** `utils/archive.go:114`, `utils/archive.go:169–170`; local Compose consumer `pkg/cr/images.go:201–213`.
- **Trigger:** A supported read-only project-root bind mount, such as `.:/app:ro`, is consumed by a non-controller UID without DAC override.
- **Impact/evidence:** Extraction creates the root as `0700`, then ignores the archive's `.` directory header without restoring source permissions. Even a `0755` source root becomes inaccessible to that container user. Compose validation permits this read-only project bind mount.
- **Verification/fix direction:** Retain a private root during extraction, then apply validated ordinary root permissions after success. Add a round-trip root-mode assertion and a Linux deployment with a nonmatching image UID.

### R9 — P2: Restrictive umask can make staged assets unreadable by nginx

- **Introduced by:** `e3110840` (batch 6).
- **Target:** `core/manager/static.go:126–132`; server UID `extras/static-content/Dockerfile`.
- **Trigger:** Controller uses umask `0077` or `0027` and publishes declared assets.
- **Impact/evidence:** New directories use `MkdirAll(..., 0755)`, reduced by umask, while only files are explicitly chmodded. Controller-owned `0700`/`0750` directories cannot be traversed by static-server UID 101. The removed implementation explicitly chmodded directories.
- **Verification/fix direction:** Normalize public directory traversal permissions as well as file permissions; subprocess-test a nested asset under umask `0077`, including access as the serving UID.

### R10 — P3: Advertised instance lifetime becomes stale when global defaults change

- **Introduced by:** `c5dee2a1` (batch 6).
- **Target:** `core/manager/utils.go:251–252`; response `api/info.go:1469`; spawn `core/manager/instance.go:82`.
- **Trigger:** Deploy without an explicit expiration, then change the global default and restart.
- **Impact/evidence:** Challenge details read the effective expiration stored at initial database creation; spawning reloads staged configuration and uses the current global fallback. API metadata and actual new leases disagree.
- **Verification/fix direction:** Resolve defaults consistently or persist/use one deployment-time effective value. Change the default from 900 to 600 seconds and compare metadata with a newly spawned lease.

## Intentional compatibility changes and operational gotchas

These are not additional accidental-defect findings:

- **Final merge replaces rather than combines feature sets.** `3d4236d3` has parents `91a6580e` and `1ec764e7`; its tree exactly equals `1ec764e7` (`b71abc1aa7fc31e6a2ccfbe179446e88de9dc1ba`). Player SSH-key injection/forwarding, `/api/check/challenge`, checker execution/hash manifests, and Hydra network/firewall provisioning scripts from the first-parent implementation are removed. Remote-worker SSH remains separate and supported. Existing host network rules are not automatically migrated/removed. Hydra-dependent challenges require downstream support or conversion; administrative exec is not a contestant checker replacement.
- **Explicit challenge definitions:** `9544b2f3` removes generated-environment configuration in favor of explicit Dockerfile/Compose contexts. Removed keys fail strict TOML decoding; old challenge definitions require conversion.
- **Declared assets only:** `e3110840` changes default static-root handling and removes the old runtime static-directory mount. Undeclared files are no longer published.
- **Compose readiness:** `29a577c3` requires support for `up --wait --wait-timeout` and applies a 90-second readiness limit.
- **Persisted Redis ACLs:** Bootstrap preserves existing saved ACLs; checkout/restart alone does not install newer grants or credentials. Existing deployments need administrator-backed ACL reprovisioning (for example, `beast init`) and verification of effective rules. Target fresh rules include grants absent from earlier reviewed revisions, including `INCR`, `WATCH`, and `UNWATCH`.
- **Generated documentation:** Generated Swagger/CLI docs are no longer tracked. Use `make build` or generate the specification; direct fresh Go builds can compile without exposing `/api/docs`.
- **Management authorization:** `7d3b6f16` intentionally stops inferring management rights from submissions. Managers need explicit maintainer relations.
- **Client contracts:** Instance ports are arrays with a default-port field; invalid nonempty extension values now return 400 rather than using the default. Send a positive integer or omit `seconds`.
- **Failure semantics:** Non-missing Redis/metadata read errors now propagate rather than silently omit instances; teardown failures block successful undeploy/purge and require retry after fixing the runtime problem.
- **Image retention:** Compose purge preserves explicitly tagged shared images; operators cannot assume it reclaims every associated image.
- **Queue/lifecycle:** Pending work no longer overwrites live deployment status with `Queued`; redeploy retains solves/IDs; changing an existing challenge's instancing mode is rejected.
- **Visibility/configuration:** Target has strict configuration, mandatory TLS, explicit CORS and removed configuration/no-auth operation routes compared with the first merge parent. Validate existing deployment and frontend integrations before upgrade. These observations are merge-diff compatibility context, not a full audit of earlier non-gqvz work.

## Verification summary and limitations

Agents reported individually inspecting every assigned commit with `git show`, then tracing relevant callers/tests to `3d4236d3`. Both parent comparisons and resolutions of the merges were inspected. No tracked source files were modified.

- Uncached package tests passed across `utils`, `core/config`, `core/cache`, `core/database`, `core/manager`, `core/utils`, `pkg/cr`, `pkg/remoteManager`, `pkg/workerpool`, `api`, and `cmd/beast` in the relevant batch combinations.
- Initial full `utils` runs exposed a macOS temporary-path expectation mismatch (`/var/...` versus canonical `/private/var/...`) in `TestResolvePathWithinAcceptsContainedPath`. Reruns using `TMPDIR=/private/tmp` passed; this is outside the assigned changes, not reported as a product regression here.
- Batch 8 reported passing race tests for `pkg/workerpool` and `core/manager`, `bash -n scripts/test/test_examples.sh`, and tracked diff whitespace checks.
- Fresh-stage Compose-port restoration, build-stream validation, Compose validation, declared-asset restaging and unscheduled-competition tests passed in focused runs.
- **Redis/PostgreSQL/Docker integration cases skipped** because their opt-in services/environment were unavailable. Passing package runs do not imply those integrations ran. No live legacy-schema/data upgrade, Docker bind-mount reproduction, nginx UID-access reproduction, SSH worker, Compose readiness, or source-changing redeploy reproduction was performed.
- Historical commits were inspected, not individually checked out and executed. Findings should be verified against representative persisted installations before release. No guarantee of absence of other defects is implied.

## Per-commit agent coverage

Verdicts describe the target tip, not a claim that every intermediate revision was defect-free. No actionable issue found means none was confirmed within this review scope.

### Batch 1

| # | Commit | Subject | Verdict |
|---|---|---|---|
| Extra | `f72fb711` | Merge redis-instance into fix/beast-v0.2-hardening | Both parents/resolution inspected; no actionable resolution defect; documentation generation intentional. |
| 1 | `b5957e8a` | Merge redis-instance into tentellam/backdoor-and-beast | No actionable merge-resolution issue; generated-doc compatibility note. |
| 2 | `6d780be2` | fix(staging): deduplicate Compose archive paths and extract into a clean bounded context | R8: context-root permission regression remains. |
| 3 | `3eaa2c8a` | fix(docker): resolve exact remote tags and store full 64-digit image digests | No actionable issue found in changed code and relevant target callers/tests. |
| 4 | `601c6e33` | fix(instances): pin spawns and SSH provisioning to the deployed worker | No actionable issue found in changed code and relevant target callers/tests. |
| 5 | `4342dfc5` | fix(remote): build and run Compose from worker staging and abort on sync failure | No actionable issue found in changed code and relevant target callers/tests. |
| 6 | `a087850f` | fix(build): stop installing privileged host namespace helpers in builds and debug startup | No actionable issue found in changed code and relevant target callers/tests. |
| 7 | `8bd1b3f9` | fix(redis): provision a scoped service ACL and preserve saved rules across restarts | No additional defect; persisted ACLs need explicit upgrade. |
| 8 | `23e3cbed` | fix(cache): publish instance metadata and lease transitions atomically | Historical lease races superseded by later conditional scripts/reservations. |
| 9 | `ee0996db` | fix(cache): compare leases atomically before extending, queuing or unlinking instances | No actionable issue found in changed code and relevant target callers/tests. |

### Batch 2

| # | Commit | Subject | Verdict |
|---|---|---|---|
| 10 | `1e266dc5` | fix(instances): serialize expiry-event and periodic deletion workers | Original queue-wide locking superseded; target serializes teardown. |
| 11 | `1f0746b2` | fix(instances): retain pending deletions in Redis until cleanup is acknowledged | R2: legacy Redis list is not migrated to set. |
| 12 | `aeaeaf17` | fix(instances): make teardown retries idempotent and retain ports on runtime failure | No actionable issue found in changed code and relevant target callers/tests. |
| 13 | `5de8673b` | test(api): verify the embedded Swagger contract instead of a removed site copy | Historical contract test/build dependency superseded at target. |
| 14 | `344874a3` | fix(instances): reserve per-user spawn capacity through atomic lease publication | No actionable issue found in changed code and relevant target callers/tests. |
| 15 | `982258f4` | test(api): use configured Redis test credentials for active instance coverage | Historical helpers superseded; current integration tests accept credentials. |
| 16 | `e80830a1` | fix(instances): validate the player key before allocating SSH runtimes or ports | Intentionally superseded: target removes player SSH-key injection. |
| 17 | `652c4c59` | fix(compose): report host ports in stable variable order across services | Stable port ordering intentional; use explicit default_port_var. |
| 18 | `765741e3` | fix(config): reject invalid, duplicate and excessive challenge port allocations | Invalid/duplicate/excessive allocations intentionally rejected. |

### Batch 3

| # | Commit | Subject | Verdict |
|---|---|---|---|
| 19 | `91a6580e` | fix(build): bound Docker output and reject failed builds before tag lookup | No actionable defect; bounded build-output rejection intentional. |
| 20 | `c621fa63` | fix(redis): allow login and OTP rate counters to increment and expire | No actionable defect; existing ACLs require reprovisioning. |
| 21 | `5f864dcb` | fix(redis): grant the exact expiry subscription pattern for the configured database | No actionable defect; configured DB channel matches subscription. |
| 22 | `977ca7de` | fix(staging): emit each build context path once and reject conflicting sources | Overlay mechanism later removed by e718734d; no current defect found. |
| 23 | `ee48b93a` | fix(docker): normalize local and remote build and commit IDs to full 64-digit digests | No actionable issue found in changed code and relevant target callers/tests. |
| 24 | `c21aadb1` | fix(instances): preserve spawning and live workloads during orphan reconciliation | No actionable issue found in changed code and relevant target callers/tests. |
| 25 | `508efc08` | fix(instances): spawn only on the active worker holding the deployed challenge | No actionable issue found in changed code and relevant target callers/tests. |
| 26 | `d9c158ea` | fix(remote): build and run Compose from worker staging and abort on sync failure | No actionable issue found in changed code and relevant target callers/tests. |
| 27 | `4a031d43` | fix(cache): compare leases atomically before extending, queuing or unlinking instances | No actionable issue found in changed code and relevant target callers/tests. |
| 28 | `ee93d90e` | fix(instances): retain pending deletions in Redis until cleanup is acknowledged | R2: duplicate branch implementation of legacy-list migration defect. |

### Batch 4

| # | Commit | Subject | Verdict |
|---|---|---|---|
| 29 | `d84c49f2` | fix(instances): make teardown retries idempotent and retain ports on runtime failure | No actionable issue found in changed code and relevant target callers/tests. |
| 30 | `c34f052e` | fix(instances): reserve per-user spawn capacity through atomic lease publication | No actionable issue found in changed code and relevant target callers/tests. |
| 31 | `4ecf2f6c` | fix(compose): stage validated port variables for spawns without the source tree | R4: old Compose stages lack required sidecar. |
| 32 | `bff0f398` | fix(instances): start the advertised lease after container startup | No actionable issue found in changed code and relevant target callers/tests. |
| 33 | `90b9cd41` | feat(instances): expose all allocated ports in stable order and identify the default host port | R1: persisted scalar ports unreadable; public response change intentional. |
| 34 | `9e7b89a2` | fix(build): reject Docker stream errors before looking up previously tagged images | No actionable issue found in changed code and relevant target callers/tests. |
| 35 | `3ffb88a3` | fix(remote): propagate instance labels and network selection to Docker workers | No actionable issue found in changed code and relevant target callers/tests. |
| 36 | `7d3b6f16` | fix(auth): never infer challenge management rights from submissions on startup | Intentional fail-closed change; explicit maintainer relations required. |
| 37 | `ade3b719` | refactor(instances): share teardown and process missed expirations in the same cleanup cycle | No actionable issue found in changed code and relevant target callers/tests. |

### Batch 5

| # | Commit | Subject | Verdict |
|---|---|---|---|
| 38 | `afb67136` | refactor(cache): share instance reads and exercise production lease publication in Redis tests | Read failures now propagate; no additional confirmed defect. |
| 39 | `a923594f` | test(config): validate each shipped challenge once and fail on an empty fixture set | No actionable issue found in changed code and relevant target callers/tests. |
| 40 | `e73a5ca7` | fix(api): reject malformed lease extensions and enforce the limit once in the manager | Intentional 400 response for malformed/nonpositive extensions. |
| 41 | `5ddbcc5f` | refactor(api): reuse the verified account in all player instance handlers | No actionable issue found in changed code and relevant target callers/tests. |
| 42 | `016ca11e` | fix(staging): propagate context copy failures instead of publishing incomplete stages | Original copy mechanism later replaced; target still propagates errors. |
| 43 | `707dff63` | fix(compose): build the validated Compose filename on local workers | No actionable issue found in changed code and relevant target callers/tests. |
| 44 | `7899c38f` | fix(deploy): restore derived settings on staged deployments and propagate instance status errors | Restoration later centralized; no additional current defect found. |
| 45 | `0f98451d` | fix(instances): abort undeployment when a player runtime cannot be removed | Intentional fail-closed undeployment on runtime-removal failure. |
| 46 | `a378909b` | fix(compose): preserve shared tagged images when purging a project | Intentional preservation of explicitly tagged images. |

### Batch 6

| # | Commit | Subject | Verdict |
|---|---|---|---|
| 47 | `cc626a98` | fix(health): skip shared runtime probes for on-demand challenges | No actionable issue found in changed code and relevant target callers/tests. |
| 48 | `c55a009e` | fix(deploy): clean up only the recorded runtime on its actual worker | Cleanup later consolidated; no actionable defect found. |
| 49 | `c69b83b3` | fix(database): leave absent runtime IDs empty to avoid collisions between long challenge names | R5: legacy IMAGE_NA identifiers misclassified as real images. |
| 50 | `1f74779d` | build(dev): run PostgreSQL and ACL-backed Redis on loopback with explicit credentials | No actionable issue found in changed code and relevant target callers/tests. |
| 51 | `9544b2f3` | refactor(challenges): replace generated build scripts with explicit Dockerfile or Compose contexts | Intentional breaking change: explicit Dockerfile/Compose required. |
| 52 | `bb77395f` | fix(config): validate the initial lease and per-extension cap independently | No actionable issue found in changed code and relevant target callers/tests. |
| 53 | `c5dee2a1` | feat(api): expose caller-owned ports and effective instance lifetime in challenge details | R10: advertised lifetime stale after global-default changes. |
| 54 | `e718734d` | refactor(staging): archive source paths once and drop obsolete generated-file overlays | No actionable issue found in changed code and relevant target callers/tests. |
| 55 | `e3110840` | fix(assets): stage only declared downloads and remove stale files on redeploy | R9: asset directory permissions depend on restrictive umask. |
| 56 | `29a577c3` | fix(compose): wait for project readiness and test the custom-file spawn and teardown path | Readiness change intentional; Compose version/timeout gotcha. |

### Batch 7

| # | Commit | Subject | Verdict |
|---|---|---|---|
| 57 | `b01e0ded` | fix(deploy): publish shared ports and runtime status in one transaction after allocation | R7: removed legacy global-port constraint migration. |
| 58 | `e0109075` | refactor(database): use GORM v2 consistently and remove the unused SQLite driver | No actionable issue found in changed code and relevant target callers/tests. |
| 59 | `ed072123` | fix(competition): allow play with the default unscheduled configuration | No actionable issue found in changed code and relevant target callers/tests. |
| 60 | `c3d2521e` | fix(api): apply deployment visibility and author, tag and score filters consistently | Visibility/filter tightening intentional; no actionable defect found. |
| 61 | `a5168a0c` | refactor(runtime): share Docker and Compose startup, port ownership and rollback across deployments | No actionable issue found in changed code and relevant target callers/tests. |
| 62 | `8f98dec0` | fix(compose): require each managed variable to bind one valid host port | Stricter managed-port syntax intentional; no actionable defect found. |
| 63 | `ce47041a` | fix(scoring): commit the winning solve, points and rescore request atomically | No actionable issue found in changed code and relevant target callers/tests. |
| 64 | `18a2fbee` | refactor(database): declare fresh schema constraints on models and remove legacy data rewrites | R6: legacy duplicate submissions can prevent startup. |
| 65 | `fbf56f7b` | refactor(cache): register and release port batches with single Redis commands | No actionable issue found in changed code and relevant target callers/tests. |

### Batch 8

| # | Commit | Subject | Verdict |
|---|---|---|---|
| 66 | `d6361c21` | fix(api): redact other contestants’ email addresses in profiles and exports | No actionable issue found in changed code and relevant target callers/tests. |
| 67 | `aaf5751d` | refactor(config): restore staged runtime defaults once for redeploy and spawn | No actionable issue found in changed code and relevant target callers/tests. |
| 68 | `aba245ce` | test(instances): reach advertised Docker and Compose ports and verify a player solve | No actionable issue found in changed code and relevant target callers/tests. |
| 69 | `ee78dde8` | docs(challenges): describe explicit images, declared assets and managed Compose bindings | Intentional authoring contract changes documented. |
| 70 | `09810428` | test(cli): probe the allocated host binding instead of the container port | Syntax checked; local-worker limitation explicit. |
| 71 | `fd968b0a` | fix(redeploy): retain solves and complete the replacement before releasing the queue slot | R3: retained database row prevents configuration refresh. |
| 72 | `6887cfd7` | refactor(cleanup): stop shared runtimes once and purge from recorded metadata without staged TOML | No actionable issue found in changed code and relevant target callers/tests. |
| 73 | `f6149f78` | fix(queue): preserve live deployment status when a task is pending or rejected | Intentional removal of persisted Queued status. |
| 74 | `1ec764e7` | fix(instances): serialize deployment changes with in-flight player spawns | No actionable issue found in changed code and relevant target callers/tests. |
| 75 | `3d4236d3` | Merge standalone Beast instance support into #462 and keep Hydra downstream | Exact second-parent tree; deliberate feature replacement; R3 carried forward. |
