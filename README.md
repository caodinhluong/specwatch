# SpecWatch v2.1

**Distributed Data-Driven Playwright & Visual Regression Runner — Go 1.23 Control Plane + NATS JetStream/Core SSE + MinIO S3 Versioned Baselines + Real Chromium Workers + Next.js 15 Console.**

SpecWatch expands declarative E2E test specifications across **data matrices × multi-viewport grids** into parallel sharded browser jobs on NATS JetStream, executes them in isolated headless Chromium contexts with **dynamic CSS region masking**, **automatic flake-detection retries**, and **navigation-timing telemetry**, computes dimension-safe pixel diffs via `pixelmatch`, archives immutable baseline versions in MinIO S3 with **1-click rollback**, streams live execution updates over **NATS Core SSE**, exports **CI-standard JUnit XML**, and dispatches **HMAC-SHA256 signed Slack/Discord/Generic webhooks**.

![A run with two failed shards and two visual diffs](docs/images/run-matrix.png)

---

## Key Engineering Highlights

- **Go 1.23 Control Plane, Matrix Expander & 15-Action DSL:** Computes the Cartesian product of `dataset rows × viewports`, validates 15 Playwright actions (`goto`, `fill`, `click`, `selectOption`, `hover`, `press`, `waitForSelector`, `waitForTimeout`, `assertVisible`, `assertText`, `assertUrl`, `assertAttribute`, `assertCount`, `injectCss`, `screenshot`), interpolates `{{var}}` templates strictly, and rolls up parent run status atomically under PostgreSQL `SELECT ... FOR UPDATE` row locks.
- **4-Tier RBAC, Revocable Sessions & Worker Guard:** `scrypt` password hashing, 15-minute access tokens and rotating refresh tokens backed by a session row, so signing out, changing a role or disabling an account applies to the next request; a refresh token that is used again after its rotation ends the session. Roles are `viewer < reviewer < admin < owner`; owners invite users with one-time links. Sign-in attempts are rate limited per address and per account, and `X-Worker-Token` protection on internal worker callbacks. No secret has a built-in default: the control plane and the workers refuse to start without `JWT_SECRET` (≥ 32 chars), `WORKER_TOKEN`, `WEBHOOK_HMAC_SECRET` and the MinIO credentials. Self-registration is off unless `ALLOW_SIGNUP=true` and only ever creates viewers. A session token is never accepted in a URL.
- **Dynamic Region Masking (`maskSelectors`) & Dimension-Safe Pixel Diffing:** Resolves CSS mask selectors in real Chromium, lets Playwright paint them out of the capture itself (`mask`, animations disabled, caret hidden) and paints the same boxes, in page coordinates, onto the baseline canvas after `(maxW × maxH)` normalization so moving clocks/timestamps/ads yield **`0.00%` false positives** while real unmasked regressions are flagged cleanly. A shard is a visual diff as soon as one limit is exceeded: the percentage (`diffThresholdPct`), the absolute number of changed pixels (`maxDiffPixels`, 5 for a new suite, 0 = off), or a page whose size changed. The reason is shown on the shard, in the inspector and in JUnit. The comparison fails closed: a baseline that is missing or unreadable fails the job, and a storage outage is retried rather than reported as a pass.
- **Immutable Baselines & 1-Click Rollback:** Baseline images are stored under their SHA-256 (`baselines/{suiteId}/{sha256}.png`) and never overwritten; `baseline_versions` is the history and `visual_baselines` only points at the version in force. Rolling back moves the pointer, so image and version number cannot disagree, and an old run always shows the baseline it was really compared with. An approval is refused with `409` if the baseline has changed since the diff was made.
- **Review Workflow:** Reviewers approve a visual diff or reject it with a reason. Every decision is kept in `job_reviews`; runs show `unreviewed` / `rejected` / `approved`, and JUnit tells an unreviewed change from a rejected one.
- **CI Gate:** A per-suite machine token (only its hash is stored, revocable) starts a run, waits for it with long polling and downloads the JUnit report. The dashboard generates a GitHub Actions job that fails until every shard has passed.
- **Auto-Retry Flake Detection & Analytics:** Shards configured with `maxRetries` automatically retry transient failures in fresh browser contexts, tag recovered shards as **`isFlaky = true` (`attemptCount > 1`)**, and aggregate per-shard flake rate, pass-rate trend, and **p95 execution duration** (`PERCENTILE_CONT(0.95)`).
- **Hybrid NATS JetStream + Real-Time NATS Core SSE:** Uses JetStream `WorkQueuePolicy` (`SPECWATCH_JOBS`, `AckExplicit`, `AckWait: 60s`, `MaxDeliver: 5`, `MaxAckPending: 256`, `Duplicates: 2m`) for horizontal shard dispatch — workers pull one message per free slot, extend the ack deadline while a job runs, and a control-plane reaper republishes or fails jobs that were lost, orphaned or overdue so a run always terminates — and NATS Core pub/sub (`specwatch.events`) to push live `run.created`, `job.started`, `job.completed`, `job.reviewed`, and `baseline.updated` events to the Next.js 15 dashboard via `GET /v1/events/stream`.
- **4-Mode Visual Diff Inspector & Run Operations:** Interactive **Split-Slider Curtain**, **Onion Skin Opacity Blend**, **Side-by-Side (3-up)**, and **Diff Heatmap** inspector with navigation-timing metrics (`TTFB`, `DCL`, `Load`, slow requests; not LCP/CLS/INP), **Bulk Approve All Diffs**, **Retry Failed Shards**, **Run Cancellation**, **Interval Scheduler** (fixed period in minutes), **JUnit XML Export**, and **Worker Fleet Heartbeat Monitor**.
- **Outgoing Signed Webhooks & CI Triggers:** Inbound GitHub Actions trigger (`POST /v1/webhooks/ci`) verified with constant-time `X-SpecWatch-Signature-256` over a timestamp and the body (requests older than 5 minutes are refused), plus outbound Slack Block Kit, Discord Embed, and Generic JSON alerts with persistent delivery audit logs (`webhook_deliveries`).
- **Destination Guard (anti-SSRF):** Suite targets, `goto` steps, run overrides and webhook URLs must be `http(s)` and resolve only to public addresses unless the host is on the operator's `ALLOWED_TARGET_HOSTS` list. The control plane validates when a suite is saved and again when a run is triggered; each worker additionally routes all Chromium traffic through a local egress proxy that re-checks every request, redirect and subresource against the same list. Screenshots are served only through short-lived HMAC-signed URLs handed out by authenticated API responses.

---

## Architecture

```mermaid
flowchart LR
    UI["Next.js 15 Dashboard<br/>(RBAC · 4-Mode Diff · Fleet · Analytics)"] -->|"JWT REST API"| CP["Go 1.23 Control Plane<br/>(chi + pgx + Matrix + RBAC + Scheduler + Reaper)"]
    CP -.->|"GET /v1/events/stream<br/>(NATS Core SSE)"| UI
    CI["GitHub Actions CI"] -->|"CI token: POST /v1/ci/runs<br/>GET /v1/ci/runs/:id?wait="| CP
    CP -->|"Runs, Shards, Versions,<br/>Heartbeats, Audit Logs"| PG[("PostgreSQL 16<br/>(FOR UPDATE + Advisory Locks)")]
    CP -->|"JetStream SPECWATCH_JOBS<br/>+ Core specwatch.events"| NATS[("NATS 2.10<br/>JetStream + Core")]
    NATS -->|"Durable Pull Consumer<br/>(AckExplicit)"| W1["Playwright Worker 1<br/>(Chromium behind egress proxy<br/>+ Masking + Flake Retry)"]
    NATS -->|"Horizontal Scale"| W2["Playwright Worker N"]
    W1 -->|"Upload actual/diff PNGs (runs/...)<br/>Download baseline PNG"| S3[("MinIO S3<br/>baselines/.../sha256.png")]
    W1 -->|"X-Worker-Token: start / heartbeat /<br/>release / complete + fleet heartbeats"| CP
    CP -->|"Signed Slack / Discord / Generic<br/>Webhooks"| WH["Alert Receivers"]
    CP --> S3
```

Full architectural decision records (ADR-01 through ADR-15) are documented in [docs/architecture.md](docs/architecture.md).

---

## Quickstart

```bash
make env   # creates .env from .env.example with freshly generated secrets
make up    # docker compose up --build --scale worker=2
```

`.env.example` enables **demo mode** (`AUTO_SEED=true`) and binds every published port to `127.0.0.1`.

- **Dashboard & Visual Diff Inspector:** http://localhost:3000
- **Go Control Plane API:** http://localhost:8080/readyz answers `ready` once it is up
- **Built-in Demo Target App (Live Clock + Flake Simulator, demo mode only):** http://localhost:8080/demo-target?variant=stable&plan=pro&coupon=SAVE20
- **MinIO Console:** http://localhost:9001 (credentials: `MINIO_ACCESS_KEY` / `MINIO_SECRET_KEY` from `.env`)
- **NATS JetStream Monitor:** http://localhost:8222

### Demo mode (`AUTO_SEED=true`)

Demo mode seeds two suites and three accounts and shows **1-click sign-in buttons** on the login screen. The buttons call `POST /v1/auth/demo-login`, which exists only in demo mode; the seeded accounts get a random password at every start, so there is no shared demo password. **Anyone who can reach the API can sign in as owner while demo mode is on — keep it on loopback.**

| Role | Demo account | Permissions |
|---|---|---|
| **Owner** | `owner@specwatch.dev` | Full access: Suites CRUD, Webhooks, CI Tokens, Audit Trail, Approvals, Rollbacks, delete suites |
| **Reviewer** | `reviewer@specwatch.dev` | Trigger runs, cancel/retry shards, approve & reject diffs, rollback baselines |
| **Viewer** | `viewer@specwatch.dev` | Read-only runs, visual diffs, baselines, analytics, and JUnit XML |

### Running it for real

Set `AUTO_SEED=false`, create the first owner with `BOOTSTRAP_OWNER_EMAIL` / `BOOTSTRAP_OWNER_PASSWORD` (≥ 12 characters), and list the internal hosts your suites are allowed to open in `ALLOWED_TARGET_HOSTS` (same value for the control plane and the workers). With `AUTO_SEED=false` the demo accounts of an earlier trial are disabled and signed out at start-up. Sign in as your owner and add everybody else under **Team**: an invitation is a one-time link with which the user chooses a password. If the only owner loses access, start the control plane once with a different `BOOTSTRAP_OWNER_EMAIL`.

Serve the dashboard and the API over HTTPS through your own reverse proxy, set `ALLOWED_ORIGINS` to the dashboard's origin, and set `TRUSTED_PROXY_HOPS` to the number of proxies that append to `X-Forwarded-For`; otherwise all users share one sign-in limit. The proxy must not buffer `GET /v1/events/stream`.

### Monitoring

The control plane and the workers write **one JSON object per line** to stdout. Every API request has one log line and an id that is also returned as `X-Request-Id`; error answers name it, so a user's report leads to the cause. Workers log `jobId` and `runId` with everything they say about a job. Query strings, tokens and webhook URLs are not logged.

| Probe | Answers 200 when | Use it for |
|---|---|---|
| `GET /healthz` | the process serves requests | restarting the container |
| `GET /readyz` | Postgres, the NATS consumer and the storage bucket answer | sending traffic, start-up order |

Set `METRICS_ADDR` (for example `:9100`) to serve `/metrics` for Prometheus. It has its own port because it has no login: keep that port private. Docker Compose serves it on `control-plane:9100` inside the Compose network only. Every replica reports the shared state of jobs, queue and workers, so aggregate those gauges with `max`, not `sum`.

| Worth an alert | Expression |
|---|---|
| A dependency is down | `min by (dependency) (specwatch_dependency_up) == 0` |
| Nobody works on the queue | `max(specwatch_jobs{status="queued"}) > 0 and max(specwatch_workers_online) == 0` |
| Jobs wait too long, add workers | `max(specwatch_jobs_oldest_queued_seconds) > 300` |
| Workers lose jobs | `sum(increase(specwatch_jobs_reaped_total{action!="published"}[15m])) > 0` |
| The API fails | `sum(rate(specwatch_http_requests_total{status=~"5.."}[5m])) > 0` |
| Notifications do not arrive | `sum(increase(specwatch_webhook_deliveries_total{status="failed"}[15m])) > 0` |

### Block pull requests on visual changes

Click **CI** on a suite, create a token, store it as the repository secret `SPECWATCH_TOKEN` and copy the generated workflow. The job starts a run, waits for the result, uploads the JUnit report and fails if any shard did not pass. When the change is intended, approve it in the dashboard and re-run the job. The SpecWatch URL has to be reachable from the CI runner.

### Upgrading

The control plane migrates the database when it starts (`apps/control-plane/internal/db/migrations`, recorded in `schema_migrations`). Take a database backup first: the previous release cannot run on a migrated schema. Everybody has to sign in again after the upgrade that introduces sessions; behind a reverse proxy set `TRUSTED_PROXY_HOPS` first, or all of them share one sign-in limit. Callers of `POST /v1/webhooks/ci` must now send `X-SpecWatch-Timestamp` and sign `<timestamp>.<body>`.

The release that adds `maxDiffPixels` compares more strictly, so the first runs after it can report differences that were there before and went unnoticed; review and approve them once. For every suite, a changed page size is now a visual diff and the colour tolerance is much smaller; the absolute pixel limit stays off for suites that already exist. A `goto` that receives a status from 400 up fails: put the status into the step's *HTTP status* field if an error page is what you test. Upgrade the workers together with the control plane, because an older worker ignores the new step options.

### Try the Full Workflow in 30 Seconds
1. Open http://localhost:3000 and click **Owner Demo** to authenticate — the **`LIVE SSE`** badge illuminates immediately.
2. Open **Worker Fleet & Webhooks** to confirm your live Playwright Chromium workers are reporting heartbeats (`ONLINE`).
3. Click **Run Stable Matrix** on *Checkout & Pricing Data Matrix* → 4 parallel shards execute in Chromium with `[data-testid="live-clock"]` masked (`0.00%` diff despite a ticking clock). Because all four pass, the control plane promotes their screenshots to `v1` baselines in MinIO S3.
4. Click **Inject Regression Run** → deterministic `variant=regression` shifts the layout, breaks the `SAVE20` discount assertion, and triggers a browser `console.error`. The two `pro-save20` shards end as `failed` (assertion), the two `starter-standard` shards as `visual_diff`.
5. Click a `visual_diff` shard card to compare with **Split-Slider Curtain** or **Onion Skin**, inspect timing metrics & masked boxes, either **Reject** it with a note or click **Approve as New Baseline** (creates `v2`), then visit **Baselines & Rollback**, pick `v1` to see its picture, and roll back to it. A shard whose steps failed cannot be approved.

---

![Inspector: baseline on the left, new capture on the right, and the reason above](docs/images/diff-inspector.png)

![Suite builder: every action shows the inputs it has](docs/images/suite-builder.png)

## 5-Layer Testing Pyramid & Verified Results

SpecWatch ships with five test layers. Results below were measured on 2026-12-27 against Postgres 16, NATS 2.10 and MinIO from `docker-compose.yml`:

| Layer | Scope & Stack | Command | Verified Result |
|---|---|---|---|
| **Layer 1: Unit** | Go (`api` rate limits & request log, `auth`, `config`, `matrix`, `junit`, `netguard`, `telemetry`, `webhook`) + Worker (`pixelmatch` diff & masking, egress policy & proxy, job lifecycle, config) | `make test-go && make test-worker` | **27 Go unit tests + 75 worker unit tests pass** (coverage: `config 92.3%`, `junit 93.3%`, `netguard 91.1%`, `matrix 90.5%`, `webhook 84.8%`, `auth 69.2%`) |
| **Layer 2: Component** | Next.js 15 Dashboard (Vitest + React Testing Library + happy-dom: `AuthGate`, `VisualDiffViewer`, `SuiteBuilderModal`, `BaselinesView`, `AnalyticsView`, `CiSnippetModal`, `TeamView`, token renewal, live stream) | `make test-web` | **22/22 tests pass** (2026-12-31) |
| **Layer 3: Real Multi-Service Integration** | Go Control Plane (`-tags=integration`) vs real Postgres + NATS + MinIO; Worker vs real Chromium + MinIO (`chromium.int.test.ts`) and vs real NATS JetStream (`consumer.int.test.ts`) | `make test-go-int && make test-worker-int` | **35 Go integration tests + 9 worker integration tests pass**: one changed character of 12px text, resized masks, error pages, late content, probes and metrics against real dependencies, prompt shutdown, refresh rotation and reuse, immediate sign-out, one-time links, last-owner protection, sign-in limits, migration of an empty and of an earlier-release database, stale approvals, rejections, CI tokens and waiting, webhook replays, SSRF rejections, signed artifact URLs, job state machine & idempotent callbacks, baseline bootstrap rules, reaper sweeps, masking below the fold, fail-closed compare, egress proxy incl. redirects, exactly-once execution when jobs outlast the ack deadline |
| **Layer 4: Concurrency Stress** | 24 parallel shard completions (`FOR UPDATE` rollup, 20 concurrent first-baseline bootstraps) + 10 concurrent approvals of the same diff + bulk approvals, single approvals and rollbacks racing on 6 shards; whole Go suite also run with `-race` | Included in `make test-go-int` | **Exact `24/24` rollup, 20 baselines bootstrapped, 1 of 10 approvals wins, no deadlock, every version holds its own image, no data race reported** |
| **Layer 5: Real Browser E2E** | Full stack (Postgres + NATS + MinIO + Go Control Plane + Chromium Worker + Next.js 15) driven by real Playwright Chromium | `make test-e2e` | **One sequential scenario with 3 stages passes** (Auth/SSE/Fleet/Suite Builder → Stable & Regression Matrix → signed images, approve refused for a failed shard, reject, approve `v2`, the generated CI step exits 1 on an unreviewed change and 0 after the rollback, an invited user sets a password and is signed out live when disabled, Analytics & JUnit XML) |

---

## API Reference (v2.1)

| Method & Path | Auth / Role | Purpose |
|---|---|---|
| `GET /healthz`, `/readyz` | Public | Liveness and readiness probes, see [Monitoring](#monitoring) |
| `GET /health` | Public | State plus `demoMode` / `signupEnabled` flags for the login screen; no infrastructure details |
| `GET /v1/system/status` | Viewer+ | Diagnostics for PostgreSQL, NATS JetStream, MinIO, and online worker count |
| `GET /demo-target` | Public, demo mode only | Offline deterministic checkout app (`variant`, `plan`, `coupon`, `flakeKey`) |
| `POST /v1/auth/login` | Public | Sign in; returns an access and a refresh token. Sign-in endpoints answer `429` after 10 attempts a minute from one address, or 30 on one account |
| `POST /v1/auth/refresh` | Refresh token | Exchange a refresh token for a new pair; each one works once (30 s grace for parallel tabs) |
| `POST /v1/auth/set-password` | One-time link | Choose a password after an invitation or a reset; ends all sessions of the account and signs in |
| `POST /v1/auth/logout`, `/password` | Viewer+ | End this session; change the own password, which signs out all other browsers |
| `GET /v1/users`, `POST /v1/users`, `PATCH /v1/users/:id` | Owner | List accounts, invite a user, change `role` or `disabled`. The last active owner cannot be demoted or disabled (`409`) |
| `POST /v1/users/:id/password-link` | Owner | New one-time password link (72 h); replaces an earlier one |
| `POST /v1/auth/register` | Public, only if `ALLOW_SIGNUP=true` | Self-registration; the new account is always a viewer |
| `POST /v1/auth/demo-login` | Public, demo mode only | Passwordless sign-in as a seeded demo account (`{"role": "owner" \| "reviewer" \| "viewer"}`) |
| `GET /v1/auth/me` | Viewer+ | Current authenticated principal |
| `GET /v1/events/stream` | Viewer+ | Real-time SSE event stream; closed within seconds when the session ends |
| `GET /v1/suites`, `POST /v1/suites`, `PATCH /v1/suites/:id`, `DELETE /v1/suites/:id` | Viewer / Admin / Admin / Owner | Manage Data-Driven Playwright suites, masks, retries, schedule & webhooks. Target and webhook URLs pass the destination guard |
| `POST /v1/suites/:id/runs` | Reviewer+ (`targetOverrideUrl`: Admin+) | Expand `dataset × viewports` matrix and publish shards to NATS JetStream; `varOverrides` may not set `baseUrl` |
| `GET /v1/runs`, `GET /v1/runs/:id` | Viewer+ | List runs and inspect sharded `job_executions` + Web Vitals + masks |
| `POST /v1/runs/:id/cancel` | Reviewer+ | Cancel an active run: queued shards are skipped when delivered, running shards are stopped at their next heartbeat |
| `POST /v1/runs/:id/retry-failed` | Reviewer+ | Spawn a targeted rerun for failed / visual-diff shards only, with the original run's `varOverrides` |
| `POST /v1/runs/:id/approve-all-diffs` | Reviewer+ | Approve every diff of a run nobody has decided on, in one transaction. Rejected diffs are left alone; diffs whose baseline has changed are returned in `skipped` |
| `GET /v1/runs/:id/junit.xml` | Viewer+ | Export CI-compatible JUnit XML test report |
| `POST /v1/jobs/:id/approve-baseline` | Reviewer+ | Make the screenshot of a `visual_diff` job the next baseline version (optional `note`); `409` for any other status or if the baseline has changed since |
| `POST /v1/jobs/:id/reject` | Reviewer+ | Record a visual diff as a regression; `note` is required. The run stays `failed` |
| `GET /v1/suites/:id/baselines` | Viewer+ | List the baselines in force and their version history |
| `POST /v1/suites/:id/baselines/:shardKey/rollback` | Reviewer+ | Point the shard at an earlier version |
| `GET /v1/suites/:id/analytics` | Viewer+ | Pass-rate trend, per-shard flakiness rate, and p95 latency breakdown |
| `GET /v1/workers` | Viewer+ | Live Chromium worker fleet status & heartbeats |
| `POST /v1/suites/:id/webhooks/test`, `GET /v1/suites/:id/webhooks/deliveries` | Admin / Viewer | Send signed test ping and inspect outgoing webhook delivery logs |
| `GET /v1/audit-logs` | Admin+ | Governance audit trail (approvals, rollbacks, suite changes) |
| `GET`, `POST /v1/suites/:id/ci-tokens`, `DELETE /v1/suites/:id/ci-tokens/:tokenId` | Admin+ | List, create (the token is returned once) and revoke CI tokens |
| `POST /v1/ci/runs` | CI token | Start a run of the token's suite (`gitSha`, `gitBranch`, `targetOverrideUrl`, `varOverrides`) |
| `GET /v1/ci/runs/:id?wait=<seconds>` | CI token | Run status; with `wait` (up to 55) it answers as soon as the run has finished |
| `GET /v1/ci/runs/:id/junit.xml` | CI token | JUnit XML report; shards that never finished are `<skipped>` |
| `POST /v1/webhooks/ci` | HMAC-SHA256 | Trigger a run of any suite with the deployment-wide secret: `X-SpecWatch-Timestamp` (Unix seconds) and `X-SpecWatch-Signature-256` over `<timestamp>.<body>` |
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
