# SpecWatch Architecture & Engineering Decisions (ADRs)

---

## ADR-01: Go Control Plane + Node.js Playwright Workers (Polyglot Separation)

**Context:** Browser automation requires Playwright's Node.js runtime and heavy Chromium containers, while the orchestration layer benefits from a lightweight, strongly typed, low-memory concurrent server handling fan-out sharding, HMAC webhook verification, S3 streaming, and atomic database rollups.

**Decision:**
- Implement `apps/control-plane` in **Go 1.23** compiled into a single static Alpine binary (`<20 MB`).
- Isolate Chromium execution in stateless, horizontally scalable `apps/worker` containers (`mcr.microsoft.com/playwright`) communicating exclusively over **NATS JetStream** and HTTP callbacks.

---

## ADR-02: NATS JetStream WorkQueue & Explicit Ack Retry Semantics

**Context:** Parallel shards should be distributed fairly across `N` workers without duplicate execution, while surviving transient browser OOMs or network blips.

**Decision:**
- Configure stream `SPECWATCH_JOBS` with `Retention: WorkQueuePolicy` and durable pull consumer `specwatch-playwright-workers` (`AckExplicit`, `AckWait: 90s`, `MaxDeliver: 3`).
- Workers pull up to `WORKER_CONCURRENCY` jobs, reuse a single Chromium process with isolated `browser.newContext()` per shard, `ack()` only after the Control Plane persists results, and `nak(3000)` on unexpected errors so another worker retries automatically.

---

## ADR-03: Race-Free Run Rollup via PostgreSQL `FOR UPDATE`

**Context:** When 4+ shards finish within milliseconds of each other on separate workers, naive read-modify-write updates on `runs.passed_jobs` / `runs.status` lose increments or leave a run permanently stuck in `running`.

**Decision:**
- Every `/v1/internal/jobs/:id/complete` and `/v1/jobs/:id/approve-baseline` call executes `SELECT total_jobs FROM runs WHERE id = $1 FOR UPDATE` inside a database transaction, then aggregates authoritative counts directly from `job_executions` before transitioning `runs.status` to `passed` or `failed`.

---

## ADR-04: Dimension-Safe Pixel Diffing & Baseline Promotion

**Context:** Standard `pixelmatch` throws when `baseline.height !== actual.height`—which happens constantly in real UI regressions (e.g., an unexpected error banner pushing the page down).

**Decision:**
- Pad both decoded PNGs onto a unified `max(w1, w2) × max(h1, h2)` RGBA buffer (`normalizeCanvas`) prior to running `pixelmatch`, ensuring layout-expanding regressions always render an accurate diff heatmap instead of crashing the worker.
- Auto-bootstrap baselines on the first execution of any `(suite_id, shard_key)` pair, and support 1-click baseline promotion using MinIO server-side `CopyObject` (`actual.png` → `baselines/{suiteId}/{shardKey}.png`) paired with transactional run recalculation.

---

## ADR-05: Deterministic Built-in Demo Target (`/demo-target`)

**Context:** Visual regression demos that point to third-party public websites break unpredictably due to ads, A/B tests, or bot blockers.

**Decision:**
- Serve a self-contained SaaS checkout page at `/demo-target?variant=stable|regression&plan=...&coupon=...` directly from the Go Control Plane so reviewers and CI pipelines can deterministically verify zero-diff baselines, layout-shift pixel diffs, functional assertion failures, and browser `console.error` capture completely offline.
