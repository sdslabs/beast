# PR #460 findings — status after the combined PR

## Scope and result

Compared the 22 retained observations in `.pi/artifacts/beast-pr-460-merge-readiness-review.html` (head `c69b83b3`) with `tentallaum-review` at `3d4236d33ebac12cc8d9b8097d447b8e95a59b79`.

**Result: 1 fixed, 1 superseded by removal of the affected workflow, 20 unresolved.** IDs below are the original PR #460 IDs, not the IDs in `gqvz-commit-review.md`.

Three reviewers divided the findings R1–R8, R9–R15 and R16–R22, checking current source, callers and narrow history/diffs. Classification is primarily source/control-flow analysis, not live-infrastructure reproduction. No tracked source code was changed.

## What this PR does resolve

### R18 — Fixed: static-only assets retain source mode 0600

**Fix: `e3110840` — stage only declared downloads and remove stale files on redeploy.**

Static-only deployment now uses common staging (`core/manager/pipeline.go:314–320`), which invokes `stageAssets` (`core/manager/pipeline.go:58–60`). Each selected asset is explicitly chmodded to `0644` at `core/manager/static.go:132`. A source file's `0600` mode therefore no longer carries into the public copy.

**Limits:** This fixes the original file-permission issue, not the stale bind-mount issue R17. A separate problem remains under restrictive controller umasks: parent directories created by `MkdirAll(..., 0755)` are not explicitly chmodded and may be inaccessible to nginx UID 101. That separate issue is R9 in the newer gqvz review; it does not mean source-file mode preservation remains unfixed.

### R2 — Superseded: generated launchers require capabilities the runtime drops

**Removal: `9544b2f3` — replace generated build scripts with explicit Dockerfile or Compose contexts.**

The generated entrypoint/xinetd workflow responsible for this exact finding is gone. Configuration requires Compose or an explicit Dockerfile (`core/config/challenge.go:336–350`). Runtime capability dropping remains (`pkg/cr/containers.go:281`, `pkg/remoteManager/container.go:26`).

**This is removal of the incompatible workflow, not a repair of generated images.** Existing challenges must convert their definitions; previously built generated images or author-supplied images requiring identity/ownership transitions can still fail under the runtime policy. No arbitrary-image startup guarantee was established.

## Full status matrix

| Original ID | Original issue | Status at `3d4236d3` | Current evidence |
|---|---|---|---|
| R1 — P1 | Teardown can delete home through path alias | **Unresolved** | `scripts/teardown.sh:53–58` still checks literal `/` and `$HOME`, not canonical aliases such as `$HOME/`, before recursive removal. |
| R2 — P1 | Generated containers conflict with capability dropping | **Superseded by removal** | `9544b2f3` removes generation; explicit contexts required at `core/config/challenge.go:336–350`. Old/custom images still need compatibility checks. |
| R3 — P1 | Scalar persisted instance ports unreadable as arrays | **Unresolved** | `core/cache/instance.go:21,79–83,135–140` still uses array-only direct JSON decoding; no legacy decoder/migration. |
| R4 — conditional P1 | Duplicate notification titles prevent migration/startup | **Unresolved** | `core/database/notification.go:12` retains uniqueness; `core/database/database.go:106–108` migrates without duplicate reconciliation. GORM v2 conversion does not resolve conflicting data. |
| R5 — P2 | Missing-author creation branch unreachable | **Unresolved** | `core/database/user.go:104–112` returns not-found; `core/manager/utils.go:132–135` aborts before password-authorized creation at `:161–180`. |
| R6 — P2 | Redis deletion list reused as set without migration | **Unresolved** | Same key at `utils/cache.go:14`; `SADD`/`SMEMBERS` at `core/cache/instance.go:294,323`. Legacy lists cause `WRONGTYPE`; deletion Lua can also modify state before its later type error at `:176–181`. |
| R7 — P2 | Legacy `IMAGE_NA_` treated as real image IDs | **Unresolved** | `core/manager/pipeline.go:108–110`, `core/manager/challenge.go:638–640` pass nonempty IDs to cleanup. `core/utils/cleanup.go:63–75` propagates removal errors; no placeholder migration. |
| R8 — P2 | Expanded worker/Git secret paths discarded | **Unresolved** | `core/config/config.go:264–277` saves worker before validating its copy; Git validation ranges over copies at `:294–300`. Mutations at `:406–410,440` are not written back. |
| R9 — P2 | Setup `BEAST_HOME` differs from Go runtime home | **Unresolved** | `setup.sh:7–8` honors custom home; `core/constants.go:11` always uses `$HOME/.beast`, consumed by `core/config/config.go:741`. |
| R10 — P2 | SSE clients exhaust HTTP shutdown drain | **Unresolved** | `api/main.go:204–208` drains before hub shutdown; live streams at `api/notification.go:231–250`; hub closes later at `cmd/beast/run.go:201–214`. Timeout still lacks explicit survivor close/join. |
| R11 — P2 | Shutdown waits through noncancellable health sweep | **Unresolved** | Probes lack context at `core/manager/health_check.go:81–104,161–174`; cancellation checked outside cycle at `:177–198`; API joins the worker. |
| R12 — P2 | Exec timeout disconnects but may not stop command | **Unresolved** | Local attachment close at `pkg/cr/exec.go:87–103`; remote SSH/session close at `pkg/remoteManager/exec.go:82–87`; no reliable in-container process-tree termination. Not a demonstrated privilege escalation. |
| R13 — P2 | SSH setup occurs before request cancellation handling | **Unresolved** | `pkg/remoteManager/exec.go:60–76` creates/starts session before cancellation branch. `pkg/remoteManager/ssh.go:222–248` has no request context. |
| R14 — P2 | Fixed-score points edits rejected by min=max bounds | **Unresolved** | Defaults retained at `core/manager/utils.go:194–203`; unconditional bounds at `api/config.go:78–86` reject every different fixed score. |
| R15 — P2, incomplete hardening | Descendants/output pipes can outlive command deadlines | **Unresolved** | `pkg/cr/runtime_command.go:62–71`, `utils/command.go:51–58`, `pkg/remoteManager/file.go:34–43` still lack bounded pipe wait/process-group cancellation. This was not a new ability to hang versus base. |
| R16 — P2 | Start rollback uses expired context and loses runtime ID | **Unresolved** | `pkg/cr/containers.go:195–196,255–261` shares start/removal context and returns empty ID on failure. Caller `core/manager/runtime.go:92–100` can free ports while runtime remains. |
| R17 — P2 | Static mounts omit new challenges or retain old directories | **Unresolved** | Mount snapshot at `core/manager/static.go:53–68`; restage still removes/recreates public directories at `:114–135`. Declared-asset staging does not refresh mounts. |
| R18 — P2 | Static-only source mode 0600 makes downloads unreadable | **Fixed** | `e3110840` routes static-only deployment through common staging and explicitly chmods selected files to `0644`, `core/manager/static.go:132`. Separate directory/umask caveat above. |
| R19 — P2 | Hidden status 2 can log in but loses protected access | **Unresolved** | Hide sets 2 at `api/admin.go:44–45`; login rejects only 1 at `api/auth.go:179–184`; protected auth/management/exec reject all nonzero statuses at `api/auth.go:72–75`, `api/challenge_authorization.go:26–28`, `api/exec.go:70–71`. |
| R20 — P2 | Commit/verify Swagger annotations swapped | **Unresolved** | Opposite operation annotations remain at `api/manage.go:325–326,354–355` versus actual routes at `api/router.go:88–89`. Generating Swagger does not correct the source annotations. |
| R21 — P3 | Persistent worker queue retains every error forever | **Unresolved** | `pkg/workerpool/pool.go:24–36` appends without limit and returns copies rather than draining; workers record at `:104–106`; API queue remains persistent at `api/main.go:119–120`. |
| R22 — P3, incomplete hardening | Reset JWT not tied to a specific consumed grant | **Unresolved** | No grant ID in `pkg/auth/token.go:108–120`; reset consumes current verified email/purpose record at `api/auth.go:329–336`, `core/database/otp.go:104–117`. A later grant can reauthorize a still-valid earlier token. Base already allowed replay. |

## Verification and confidence

- Reviewers confirmed target HEAD and inspected the original artifact plus current implementations/callers and relevant changes since `c69b83b3`.
- Passed: `GOPROXY=off GOTOOLCHAIN=local go test ./core/manager -run '^TestStaticRestagePublishesOnlyDeclaredFiles$' -count=1`.
- Passed: `GOPROXY=off GOTOOLCHAIN=local go test ./pkg/workerpool -count=1`.
- The static test stages source files created with mode `0600`, but does **not** assert resulting permissions or actual nginx readability. The R18 conclusion follows from explicit file normalization in source.
- No destructive teardown, live migration, reset replay, stalled SSH, Docker startup/rollback, SSE drain, nginx serving, or generated Swagger mapping reproduction was performed in this follow-up.

## Bottom line

This PR removes the generated-runtime incompatibility by changing the challenge-authoring contract and fixes the specific static-only `0600` file issue. It does **not** resolve most of the PR #460 merge-readiness concerns, including the teardown data-loss guard, persisted-instance compatibility, conditional notification migration failure, or lifecycle/cancellation problems. The prior request-changes assessment is not cleared by these changes alone.
