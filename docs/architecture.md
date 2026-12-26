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
- Broadcast lightweight `LiveEvent` JSON envelopes (`run.created`, `run.updated`, `job.started`, `job.completed`, `baseline.updated`) over NATS Core subject `specwatch.events`.
- Expose `GET /v1/events/stream` as a standard SSE endpoint backed by a per-connection NATS subscription with 15s heartbeat keep-alives so multiple Control Plane replicas can fan out real-time updates seamlessly.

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

## ADR-05: Immutable S3 Baseline Versioning & Race-Free Rollback

**Context:** Reviewers occasionally approve a visual baseline by mistake and need instant rollback without re-running old Git commits. Furthermore, two reviewers clicking **Approve** concurrently on the same shard must never collide on `version_num`.

**Decision:**
- Acquire `SELECT pg_advisory_xact_lock(hashtext(suiteId || ':' || shardKey))` inside `promoteJobBaselineTx` before computing `COALESCE(MAX(version_num), 0) + 1`.
- Perform two MinIO server-side `CopyObject` calls per approval:
  1. `actual.png` → canonical `baselines/{suiteId}/{shardKey}.png` (read by workers)
  2. `actual.png` → immutable archive `baselines/{suiteId}/{shardKey}/v{N}.png` (recorded in `baseline_versions`)
- 1-click rollback (`POST /v1/suites/:id/baselines/:shardKey/rollback`) copies archived `v{N}.png` back over the canonical key and records a `baseline.rollback` event in `audit_logs`.
- The first baseline (`v1`) is created by the control plane, never by a worker, and only when a job reports `passed`; it takes the same advisory lock, so concurrent first runs of a shard produce exactly one `v1`.
- Only a `visual_diff` (or `passed`) job can be promoted; a job whose functional steps failed is refused with `409`.
- Verified under Layer 4 Stress Testing: the contended shard is bootstrapped at `v1` and 10 concurrent approvals then produce gapless `v2..v11`.
- Known limits: the canonical key is overwritten in place and the S3 copies are not part of the database transaction (roadmap R2-01).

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
- Implement standard HS256 JWT signing/verification with `crypto/hmac` + `crypto/sha256`, enforcing 4-tier RBAC (`viewer < reviewer < admin < owner`) on REST/SSE routes and `X-Worker-Token` constant-time checks on `/v1/internal/*`.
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
- `/complete` accepts only `passed | failed | visual_diff`, only artifact keys under `runs/<runId>/`, and only once: a report for a job that is already terminal is acknowledged with `ignored: true` and changes nothing.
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
