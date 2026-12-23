# SpecWatch v2.0

**Distributed Data-Driven Playwright & Visual Regression Runner — Go 1.23 Control Plane + NATS JetStream/Core SSE + MinIO S3 Versioned Baselines + Real Chromium Workers + Next.js 15 Console.**

SpecWatch expands declarative E2E test specifications across **data matrices × multi-viewport grids** into parallel sharded browser jobs on NATS JetStream, executes them in isolated headless Chromium contexts with **dynamic CSS region masking**, **automatic flake-detection retries**, and **Web Vitals telemetry**, computes dimension-safe pixel diffs via `pixelmatch`, archives immutable baseline versions in MinIO S3 with **1-click rollback**, streams live execution updates over **NATS Core SSE**, exports **CI-standard JUnit XML**, and dispatches **HMAC-SHA256 signed Slack/Discord/Generic webhooks**.

---

## Key Engineering Highlights (v2.0)

- **Go 1.23 Control Plane, Matrix Expander & 15-Action DSL:** Computes the Cartesian product of `dataset rows × viewports`, validates 15 Playwright actions (`goto`, `fill`, `click`, `selectOption`, `hover`, `press`, `waitForSelector`, `waitForTimeout`, `assertVisible`, `assertText`, `assertUrl`, `assertAttribute`, `assertCount`, `injectCss`, `screenshot`), interpolates `{{var}}` templates strictly, and rolls up parent run status atomically under PostgreSQL `SELECT ... FOR UPDATE` row locks.
- **4-Tier RBAC Authentication & Worker Guard:** Full `scrypt` password hashing + HS256 JWT access/refresh tokens with role hierarchy (`viewer < reviewer < admin < owner`), query-token SSE auth, and `X-Worker-Token` protection on internal worker callbacks.
- **Dynamic Region Masking (`maskSelectors`) & Dimension-Safe Pixel Diffing:** Evaluates CSS mask selectors in real Chromium before screenshot capture, paints neutral masks onto both baseline and actual RGBA canvases after `(maxW × maxH)` normalization so moving clocks/timestamps/ads yield **`0.00%` false positives** while real unmasked regressions are flagged cleanly.
- **Immutable Baseline Versioning & 1-Click S3 Rollback:** Serializes concurrent approvals per `(suiteId, shardKey)` using PostgreSQL `pg_advisory_xact_lock`, archives every promoted screenshot to `baselines/{suiteId}/{shardKey}/v{N}.png` in MinIO, and supports instant rollback to any historical version with audit trail logging.
- **Auto-Retry Flake Detection & Analytics:** Shards configured with `maxRetries` automatically retry transient failures in fresh browser contexts, tag recovered shards as **`isFlaky = true` (`attemptCount > 1`)**, and aggregate per-shard flake rate, pass-rate trend, and **p95 execution duration** (`PERCENTILE_CONT(0.95)`).
- **Hybrid NATS JetStream + Real-Time NATS Core SSE:** Uses JetStream `WorkQueuePolicy` (`SPECWATCH_JOBS`, `AckExplicit`, `MaxDeliver: 3`, `Duplicates: 2m`) for fair horizontal shard dispatch and NATS Core pub/sub (`specwatch.events`) to push live `run.created`, `job.started`, `job.completed`, and `baseline.updated` events to the Next.js 15 dashboard via `GET /v1/events/stream`.
- **4-Mode Visual Diff Inspector & Run Operations:** Interactive **Split-Slider Curtain**, **Onion Skin Opacity Blend**, **Side-by-Side (3-up)**, and **Diff Heatmap** inspector with Web Vitals metrics (`TTFB`, `DCL`, `Load`, slow requests), **Bulk Approve All Diffs**, **Retry Failed Shards**, **Run Cancellation**, **Cron Scheduler**, **JUnit XML Export**, and **Worker Fleet Heartbeat Monitor**.
- **Outgoing Signed Webhooks & CI Triggers:** Inbound GitHub Actions trigger (`POST /v1/webhooks/ci`) verified with constant-time `X-SpecWatch-Signature-256`, plus outbound Slack Block Kit, Discord Embed, and Generic JSON alerts with persistent delivery audit logs (`webhook_deliveries`).

---

## Architecture

```mermaid
flowchart LR
    UI["Next.js 15 Dashboard<br/>(RBAC · 4-Mode Diff · Fleet · Analytics)"] -->|"JWT REST API"| CP["Go 1.23 Control Plane<br/>(chi + pgx + Matrix + RBAC + Cron)"]
    CP -.->|"GET /v1/events/stream<br/>(NATS Core SSE)"| UI
    CI["GitHub Actions CI"] -->|"HMAC-SHA256 /v1/webhooks/ci<br/>GET /v1/runs/:id/junit.xml"| CP
    CP -->|"Runs, Shards, Versions,<br/>Heartbeats, Audit Logs"| PG[("PostgreSQL 16<br/>(FOR UPDATE + Advisory Locks)")]
    CP -->|"JetStream SPECWATCH_JOBS<br/>+ Core specwatch.events"| NATS[("NATS 2.10<br/>JetStream + Core")]
    NATS -->|"Durable Pull Consumer<br/>(AckExplicit)"| W1["Playwright Worker 1<br/>(Chromium + Masking + Flake Retry)"]
    NATS -->|"Horizontal Scale"| W2["Playwright Worker N"]
    W1 -->|"Upload actual/diff PNGs<br/>Download baseline PNG"| S3[("MinIO S3<br/>baselines/.../vN.png")]
    W1 -->|"X-Worker-Token Callbacks<br/>+ 10s Heartbeats"| CP
    CP -->|"Signed Slack / Discord / Generic<br/>Webhooks"| WH["Alert Receivers"]
    CP --> S3
```

Full architectural decision records (ADR-01 through ADR-09) are documented in [docs/architecture.md](docs/architecture.md).

---

## Quickstart (1 Command)

```bash
cp .env.example .env
docker compose up --build --scale worker=2
```

- **Dashboard & Visual Diff Inspector:** http://localhost:3000
- **Go Control Plane API & Health:** http://localhost:8080/health
- **Built-in Demo Target App (Live Clock + Flake Simulator):** http://localhost:8080/demo-target?variant=stable&plan=pro&coupon=SAVE20
- **MinIO Console:** http://localhost:9001 (`specwatch` / `specwatch_secret`)
- **NATS JetStream Monitor:** http://localhost:8222

### Seeded Demo RBAC Accounts (1-Click Sign-In on Login Screen)

| Role | Email | Password | Permissions |
|---|---|---|---|
| **Owner** | `owner@specwatch.dev` | `specwatch123` | Full access: Suites CRUD, Webhooks, Audit Trail, Approvals, Rollbacks |
| **Reviewer** | `reviewer@specwatch.dev` | `specwatch123` | Trigger runs, cancel/retry shards, approve & rollback baselines |
| **Viewer** | `viewer@specwatch.dev` | `specwatch123` | Read-only runs, visual diffs, baselines, analytics, and JUnit XML |

### Try the Full v2.0 Workflow in 30 Seconds
1. Open http://localhost:3000 and click **Owner Demo** to authenticate — the **`LIVE SSE`** badge illuminates immediately.
2. Open **Worker Fleet & Webhooks** to confirm your live Playwright Chromium workers are reporting heartbeats (`ONLINE`).
3. Click **Run Stable Matrix** on *Checkout & Pricing Data Matrix* → 4 parallel shards execute in Chromium with `[data-testid="live-clock"]` masked (`0.00%` diff despite a ticking clock) and bootstrap `v1` baselines in MinIO S3.
4. Click **Inject Regression Run** → deterministic `variant=regression` shifts the layout, breaks the `SAVE20` discount assertion, and triggers a browser `console.error`.
5. Click any diff shard card to compare with **Split-Slider Curtain** or **Onion Skin**, inspect **Web Vitals** & masked boxes, click **Approve as New Baseline** (creates `v2`), then visit **Baselines & Rollback** to roll back cleanly to `v1` in MinIO S3.

---

## 5-Layer Testing Pyramid & Verified Results

SpecWatch v2.0 ships with a complete 5-layer verification suite covering unit logic, React UI components, real PostgreSQL + NATS + MinIO multi-service integration, real Chromium dynamic masking & flake auto-retry, high-concurrency race stress tests, and full-stack browser E2E journeys:

| Layer | Scope & Stack | Command | Verified Result |
|---|---|---|---|
| **Layer 1: Unit** | Go (`auth`, `matrix`, `junit`, `webhook`) + Worker (`pixelmatch`, dimension padding, `applyMasksToCanvas`) | `make test-go && make test-worker` | **9 Go unit tests + 4 Worker unit tests PASS** (`junit 91.7%`, `matrix 87.3%`, `webhook 84.8%`) |
| **Layer 2: Component** | Next.js 15 Dashboard (Vitest + React Testing Library + happy-dom: `AuthGate`, `VisualDiffViewer`, `SuiteBuilderModal`, `BaselinesView`) | `make test-web` | **4/4 Component Tests PASS** (caught real HTML5 `step="0.1"` constraint validation bug) |
| **Layer 3: Real Multi-Service Integration** | Go Control Plane (`-tags=integration`) vs real Postgres 16 + NATS 2.10 + MinIO S3 + Worker (`chromium.int.test.ts`) vs real Chromium + MinIO | `make test-go-int && make test-worker-int` | **All Multi-Service & Real Chromium Integration Tests PASS** (dynamic clock masked `0.00%`, layout shift `visual_diff`, 500 flake auto-retry `isFlaky=true`) |
| **Layer 4: Concurrency Stress** | 24 parallel shard completions (`FOR UPDATE` rollup) + 10 concurrent baseline approvals on same shard (`pg_advisory_xact_lock`) | Included in `make test-go-int` | **Zero lost updates, exact `24/24` rollup, strictly monotonic `v1..v11` baseline versions** |
| **Layer 5: Real Browser E2E** | Full stack (Postgres + NATS + MinIO + Go Control Plane + Chromium Worker + Next.js 15) driven by real Playwright Chromium | `make test-e2e` | **All 3 E2E Journeys PASS** (Auth/SSE/Fleet/Suite Builder → Stable & Regression Matrix → Onion Skin, Baseline v2 Approval, S3 Rollback, Analytics & JUnit XML) |

---

## API Reference (v2.0)

| Method & Path | Auth / Role | Purpose |
|---|---|---|
| `GET /health` | Public | Diagnostics for PostgreSQL, NATS JetStream, MinIO, and online worker count |
| `GET /demo-target` | Public | Offline deterministic checkout app (`variant`, `plan`, `coupon`, `flakeKey`) |
| `POST /v1/auth/login`, `/register`, `/refresh` | Public | Scrypt + HS256 JWT authentication |
| `GET /v1/auth/me` | Viewer+ | Current authenticated principal |
| `GET /v1/events/stream` | Viewer+ (`?token=`) | Real-time NATS Core SSE event stream |
| `GET /v1/suites`, `POST / PATCH / DELETE /v1/suites/:id` | Viewer / Admin | Manage Data-Driven Playwright suites, masks, retries, cron & webhooks |
| `POST /v1/suites/:id/runs` | Reviewer+ | Expand `dataset × viewports` matrix and publish shards to NATS JetStream |
| `GET /v1/runs`, `GET /v1/runs/:id` | Viewer+ | List runs and inspect sharded `job_executions` + Web Vitals + masks |
| `POST /v1/runs/:id/cancel` | Reviewer+ | Cancel active run and stop queued shards |
| `POST /v1/runs/:id/retry-failed` | Reviewer+ | Spawn targeted rerun for failed / visual-diff shards only |
| `POST /v1/runs/:id/approve-all-diffs` | Reviewer+ | Transactional bulk promotion of all `visual_diff` shards in a run |
| `GET /v1/runs/:id/junit.xml` | Viewer+ | Export CI-compatible JUnit XML test report |
| `POST /v1/jobs/:id/approve-baseline` | Reviewer+ | Atomically promote `actual.png` to canonical S3 baseline + immutable `vN` |
| `GET /v1/suites/:id/baselines` | Viewer+ | List canonical baselines and version history |
| `POST /v1/suites/:id/baselines/:shardKey/rollback` | Reviewer+ | Copy archived `vN.png` back to canonical baseline in MinIO S3 |
| `GET /v1/suites/:id/analytics` | Viewer+ | Pass-rate trend, per-shard flakiness rate, and p95 latency breakdown |
| `GET /v1/workers` | Viewer+ | Live Chromium worker fleet status & heartbeats |
| `POST /v1/suites/:id/webhooks/test`, `GET /v1/webhooks/deliveries` | Admin / Viewer | Send signed test ping and inspect outgoing webhook delivery logs |
| `GET /v1/audit-logs` | Admin+ | Governance audit trail (approvals, rollbacks, suite changes) |
| `POST /v1/webhooks/ci` | HMAC-SHA256 | Trigger matrix runs from GitHub Actions (`X-SpecWatch-Signature-256`) |
| `GET /v1/artifacts/*` | Public/Proxied | Stream baseline, actual, and diff PNGs from MinIO S3 |

---

## Tech Stack

| Component | Stack |
|---|---|
| Control Plane | Go 1.23, `chi/v5`, `pgx/v5`, `nats.go` (JetStream + Core), `minio-go/v7`, `golang.org/x/crypto/scrypt` |
| Browser Workers | Node.js 22, TypeScript, Playwright (Chromium), `pixelmatch`, `pngjs`, AWS SDK S3 |
| Frontend Dashboard | Next.js 15 (App Router), React 19, Tailwind CSS v4, Lucide Icons, Vitest + React Testing Library |
| Infrastructure & CI | PostgreSQL 16, NATS 2.10, MinIO S3, Docker Compose, GitHub Actions (5-Layer CI Pipeline) |
