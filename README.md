# SpecWatch v2.1

**Distributed Data-Driven Playwright & Visual Regression Runner — Go 1.23 Control Plane + NATS JetStream/Core SSE + MinIO S3 Versioned Baselines + Real Chromium Workers + Next.js 15 Console.**

SpecWatch expands declarative E2E test specifications across **data matrices × multi-viewport grids** into parallel sharded browser jobs on NATS JetStream, executes them in isolated headless Chromium contexts with **dynamic CSS region masking**, **automatic flake-detection retries**, and **navigation-timing telemetry**, computes dimension-safe pixel diffs via `pixelmatch`, archives immutable baseline versions in MinIO S3 with **1-click rollback**, streams live execution updates over **NATS Core SSE**, exports **CI-standard JUnit XML**, and dispatches **HMAC-SHA256 signed Slack/Discord/Generic webhooks**.

---

## Key Engineering Highlights

- **Go 1.23 Control Plane, Matrix Expander & 15-Action DSL:** Computes the Cartesian product of `dataset rows × viewports`, validates 15 Playwright actions (`goto`, `fill`, `click`, `selectOption`, `hover`, `press`, `waitForSelector`, `waitForTimeout`, `assertVisible`, `assertText`, `assertUrl`, `assertAttribute`, `assertCount`, `injectCss`, `screenshot`), interpolates `{{var}}` templates strictly, and rolls up parent run status atomically under PostgreSQL `SELECT ... FOR UPDATE` row locks.
- **4-Tier RBAC Authentication & Worker Guard:** `scrypt` password hashing + HS256 JWT access/refresh tokens with role hierarchy (`viewer < reviewer < admin < owner`), and `X-Worker-Token` protection on internal worker callbacks. No secret has a built-in default: the control plane and the workers refuse to start without `JWT_SECRET` (≥ 32 chars), `WORKER_TOKEN`, `WEBHOOK_HMAC_SECRET` and the MinIO credentials. Self-registration is off unless `ALLOW_SIGNUP=true` and only ever creates viewers. A token in the query string is accepted by the SSE endpoint only.
- **Dynamic Region Masking (`maskSelectors`) & Dimension-Safe Pixel Diffing:** Resolves CSS mask selectors in real Chromium, lets Playwright paint them out of the capture itself (`mask`, animations disabled, caret hidden) and paints the same boxes, in page coordinates, onto the baseline canvas after `(maxW × maxH)` normalization so moving clocks/timestamps/ads yield **`0.00%` false positives** while real unmasked regressions are flagged cleanly. The comparison fails closed: a baseline that is missing or unreadable fails the job, and a storage outage is retried rather than reported as a pass.
- **Immutable Baseline Versioning & 1-Click S3 Rollback:** Serializes concurrent approvals per `(suiteId, shardKey)` using PostgreSQL `pg_advisory_xact_lock`, archives every promoted screenshot to `baselines/{suiteId}/{shardKey}/v{N}.png` in MinIO, and supports instant rollback to any historical version with audit trail logging.
- **Auto-Retry Flake Detection & Analytics:** Shards configured with `maxRetries` automatically retry transient failures in fresh browser contexts, tag recovered shards as **`isFlaky = true` (`attemptCount > 1`)**, and aggregate per-shard flake rate, pass-rate trend, and **p95 execution duration** (`PERCENTILE_CONT(0.95)`).
- **Hybrid NATS JetStream + Real-Time NATS Core SSE:** Uses JetStream `WorkQueuePolicy` (`SPECWATCH_JOBS`, `AckExplicit`, `AckWait: 60s`, `MaxDeliver: 5`, `MaxAckPending: 256`, `Duplicates: 2m`) for horizontal shard dispatch — workers pull one message per free slot, extend the ack deadline while a job runs, and a control-plane reaper republishes or fails jobs that were lost, orphaned or overdue so a run always terminates — and NATS Core pub/sub (`specwatch.events`) to push live `run.created`, `job.started`, `job.completed`, and `baseline.updated` events to the Next.js 15 dashboard via `GET /v1/events/stream`.
- **4-Mode Visual Diff Inspector & Run Operations:** Interactive **Split-Slider Curtain**, **Onion Skin Opacity Blend**, **Side-by-Side (3-up)**, and **Diff Heatmap** inspector with navigation-timing metrics (`TTFB`, `DCL`, `Load`, slow requests; not LCP/CLS/INP), **Bulk Approve All Diffs**, **Retry Failed Shards**, **Run Cancellation**, **Interval Scheduler** (fixed period in minutes), **JUnit XML Export**, and **Worker Fleet Heartbeat Monitor**.
- **Outgoing Signed Webhooks & CI Triggers:** Inbound GitHub Actions trigger (`POST /v1/webhooks/ci`) verified with constant-time `X-SpecWatch-Signature-256`, plus outbound Slack Block Kit, Discord Embed, and Generic JSON alerts with persistent delivery audit logs (`webhook_deliveries`).
- **Destination Guard (anti-SSRF):** Suite targets, `goto` steps, run overrides and webhook URLs must be `http(s)` and resolve only to public addresses unless the host is on the operator's `ALLOWED_TARGET_HOSTS` list. The control plane validates when a suite is saved and again when a run is triggered; each worker additionally routes all Chromium traffic through a local egress proxy that re-checks every request, redirect and subresource against the same list. Screenshots are served only through short-lived HMAC-signed URLs handed out by authenticated API responses.

---

## Architecture

```mermaid
flowchart LR
    UI["Next.js 15 Dashboard<br/>(RBAC · 4-Mode Diff · Fleet · Analytics)"] -->|"JWT REST API"| CP["Go 1.23 Control Plane<br/>(chi + pgx + Matrix + RBAC + Scheduler + Reaper)"]
    CP -.->|"GET /v1/events/stream<br/>(NATS Core SSE)"| UI
    CI["GitHub Actions CI"] -->|"HMAC-SHA256 /v1/webhooks/ci<br/>GET /v1/runs/:id/junit.xml"| CP
    CP -->|"Runs, Shards, Versions,<br/>Heartbeats, Audit Logs"| PG[("PostgreSQL 16<br/>(FOR UPDATE + Advisory Locks)")]
    CP -->|"JetStream SPECWATCH_JOBS<br/>+ Core specwatch.events"| NATS[("NATS 2.10<br/>JetStream + Core")]
    NATS -->|"Durable Pull Consumer<br/>(AckExplicit)"| W1["Playwright Worker 1<br/>(Chromium behind egress proxy<br/>+ Masking + Flake Retry)"]
    NATS -->|"Horizontal Scale"| W2["Playwright Worker N"]
    W1 -->|"Upload actual/diff PNGs (runs/...)<br/>Download baseline PNG"| S3[("MinIO S3<br/>baselines/.../vN.png")]
    W1 -->|"X-Worker-Token: start / heartbeat /<br/>release / complete + fleet heartbeats"| CP
    CP -->|"Signed Slack / Discord / Generic<br/>Webhooks"| WH["Alert Receivers"]
    CP --> S3
```

Full architectural decision records (ADR-01 through ADR-10) are documented in [docs/architecture.md](docs/architecture.md).

---

## Quickstart

```bash
make env   # creates .env from .env.example with freshly generated secrets
make up    # docker compose up --build --scale worker=2
```

`.env.example` enables **demo mode** (`AUTO_SEED=true`) and binds every published port to `127.0.0.1`.

- **Dashboard & Visual Diff Inspector:** http://localhost:3000
- **Go Control Plane API & Health:** http://localhost:8080/health
- **Built-in Demo Target App (Live Clock + Flake Simulator, demo mode only):** http://localhost:8080/demo-target?variant=stable&plan=pro&coupon=SAVE20
- **MinIO Console:** http://localhost:9001 (credentials: `MINIO_ACCESS_KEY` / `MINIO_SECRET_KEY` from `.env`)
- **NATS JetStream Monitor:** http://localhost:8222

### Demo mode (`AUTO_SEED=true`)

Demo mode seeds two suites and three accounts and shows **1-click sign-in buttons** on the login screen. The buttons call `POST /v1/auth/demo-login`, which exists only in demo mode; the seeded accounts get a random password at every start, so there is no shared demo password. **Anyone who can reach the API can sign in as owner while demo mode is on — keep it on loopback.**

| Role | Demo account | Permissions |
|---|---|---|
| **Owner** | `owner@specwatch.dev` | Full access: Suites CRUD, Webhooks, Audit Trail, Approvals, Rollbacks, delete suites |
| **Reviewer** | `reviewer@specwatch.dev` | Trigger runs, cancel/retry shards, approve & rollback baselines |
| **Viewer** | `viewer@specwatch.dev` | Read-only runs, visual diffs, baselines, analytics, and JUnit XML |

### Running it for real

Set `AUTO_SEED=false`, create the first owner with `BOOTSTRAP_OWNER_EMAIL` / `BOOTSTRAP_OWNER_PASSWORD` (≥ 12 characters), and list the internal hosts your suites are allowed to open in `ALLOWED_TARGET_HOSTS` (same value for the control plane and the workers). There is currently no API to change a user's role; `admin` exists in the hierarchy but can only be assigned in the database.

### Try the Full Workflow in 30 Seconds
1. Open http://localhost:3000 and click **Owner Demo** to authenticate — the **`LIVE SSE`** badge illuminates immediately.
2. Open **Worker Fleet & Webhooks** to confirm your live Playwright Chromium workers are reporting heartbeats (`ONLINE`).
3. Click **Run Stable Matrix** on *Checkout & Pricing Data Matrix* → 4 parallel shards execute in Chromium with `[data-testid="live-clock"]` masked (`0.00%` diff despite a ticking clock). Because all four pass, the control plane promotes their screenshots to `v1` baselines in MinIO S3.
4. Click **Inject Regression Run** → deterministic `variant=regression` shifts the layout, breaks the `SAVE20` discount assertion, and triggers a browser `console.error`. The two `pro-save20` shards end as `failed` (assertion), the two `starter-standard` shards as `visual_diff`.
5. Click a `visual_diff` shard card to compare with **Split-Slider Curtain** or **Onion Skin**, inspect timing metrics & masked boxes, click **Approve as New Baseline** (creates `v2`), then visit **Baselines & Rollback** to roll back to `v1`. A shard whose steps failed cannot be approved.

---

## 5-Layer Testing Pyramid & Verified Results

SpecWatch ships with five test layers. Results below were measured on 2026-12-26 against Postgres 16, NATS 2.10 and MinIO from `docker-compose.yml`:

| Layer | Scope & Stack | Command | Verified Result |
|---|---|---|---|
| **Layer 1: Unit** | Go (`auth`, `config`, `matrix`, `junit`, `netguard`, `webhook`) + Worker (`pixelmatch` diff & masking, egress policy & proxy, job lifecycle, config) | `make test-go && make test-worker` | **22 Go unit tests + 71 worker unit tests pass** (coverage: `config 92.3%`, `junit 91.7%`, `netguard 91.1%`, `matrix 90.5%`, `webhook 84.8%`, `auth 76.2%`) |
| **Layer 2: Component** | Next.js 15 Dashboard (Vitest + React Testing Library + happy-dom: `AuthGate`, `VisualDiffViewer`, `SuiteBuilderModal`, `BaselinesView`) | `make test-web` | **5/5 component tests pass** |
| **Layer 3: Real Multi-Service Integration** | Go Control Plane (`-tags=integration`) vs real Postgres + NATS + MinIO; Worker vs real Chromium + MinIO (`chromium.int.test.ts`) and vs real NATS JetStream (`consumer.int.test.ts`) | `make test-go-int && make test-worker-int` | **13 Go integration tests + 6 worker integration tests pass** (`api` package coverage 64.5%): SSRF rejections, signed artifact URLs, job state machine & idempotent callbacks, baseline bootstrap rules, reaper sweeps, masking below the fold, fail-closed compare, egress proxy incl. redirects, exactly-once execution when jobs outlast the ack deadline |
| **Layer 4: Concurrency Stress** | 24 parallel shard completions (`FOR UPDATE` rollup, 20 concurrent first-baseline bootstraps) + 10 concurrent baseline approvals on the same shard (`pg_advisory_xact_lock`); whole Go suite also run with `-race` | Included in `make test-go-int` | **Exact `24/24` rollup, 20 baselines bootstrapped, gapless `v1..v11` on the contended shard, no data race reported** |
| **Layer 5: Real Browser E2E** | Full stack (Postgres + NATS + MinIO + Go Control Plane + Chromium Worker + Next.js 15) driven by real Playwright Chromium | `make test-e2e` | **One sequential scenario with 3 stages passes** (Auth/SSE/Fleet/Suite Builder → Stable & Regression Matrix → signed images, approve refused for a failed shard, Baseline v2 approval, S3 rollback, Analytics & JUnit XML) |

---

## API Reference (v2.1)

| Method & Path | Auth / Role | Purpose |
|---|---|---|
| `GET /health` | Public | Liveness plus `demoMode` / `signupEnabled` flags for the login screen; no infrastructure details |
| `GET /v1/system/status` | Viewer+ | Diagnostics for PostgreSQL, NATS JetStream, MinIO, and online worker count |
| `GET /demo-target` | Public, demo mode only | Offline deterministic checkout app (`variant`, `plan`, `coupon`, `flakeKey`) |
| `POST /v1/auth/login`, `/refresh` | Public | Scrypt + HS256 JWT authentication |
| `POST /v1/auth/register` | Public, only if `ALLOW_SIGNUP=true` | Self-registration; the new account is always a viewer |
| `POST /v1/auth/demo-login` | Public, demo mode only | Passwordless sign-in as a seeded demo account (`{"role": "owner" \| "reviewer" \| "viewer"}`) |
| `GET /v1/auth/me` | Viewer+ | Current authenticated principal |
| `GET /v1/events/stream` | Viewer+ (`?token=`) | Real-time NATS Core SSE event stream |
| `GET /v1/suites`, `POST /v1/suites`, `PATCH /v1/suites/:id`, `DELETE /v1/suites/:id` | Viewer / Admin / Admin / Owner | Manage Data-Driven Playwright suites, masks, retries, schedule & webhooks. Target and webhook URLs pass the destination guard |
| `POST /v1/suites/:id/runs` | Reviewer+ (`targetOverrideUrl`: Admin+) | Expand `dataset × viewports` matrix and publish shards to NATS JetStream; `varOverrides` may not set `baseUrl` |
| `GET /v1/runs`, `GET /v1/runs/:id` | Viewer+ | List runs and inspect sharded `job_executions` + Web Vitals + masks |
| `POST /v1/runs/:id/cancel` | Reviewer+ | Cancel an active run: queued shards are skipped when delivered, running shards are stopped at their next heartbeat |
| `POST /v1/runs/:id/retry-failed` | Reviewer+ | Spawn a targeted rerun for failed / visual-diff shards only, with the original run's `varOverrides` |
| `POST /v1/runs/:id/approve-all-diffs` | Reviewer+ | Bulk promotion of all `visual_diff` shards in a run (one DB transaction; the S3 copies are not transactional) |
| `GET /v1/runs/:id/junit.xml` | Viewer+ | Export CI-compatible JUnit XML test report |
| `POST /v1/jobs/:id/approve-baseline` | Reviewer+ | Promote `actual.png` of a `visual_diff` job to canonical S3 baseline + archived `vN`; `409` for a job whose steps failed |
| `GET /v1/suites/:id/baselines` | Viewer+ | List canonical baselines and version history |
| `POST /v1/suites/:id/baselines/:shardKey/rollback` | Reviewer+ | Copy archived `vN.png` back to canonical baseline in MinIO S3 |
| `GET /v1/suites/:id/analytics` | Viewer+ | Pass-rate trend, per-shard flakiness rate, and p95 latency breakdown |
| `GET /v1/workers` | Viewer+ | Live Chromium worker fleet status & heartbeats |
| `POST /v1/suites/:id/webhooks/test`, `GET /v1/suites/:id/webhooks/deliveries` | Admin / Viewer | Send signed test ping and inspect outgoing webhook delivery logs |
| `GET /v1/audit-logs` | Admin+ | Governance audit trail (approvals, rollbacks, suite changes) |
| `POST /v1/webhooks/ci` | HMAC-SHA256 | Trigger matrix runs from GitHub Actions (`X-SpecWatch-Signature-256`) |
| `GET /v1/artifacts/*?exp=&sig=` | Signed URL | Stream baseline, actual, and diff PNGs from MinIO S3. The URL comes from an authenticated API response (`baselineUrl` / `actualUrl` / `diffUrl` / `url`) and is valid for one to two `ARTIFACT_URL_TTL_SEC` windows (default 300 s) |
| `POST /v1/internal/jobs/:id/start`, `/heartbeat`, `/release`, `/complete`; `POST /v1/internal/workers/heartbeat` | `X-Worker-Token` | Worker protocol: claim a job under a lease, renew it, hand it back, report the result once (idempotent) |

---

## Tech Stack

| Component | Stack |
|---|---|
| Control Plane | Go 1.23, `chi/v5`, `pgx/v5`, `nats.go` (JetStream + Core), `minio-go/v7`, `golang.org/x/crypto/scrypt` |
| Browser Workers | Node.js 22, TypeScript, Playwright 1.66.1 (Chromium; client, lockfile and Docker image pinned to the same release), `pixelmatch`, `pngjs`, AWS SDK S3 |
| Frontend Dashboard | Next.js 15 (App Router), React 19, Tailwind CSS v4, Lucide Icons, Vitest + React Testing Library |
| Infrastructure & CI | PostgreSQL 16, NATS 2.10, MinIO S3, Docker Compose, GitHub Actions (5 jobs: Go, worker, web, full-stack E2E, Docker image build) |
