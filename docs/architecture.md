# SpecWatch Architecture & Engineering Decisions (ADRs)

---

## ADR-01: Go Control Plane + Node.js Playwright Workers (Polyglot Separation)

**Context:** Browser automation requires Playwright's Node.js runtime and heavy Chromium containers, while the orchestration layer benefits from a lightweight, strongly typed, low-memory concurrent server handling fan-out sharding, RBAC auth, HMAC webhook verification, S3 streaming, SSE broadcasting, and atomic database rollups.

**Decision:**
- Implement `apps/control-plane` in **Go 1.23** compiled into a single static Alpine binary (`<20 MB`).
- Isolate Chromium execution in stateless, horizontally scalable `apps/worker` containers (`mcr.microsoft.com/playwright`) communicating exclusively over **NATS JetStream** and `X-Worker-Token`-authenticated HTTP callbacks.

---

## ADR-02: Hybrid NATS JetStream WorkQueue + NATS Core Live SSE

**Context:** Parallel browser shards require durable at-least-once work-queue semantics so no job is dropped if a worker OOMs, while the Next.js 15 dashboard needs sub-second live UI updates without aggressive HTTP polling.

**Decision:**
- Configure JetStream stream `SPECWATCH_JOBS` with `Retention: WorkQueuePolicy`, `Duplicates: 2m`, and durable pull consumer `specwatch-playwright-workers` (`AckExplicit`, `AckWait: 60s`, `MaxDeliver: 5`, `MaxAckPending: 256`). Workers pull one message per free slot (`consumer.next`) and call `msg.working()` while a job runs, so a job may outlast `AckWait` without being redelivered. See ADR-09 for what happens when a message or a worker is lost.
- Broadcast lightweight `LiveEvent` JSON envelopes (`run.created`, `run.updated`, `job.started`, `job.completed`, `job.reviewed`, `baseline.updated`) over NATS Core subject `specwatch.events`.
- Expose `GET /v1/events/stream` as a standard SSE endpoint backed by a per-connection NATS subscription with 5s keep-alives (each one also checks that the session still exists) so multiple Control Plane replicas can fan out real-time updates seamlessly.

---

## ADR-03: Race-Free Run Rollup via PostgreSQL `FOR UPDATE`

**Context:** When 24+ shards finish within milliseconds of each other on separate workers, naive read-modify-write updates on `runs.passed_jobs` / `runs.status` lose increments or leave a run permanently stuck in `running`.

**Decision:**
- Every `/v1/internal/jobs/:id/complete`, `/v1/jobs/:id/approve-baseline`, and `/v1/runs/:id/approve-all-diffs` transaction executes `SELECT total_jobs, status FROM runs WHERE id = $1 FOR UPDATE` inside a PostgreSQL transaction, aggregates authoritative counts directly from `job_executions`, and transitions `runs.status` atomically.
- Verified under Layer 4 Stress Testing with 24 concurrent goroutines completing shards simultaneously (`24/24` exact tally, zero lost updates).

---

## ADR-04: Dimension-Safe Pixel Diffing & Pre-Diff Dynamic Region Masking

**Context:** Standard `pixelmatch` throws when `baseline.height !== actual.height`, and real SaaS pages contain dynamic widgets (live clocks, session IDs, carousels) that generate false-positive visual diffs on every run.

**Decision:**
- Before capturing the full-page screenshot, the Playwright worker resolves every CSS selector in `suite.maskSelectors` via `locator.boundingBox()` and stores the list of `MaskBox` rectangles alongside the job telemetry.
- Pad both decoded PNGs onto a unified `max(w1, w2) × max(h1, h2)` RGBA canvas (`normalizeCanvas`), then paint identical neutral masks (`applyMasksToCanvas`) over all `MaskBox` coordinates on **both** baseline and actual buffers prior to calling `pixelmatch`.
- Result: ticking clocks and dynamic badges produce `0.00%` diff, while genuine unmasked layout shifts or color regressions highlight accurately in rose-500 without crashing the diff engine.

---

## ADR-05: Immutable Baselines and a Version Pointer

**Context:** Reviewers occasionally approve a baseline by mistake and need an instant rollback. Two reviewers may decide on the same shard at the same moment. A baseline used to be an object overwritten in place next to a version archive, copied inside the database transaction: a crash could leave image and version number disagreeing, and an old run showed whatever the baseline had become since.

**Decision:**
- Images are stored by content, `baselines/{suiteId}/{sha256}.png`, and never overwritten. `baseline_versions` is the append-only history. `visual_baselines.current_version` points at the version in force; a composite foreign key guarantees that this version exists.
- The image is stored before the transaction opens. If the transaction then fails, an unreferenced object is left behind and nothing else. No row lock is held across a storage call.
- `/start` records on the job which version it is compared with (`baseline_version`, `baseline_s3_key`). Approval requires a `visual_diff` job and that this version is still current, otherwise `409`. Approval does not touch those fields, so a run keeps showing what was reviewed.
- Rollback only moves the pointer.
- The first baseline is created by the control plane, never by a worker, and only from a `passed` job.
- Every writer of a shard's baseline holds `pg_advisory_xact_lock(hashtextextended(suiteId || ':' || shardKey, 0))`. Lock order everywhere: jobs by `id`, baselines by `shard_key`, then the run.

**Consequence:** of several approvals of one diff exactly one succeeds. A diff made against an older baseline has to be re-run before it can be approved. Unreferenced images are not cleaned up yet.

---

## ADR-06: Auto-Retry Flake Detection & Shard Telemetry

**Context:** Transient network hiccups or cold caches can fail a single shard attempt without representing a deterministic regression; teams need both automatic recovery and visibility into which shards are chronically flaky.

**Decision:**
- Each shard loops up to `1 + maxRetries` attempts inside a fresh isolated `browser.newContext()` per attempt.
- If attempt 1 fails (assertion failure, network 500, or visual diff) and a subsequent retry passes, the shard completes with `status: "passed"`, `isFlaky: true`, and `attemptCount > 1`.
- Each shard also collects Navigation/Resource Timing Web Vitals (`ttfbMs`, `domContentLoadedMs`, `loadMs`, `resourceCount`, `slowRequestsCount`) and feeds PostgreSQL `PERCENTILE_CONT(0.95)` queries powering the Flakiness & Latency Analytics dashboard.

---

## ADR-07: Zero-Dependency Cryptography for RBAC & Webhook Verification

**Context:** Keeping Go Control Plane dependencies minimal reduces supply-chain surface and binary size while maintaining production security standards.

**Decision:**
- Hash passwords with `golang.org/x/crypto/scrypt` (`N=16384, r=8, p=1`) + random 16-byte salt and verify via `crypto/subtle.ConstantTimeCompare`.
- Implement standard HS256 JWT signing/verification (what the tokens contain: ADR-13) with `crypto/hmac` + `crypto/sha256`, enforcing 4-tier RBAC (`viewer < reviewer < admin < owner`) on REST/SSE routes and `X-Worker-Token` constant-time checks on `/v1/internal/*`.
- Sign outgoing Slack, Discord, and Generic failure webhooks with `X-SpecWatch-Signature-256: sha256=<hex>` and persist delivery status/latency/errors in `webhook_deliveries`.

---

## ADR-08: Deterministic Offline Demo Target (`/demo-target`)

**Context:** Visual regression demos pointing to third-party public sites flake due to ads, CDNs, or bot protection.

**Decision:**
- Serve a self-contained SaaS checkout page at `/demo-target?variant=stable|regression&plan=...&coupon=...&flakeKey=...` directly from the Go Control Plane, including:
  - A live ticking `[data-testid="live-clock"]` proving Dynamic Region Masking (`0.00%` diff when masked).
  - Deterministic `variant=regression` injecting a layout-expanding promo banner, wrong coupon math, and a browser `console.error`.
  - Deterministic `?flakeKey=<id>` returning HTTP `500` on the first request and HTTP `200` on retries so integration tests and reviewers can verify flake recovery deterministically offline.

---

## ADR-09: Leased Job State Machine, Outbox on the Job Row, and a Reaper

**Context:** JetStream delivers at least once, workers crash, and a publish can fail after the database transaction that created the run has committed. Without rules on the receiving side a shard could run twice, a late report could overwrite a reviewer's approval, and a run could stay `running` forever.

**Decision:**
- `POST /v1/internal/jobs/:id/start` is the only way a job becomes `running`. It succeeds from `queued`, for the worker that already owns the job, or when the previous owner's lease has expired; otherwise it answers `{skip: true}` and the worker acknowledges the message without opening a browser. The lease (`lease_expires_at`, default 60s) is renewed by `/heartbeat`, which answers `alive: false` once the job is cancelled, finished, taken over or past `JOB_MAX_RUNTIME_SEC`; the worker then closes the browser context. `/release` hands a job back to `queued`.
- `/complete` accepts only `passed | failed | visual_diff`, only artifact keys under `runs/<runId>/`, only from the worker that owns the job, and only once: a report for a job that is already terminal or was taken over by another worker is acknowledged with `ignored: true` and changes nothing.
- Each job row carries its own queue message (`message_json`) and `last_published_at`, written in the transaction that creates the run. Publishing happens after commit; a row whose `last_published_at` is still `NULL` is simply published later. Message ids are `jobId` for the first publish and `jobId:N` afterwards so JetStream's duplicate window never swallows a deliberate republish.
- A reaper (`ReapOnce`, every `REAPER_TICK_SEC`) runs four sweeps with `FOR UPDATE SKIP LOCKED`: publish unpublished jobs; fail jobs running longer than the maximum runtime (`timeout`); re-queue or fail jobs whose lease expired with no takeover (`worker lost`); republish queued jobs whose message is gone while the consumer is idle. A job is republished at most `JOB_MAX_PUBLISHES` times, then failed, and the run is rolled up and its webhook sent like any other finished run.

**Consequence:** every run terminates, and duplicates are harmless. The price is that a worker which dies mid-job is noticed only after its lease and a grace period.

---

## ADR-10: Destination Guard and Signed Artifact URLs

**Context:** Workers open URLs written by users, and the control plane posts webhooks to URLs written by users. Unchecked, both are server-side request forgery primitives (cloud metadata, the MinIO console, files on disk), and screenshots of whatever the browser reached were readable by anyone who could guess an object key.

**Decision:**
- `internal/netguard` allows only `http`/`https` URLs without credentials whose host is on `ALLOWED_TARGET_HOSTS` (entries: host, IP or host:port) or resolves exclusively to public unicast addresses. It is applied when a suite is created or updated, when a run is triggered (suites stored earlier are re-checked), and to every webhook delivery; the webhook HTTP client also re-validates redirects and the address it actually dials.
- `baseUrl` cannot be set through dataset rows or `varOverrides`; `targetOverrideUrl` requires `admin` and passes the same guard.
- Playwright's `context.route` is not called again for redirected requests, so it cannot enforce a destination policy. Each worker instead starts a forward proxy on loopback and launches Chromium with it as the only route out (`<-loopback>` bypass rule, WebRTC restricted to proxied transports). The proxy resolves every destination itself, applies the same rules to navigations, redirects and subresources, and connects to exactly the address it validated. `goto` additionally rejects non-`http(s)` schemes.
- `GET /v1/artifacts/<key>?exp=&sig=` serves an object only with a valid HMAC-SHA256 over `key` and `exp`, using a key derived from `JWT_SECRET`. Signed URLs are produced solely by authenticated API responses and expire after one to two `ARTIFACT_URL_TTL_SEC` windows.

**Consequence:** testing an internal staging site is an explicit operator decision (one allow-list entry, set identically on the control plane and the workers). A user who holds a signed URL can pass it on until it expires.

---

## ADR-11: Versioned Schema Migrations

**Context:** The schema was one idempotent script executed at every start. It could add columns but not change or constrain existing data, and nothing recorded which state a database was in.

**Decision:**
- Numbered SQL files are embedded in the binary and applied once each, in order, under an advisory lock, in one transaction with their entry in `schema_migrations`. This takes about 60 lines, so no migration library was added.
- The first file is the old script, still idempotent, so a database of any earlier release starts from the same point as an empty one.
- Statuses, roles and formats are protected by `CHECK` constraints. Values an earlier release may have stored are mapped to a safe one first (unknown job status to `failed`, unknown role to `viewer`).

**Consequence:** a failed upgrade leaves the database as it was. Migrations go forward only; returning to an older release means restoring a backup.

---

## ADR-12: Review Decisions and the CI Gate

**Context:** A diff could be approved but not rejected, so "nobody has looked" and "this is a bug" looked the same. The CI webhook started a run without any way to learn its result, and used one secret for every suite.

**Decision:**
- `job_reviews` stores every decision with reviewer and note; the latest one is in force. A rejected job stays `visual_diff`, so its run stays failed. Bulk approval never overrules a rejection.
- A CI token belongs to one suite, is shown once and stored as a SHA-256 hash (it is 256 random bits, so a slow hash adds nothing). It opens only `/v1/ci/*`; a run of another suite is `404`. Because an admin creates the token, it may set `targetOverrideUrl`, which still passes the destination guard.
- `GET /v1/ci/runs/:id?wait=` holds the request until the run has finished, at most 55 seconds. The generated workflow repeats it and exits non-zero unless the run passed.
- The older webhook signs `<timestamp>.<body>` and refuses requests more than five minutes old.

**Consequence:** a reviewer's approval turns the run green, and re-running the CI job starts a new run against the new baseline. Until then the pull request stays blocked.

---

## ADR-13: Server-Side Sessions and Owner-Managed Accounts

**Context:** Access tokens lived for a day and carried the role, so a demoted, dismissed or compromised user kept their rights until the token expired. Refresh tokens could be copied and used for a week without anybody noticing. Roles could only be changed in the database, and passwords could be guessed without limit.

**Decision:**
- A session is a row in `sessions`. The access token (15 minutes) contains only its id. Every request reads the session and the user by primary key, so there is nothing to invalidate elsewhere: deleting the row signs the browser out, and roles are always current.
- The refresh token is signed and carries the generation of the session. Refreshing increments the generation. An older generation means the token was copied, and the session ends. The previous generation stays valid for 30 seconds, because several tabs refresh at the same moment and answers get lost.
- Accounts are created by owners. There is no mail server to depend on, so the owner passes on a one-time link (72 hours, stored as a hash, one per user), which also serves as password reset. The token sits in the URL fragment and never reaches a server log. Accounts are disabled, not deleted, so the audit trail keeps its meaning.
- Owners are locked in id order before any account changes, and the acting owner must still be among them. This keeps one active owner even if two demote each other, and stops a request of somebody who has just lost the role.
- Demo accounts are disabled and signed out when the control plane starts with demo mode off: anyone could have opened a session as the demo owner before.
- Browser tabs share one session. When one tab signs in as somebody else, the others follow.
- The dashboard reads the event stream with `fetch`. `EventSource` cannot send a header, so it needed the token in the URL.
- Sign-in attempts are counted per address (IPv6: per /64) and per account, in memory.

**Consequence:** every API request costs one more indexed query. With several control-plane replicas each one counts attempts for itself. Anyone who can try 30 passwords a minute from three addresses can keep an account from signing in while they do so; sessions that are already open are not affected. If the answer to a refresh is lost and the browser retries after more than 30 seconds, the user has to sign in again and the audit trail shows `session.token_reused` although nothing was stolen.

---

## ADR-14: Structured Logs, Metrics on a Private Port, and Two Probes

**Context:** Operators had printf lines without a request id, no numbers, and one health endpoint that mixed "the process is alive" with "its dependencies work". A stuck queue or a dead worker was only visible to somebody looking at the dashboard.

**Decision:**
- Both services log JSON lines with the same field names (`log/slog` in Go, a ten-line function in the worker). The control plane adds the request id through the context, so code that logs does not have to know about it. A caller who disconnects is logged as status 499 and is not an error.
- Metrics are written in the Prometheus text format by about 130 lines of our own code. The control plane needs counters, histograms and gauges read at scrape time; the client library would bring a dozen modules for that. Labels come from fixed sets (route patterns, known methods, statuses), so a caller cannot create time series.
- The state of jobs, queue and workers is read from Postgres and NATS during the scrape instead of being counted in memory. It stays correct across restarts and replicas.
- `/metrics` has a listener of its own (`METRICS_ADDR`, off by default) rather than a login. A forgotten rule in a reverse proxy cannot publish it.
- `/healthz` looks at nothing but the process: restarting the control plane does not repair a database. `/readyz` asks Postgres, NATS and the bucket, and its public answer does not say which one failed.
- Event streams and waiting CI requests end when the process receives SIGTERM. Before that, one open dashboard delayed every shutdown until the timeout.

**Consequence:** when storage is down, `/readyz` takes every replica out of a load balancer, although parts of the dashboard would still work. A control plane that cannot store or show screenshots is treated as not usable. Workers have no metrics endpoint; what they do is visible through heartbeats and job results on the control plane.

## ADR-15: What Counts as a Visual Change

**Context:** Comparisons used one limit, a percentage of the page, with a generous colour tolerance (0.12 on the `pixelmatch` scale), and ignored every pixel that looked like anti-aliasing. One changed digit alters about fifty pixels, 0.005 % of a 1280x800 page. A 70x70 block that changes colour completely is 0.48 % and passed the default limit of 0.5 %. A white page turning light grey, or a button taking another shade of blue, counted as no change at all, and so did a white page that grew by half its height, because transparent padding is compared as white.

Measured in the worker's image: 36 pairs of captures of an unchanged page, taken by two browsers, are identical to the pixel. Nothing has to be tolerated for the sake of rendering noise.

**Decision:**
- New suites allow 5 changed pixels (`maxDiffPixels`); turning a full stop into a comma in 12px text is about ten. The percentage stays, and whichever limit is exceeded first decides. Existing suites start with 0 (no absolute limit), because their owners chose a tolerance.
- Anti-aliased pixels count, because small glyphs consist of little else. The colour tolerance is 0.01 for every suite, about two grey levels.
- A changed page size is always a visual diff, whatever the limits are. What only one of the two pages covers is painted as changed.
- The worker says why a shard is a visual diff, because "0.00 %" on its own is not a reason.
- `/start` also returns where the baseline had been masked. A masked date that became shorter would otherwise leave a strip of the old mask that counts as a change. The baseline's box is only used for an element that was resized in place (same start, end or centre on both axes). If it moved, its old place shows something else, and hiding that would hide real changes.
- `goto` fails on every HTTP status from 400 unless the step names that status in `expected`. A login or "not found" page must not become a baseline by accident. After a failed action the remaining steps are skipped; a failed assertion lets the others run. Assertions wait up to 5 seconds for the right value.

**Consequence:** the first runs after an upgrade can report changes that were there before but went unnoticed; approving them once is enough. Content that changes on every load has to be masked. What is behind a mask can still change unnoticed. Baselines captured with another browser release or other fonts differ everywhere, so updating the worker image means approving the baselines again. Comparing runs on the worker's main thread: about 0.3 s for a normal page, 7 s for one of 20,000 pixels height, during which the other jobs of that worker wait.
