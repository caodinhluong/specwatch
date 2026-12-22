# SpecWatch

**Distributed Data-Driven Playwright & Visual Regression Runner — Go Control Plane + NATS JetStream + MinIO S3 + Next.js Split-Slider Diff Viewer.**

SpecWatch expands declarative E2E test specifications across **data matrices × multi-viewport grids** into parallel sharded browser jobs on NATS JetStream, executes them in isolated headless Chromium contexts, computes pixel-level visual diffs with `pixelmatch`, stores baseline/actual/diff PNGs in MinIO S3, and surfaces an interactive Split-Slider Visual Inspector with 1-click baseline promotion.

---

## Key Engineering Highlights

- **Go 1.23 Control Plane & Matrix Expander:** Computes the Cartesian product of `dataset rows × viewports`, deterministically interpolates `{{var}}` templates with strict missing-variable checks, and rolls up parent run status atomically under PostgreSQL `SELECT ... FOR UPDATE` row locks so parallel finishing shards never race.
- **NATS JetStream Sharded Work Queue:** Uses a `WorkQueuePolicy` stream (`SPECWATCH_JOBS`) with durable pull consumer `specwatch-playwright-workers` (`AckExplicit`, `MaxDeliver: 3`, `AckWait: 90s`). Horizontally scale browser execution with `docker compose up --scale worker=3`.
- **Dimension-Safe Visual Diff Engine (`pixelmatch` + `pngjs`):** Normalizes baseline and actual screenshots onto a unified `(maxW × maxH)` RGBA canvas before diffing so responsive height/layout shifts never crash the diff engine and overflow deltas highlight cleanly in rose-500.
- **MinIO S3 Artifacts & 1-Click Baseline Promotion:** Bootstraps canonical baselines automatically on the first run (`baselines/{suiteId}/{shardKey}.png`), stores per-run captures/diffs in MinIO, proxies them cleanly via `GET /v1/artifacts/*`, and promotes approved diffs via S3 server-side copy + transactional status recalculation.
- **Interactive Next.js 15 Diff Inspector:** Switch seamlessly between **Draggable Split-Slider Curtain**, **Side-by-Side (Baseline / Actual / Diff)**, and **Diff Heatmap**, alongside step-by-step Playwright assertion timings and captured browser `console.error` / HTTP `>= 400` network errors.
- **Zero-Flake Offline Demo Target (`/demo-target`):** The Go Control Plane serves a built-in deterministic checkout app (`variant=stable` vs `variant=regression`) so reviewers can click **Run Stable Matrix** and **Inject Regression Run** to watch real Chromium pixel diffs and assertion failures completely offline.
- **HMAC-SHA256 CI Webhooks:** Trigger matrix runs from GitHub Actions via `POST /v1/webhooks/ci` verified with constant-time `X-SpecWatch-Signature-256`.

---

## Architecture

```mermaid
flowchart LR
    UI["Next.js 15 Dashboard<br/>(Split-Slider Visual Inspector)"] -->|"REST API"| CP["Go 1.23 Control Plane<br/>(chi + pgx + Matrix Expander)"]
    CI["GitHub Actions CI"] -->|"HMAC-SHA256 POST /v1/webhooks/ci"| CP
    CP -->|"Runs, Shards, Baselines"| PG[("PostgreSQL 16")]
    CP -->|"Publish N×M shards"| NATS[("NATS JetStream<br/>SPECWATCH_JOBS")]
    NATS -->|"Durable Pull Consumer<br/>(AckExplicit)"| W1["Playwright Worker 1<br/>(Chromium + pixelmatch)"]
    NATS -->|"Horizontal Scale"| W2["Playwright Worker N"]
    W1 -->|"Upload actual/diff PNGs<br/>Download baseline PNG"| S3[("MinIO S3<br/>specwatch-artifacts")]
    W1 -->|"POST /v1/internal/jobs/:id/complete<br/>(FOR UPDATE Rollup)"| CP
    UI -->|"GET /v1/artifacts/*"| CP
    CP --> S3
```

Engineering trade-offs & ADRs are documented in [docs/architecture.md](docs/architecture.md).

---

## Quickstart (1 Command)

```bash
cp .env.example .env
docker compose up --build --scale worker=2
```

- **Dashboard & Visual Diff Inspector:** http://localhost:3000
- **Go Control Plane API & Health:** http://localhost:8080/health
- **Built-in Demo Target App:** http://localhost:8080/demo-target?variant=stable&plan=pro&coupon=SAVE20
- **MinIO Console:** http://localhost:9001 (`specwatch` / `specwatch_secret`)
- **NATS JetStream Monitor:** http://localhost:8222

### Try the Visual Regression Flow in 20 Seconds
1. Open http://localhost:3000 — two demo suites are pre-seeded automatically.
2. Click **Run Stable Matrix** on *Checkout & Pricing Data Matrix* → 4 parallel Playwright shards (`2 rows × 2 viewports`) execute in Chromium and bootstrap S3 baselines (`4/4 Passed`).
3. Click **Inject Regression Run** → the deterministic target switches to `variant=regression`, injecting a layout shift, a wrong coupon calculation, and a `console.error`.
4. Click any failed/diff shard card to inspect the **Split-Slider Curtain**, **Diff Heatmap**, failed `assertText` step, and captured console error — or click **Approve as New Baseline** to promote the new screenshot.

---

## Testing & Verification

```bash
# 1. Go Control Plane unit tests (matrix expander, template interpolation, HMAC verification)
make test-go

# 2. Playwright Worker unit tests (pixelmatch identical, shifted block, mismatched-dimension padding)
cd apps/worker && npm install && npm test

# 3. Next.js 15 Dashboard typecheck & production build
cd apps/web && npm install && npm run typecheck && npm run build
```

---

## API Reference

| Method & Path | Purpose |
|---|---|
| `GET /health` | Readiness diagnostics (PostgreSQL, NATS JetStream stream/consumers, MinIO bucket) |
| `GET /demo-target` | Deterministic checkout web app (`variant=stable\|regression`, `plan`, `coupon`) |
| `GET / POST /v1/suites` | List or create declarative Data-Driven Playwright suites |
| `POST /v1/suites/:id/runs` | Expand `dataset × viewports` matrix and publish shards to NATS JetStream |
| `GET /v1/runs` & `GET /v1/runs/:id` | Poll run rollup summary & inspect all sharded `job_executions` |
| `POST /v1/jobs/:id/approve-baseline` | Copy `actual.png` to canonical S3 baseline & recompute run status atomically |
| `POST /v1/webhooks/ci` | HMAC-SHA256 verified CI trigger for GitHub Actions |
| `GET /v1/artifacts/*` | Stream baseline, actual, and diff PNG artifacts from MinIO S3 |

---

## Tech Stack

| Component | Stack |
|---|---|
| Control Plane | Go 1.23, `chi/v5`, `pgx/v5`, `nats.go` JetStream, `minio-go/v7` |
| Browser Workers | Node.js 22, TypeScript, Playwright (Chromium), `pixelmatch`, `pngjs`, AWS SDK S3 |
| Frontend Dashboard | Next.js 15 (App Router), React 19, Tailwind CSS v4, Lucide Icons |
| Infrastructure | PostgreSQL 16, NATS JetStream 2.10, MinIO S3, Docker Compose, GitHub Actions |
