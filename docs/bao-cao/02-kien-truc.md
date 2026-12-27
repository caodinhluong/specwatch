# SpecWatch — Báo cáo kiến trúc

> **Cập nhật 2026-12-26 — đã thực hiện Đợt 1 và một phần Đợt 2.** Nội dung dưới đây mô tả mã tại commit `c967799`. Những phần đã thay đổi sau đó (chặn SSRF, secret bắt buộc, URL ảnh có chữ ký, máy trạng thái job có lease, reaper, proxy egress ở worker, so ảnh đóng khi lỗi, bootstrap baseline ở control plane, Docker/CI) được ghi trong [05-ket-qua-nang-cap-dot-1.md](05-ket-qua-nang-cap-dot-1.md). Đợt 1 đã gộp vào `main` (pull request số 1). Baseline bất biến, migration có phiên bản, vòng duyệt và cổng CI được ghi trong [06-ket-qua-nang-cap-dot-2.md](06-ket-qua-nang-cap-dot-2.md).

Phân tích tại commit `c967799`, ngày 2026-12-26. Tiền tố viết tắt: `cp/` = `apps/control-plane/internal/`, `wk/` = `apps/worker/src/`, `web/` = `apps/web/src/`.

## 1. Ngữ cảnh và thành phần

### 1.1 Sơ đồ ngữ cảnh

```mermaid
flowchart LR
    QA["Kỹ sư QA / người duyệt"] -->|"Trình duyệt"| SW["SpecWatch"]
    CI["Pipeline CI"] -->|"POST /v1/webhooks/ci có chữ ký HMAC"| SW
    SW -->|"Chromium mở URL do người dùng khai"| TGT["Ứng dụng web cần kiểm thử"]
    SW -->|"Webhook run_failed"| CHAT["Slack / Discord / endpoint JSON"]
```

### 1.2 Sơ đồ container

```mermaid
flowchart TB
    subgraph Client["Trình duyệt người dùng"]
        WEB["Next.js 15 SPA<br/>apps/web"]
    end
    subgraph Backend["Mạng nội bộ docker-compose"]
        CP["Control plane Go<br/>chi + pgx<br/>cổng 8080"]
        PG[("PostgreSQL 16")]
        NATS[("NATS 2.10<br/>JetStream + Core")]
        S3[("MinIO<br/>bucket specwatch-artifacts")]
        W1["Worker 1<br/>Node + Playwright Chromium"]
        W2["Worker N"]
    end
    WEB -->|"REST + JWT Bearer"| CP
    CP -.->|"SSE /v1/events/stream?token="| WEB
    WEB -->|"img src /v1/artifacts/* (không xác thực)"| CP
    CP -->|"SQL"| PG
    CP -->|"Publish job (JetStream)<br/>Publish sự kiện (Core)"| NATS
    CP -->|"CopyObject, GetObject"| S3
    NATS -->|"Pull consumer bền, AckExplicit"| W1
    NATS --> W2
    W1 -->|"POST /v1/internal/* kèm X-Worker-Token"| CP
    W1 -->|"PutObject, GetObject"| S3
    W2 --> CP
    W2 --> S3
```

Đặc điểm tô-pô đáng chú ý:

- Worker **ghi trực tiếp** vào S3 (kể cả khoá `baselines/...`) bằng thông tin xác thực toàn bucket, song song với control plane. Không có một chủ sở hữu duy nhất cho dữ liệu baseline.
- Worker không chạm vào PostgreSQL; mọi thay đổi trạng thái đi qua ba endpoint nội bộ của control plane.
- Sự kiện thời gian thực đi qua NATS Core (không bền), tách khỏi hàng đợi job (JetStream, bền).
- Trang demo `/demo-target` nằm ngay trong control plane, nên trong demo worker mở URL của chính control plane.

### 1.3 Cấu trúc thư mục

```
specwatch/
├── apps/
│   ├── control-plane/                 Go 1.23, một binary
│   │   ├── cmd/server/main.go         79 dòng — nối cấu hình, DB, MinIO, NATS, seed, scheduler, HTTP
│   │   ├── internal/
│   │   │   ├── api/
│   │   │   │   ├── handlers.go        434 — router, CORS, health, auth, SSE, scheduler
│   │   │   │   ├── suites_runs.go     986 — CRUD suite, kích hoạt run, huỷ, chạy lại, JUnit, analytics
│   │   │   │   ├── jobs_baselines.go  631 — start/complete job, tổng hợp run, duyệt, hoàn tác, gửi webhook
│   │   │   │   ├── ops_webhooks.go    289 — heartbeat, worker, webhook thử, audit, webhook CI, phục vụ ảnh
│   │   │   │   └── integration_test.go 640 — build tag integration
│   │   │   ├── auth/auth.go           220 — scrypt, JWT HS256, 3 middleware
│   │   │   ├── config/config.go       62 — đọc biến môi trường, có giá trị mặc định
│   │   │   ├── db/db.go               206 — kết nối và DDL nội tuyến
│   │   │   ├── demo/target.go         333 — trang demo, seed người dùng và suite
│   │   │   ├── junit/junit.go         125 — sinh JUnit XML
│   │   │   ├── matrix/expander.go     210 — mở rộng ma trận, nội suy, slug, HMAC
│   │   │   ├── queue/nats.go          148 — stream, consumer, publish job và sự kiện
│   │   │   ├── storage/minio.go       79 — Put, Get, Copy
│   │   │   └── webhook/webhook.go     154 — định dạng và gửi webhook
│   │   ├── Dockerfile, go.mod, go.sum
│   ├── worker/                        Node 22, TypeScript, ESM
│   │   ├── src/index.ts               156 — vòng lặp tiêu thụ JetStream, heartbeat, gọi lại control plane
│   │   ├── src/executor.ts            515 — chạy bước Playwright, thử lại, tải ảnh, so ảnh
│   │   ├── src/visual.ts              115 — căn khung, che vùng, pixelmatch
│   │   ├── src/s3.ts                  53 — bọc AWS SDK S3
│   │   ├── src/pixelmatch.d.ts        20 — khai báo kiểu tự viết
│   │   └── tests/                     visual.test.ts, chromium.int.test.ts, specwatch.e2e.ts
│   └── web/                           Next.js 15 App Router, React 19
│       ├── src/app/page.tsx           715 — toàn bộ dashboard, một client component
│       ├── src/app/layout.tsx, globals.css
│       ├── src/lib/api.ts             480 — kiểu dữ liệu, lưu token, lớp gọi API
│       ├── src/components/            7 file: AuthGate, SuiteBuilderModal, VisualDiffViewer,
│       │                              BaselinesView, AnalyticsView, FleetWebhooksView, CiSnippetModal
│       └── tests/components.test.tsx  197
├── docs/architecture.md               8 ADR
├── docker-compose.yml                 6 dịch vụ
├── Makefile, .env.example, .github/workflows/ci.yml
```

Số dòng theo nhóm (không tính lock file): Go không phải test 3.956; test Go 929; `worker/src` 859; test worker 408; `web/src` 2.845; test web 197.

Phân tầng trong control plane: gói `api` vừa là tầng HTTP, vừa chứa nghiệp vụ, vừa viết SQL trực tiếp; không có tầng service hay repository. Các gói `matrix`, `junit`, `webhook`, `auth` là thư viện thuần, không phụ thuộc DB. Hai hàm HMAC `ComputeHMACSignature`/`VerifyHMACSignature` nằm trong gói `matrix` (`cp/matrix/expander.go:197-210`) dù không liên quan tới ma trận.

## 2. Mô hình dữ liệu vật lý

Toàn bộ schema nằm trong một chuỗi DDL chạy lúc khởi động (`cp/db/db.go:27-200`), theo kiểu `CREATE TABLE IF NOT EXISTS` kèm `ALTER TABLE ... ADD COLUMN IF NOT EXISTS`. Không có công cụ migration, không có bảng theo dõi phiên bản schema.

- **Extension:** `pgcrypto` (`db.go:28`) — chỉ để dùng `gen_random_uuid()`, vốn đã có sẵn trong lõi PostgreSQL từ bản 13.
- **RLS / policy:** không có.
- **Trigger, sequence, view, hàm:** không có.
- **Kiểu enum / CHECK:** không có; mọi trạng thái và vai trò là `TEXT` tự do.
- **Mức cô lập:** mặc định READ COMMITTED; mã không đặt mức nào khác.

### 2.1 `users` (`db.go:30-37`)

| Cột | Kiểu | Ràng buộc |
|---|---|---|
| `id` | UUID | PK, mặc định `gen_random_uuid()` |
| `email` | TEXT | NOT NULL, UNIQUE |
| `name` | TEXT | NOT NULL |
| `password_hash` | TEXT | NOT NULL, định dạng `scrypt:<salt hex>:<hash hex>` |
| `role` | TEXT | NOT NULL, mặc định `'reviewer'` |
| `created_at` | TIMESTAMPTZ | NOT NULL, mặc định `NOW()` |

### 2.2 `suites` (`db.go:39-66`)

| Cột | Kiểu | Ràng buộc / mặc định |
|---|---|---|
| `id` | UUID | PK |
| `name` | TEXT | NOT NULL |
| `slug` | TEXT | NOT NULL, UNIQUE |
| `description` | TEXT | NOT NULL, `''` |
| `target_base_url` | TEXT | NOT NULL |
| `steps_json`, `dataset_json`, `viewports_json`, `mask_selectors_json` | JSONB | NOT NULL, `'[]'` |
| `diff_threshold_pct` | REAL | NOT NULL, `0.5` |
| `max_retries` | INTEGER | NOT NULL, `0` |
| `schedule_interval_min` | INTEGER | NOT NULL, `0` |
| `webhook_url` | TEXT | NOT NULL, `''` |
| `webhook_format` | TEXT | NOT NULL, `'generic'` |
| `webhook_secret` | TEXT | NOT NULL, `''` — lưu dạng rõ |
| `last_scheduled_at` | TIMESTAMPTZ | cho phép NULL |
| `created_at`, `updated_at` | TIMESTAMPTZ | NOT NULL, `NOW()` |

### 2.3 `runs` (`db.go:68-90`)

| Cột | Kiểu | Ràng buộc / mặc định |
|---|---|---|
| `id` | UUID | PK |
| `suite_id` | UUID | NOT NULL, FK `suites(id)` ON DELETE CASCADE |
| `parent_run_id` | UUID | FK `runs(id)` ON DELETE SET NULL |
| `trigger_source` | TEXT | NOT NULL, `'manual'` |
| `git_sha` | TEXT | NOT NULL, `''` |
| `git_branch` | TEXT | NOT NULL, `'main'` |
| `target_override_url` | TEXT | NOT NULL, `''` |
| `status` | TEXT | NOT NULL, `'queued'` |
| `total_jobs`, `passed_jobs`, `failed_jobs`, `visual_diffs_count`, `flaky_jobs` | INTEGER | NOT NULL, `0` |
| `started_at`, `finished_at`, `cancelled_at` | TIMESTAMPTZ | cho phép NULL |
| `created_at` | TIMESTAMPTZ | NOT NULL, `NOW()` |

`started_at` được gán `NOW()` ngay lúc tạo run (`cp/api/suites_runs.go:489-490`), không phải lúc job đầu tiên bắt đầu.

### 2.4 `job_executions` (`db.go:92-128`)

| Cột | Kiểu | Ràng buộc / mặc định |
|---|---|---|
| `id` | UUID | PK; cũng là `Nats-Msg-Id` khi publish |
| `run_id` | UUID | NOT NULL, FK `runs(id)` ON DELETE CASCADE |
| `suite_id` | UUID | NOT NULL, FK `suites(id)` ON DELETE CASCADE |
| `shard_key` | TEXT | NOT NULL |
| `row_index` | INTEGER | NOT NULL |
| `row_name` | TEXT | NOT NULL |
| `row_vars_json` | JSONB | NOT NULL, `'{}'` |
| `viewport_name` | TEXT | NOT NULL |
| `viewport_width`, `viewport_height` | INTEGER | NOT NULL |
| `status` | TEXT | NOT NULL, `'queued'` |
| `duration_ms` | INTEGER | NOT NULL, `0` |
| `attempt_count` | INTEGER | NOT NULL, `1` |
| `is_flaky` | BOOLEAN | NOT NULL, `FALSE` |
| `assertions_json`, `console_errors_json`, `network_errors_json`, `masked_boxes_json` | JSONB | NOT NULL, `'[]'` |
| `metrics_json` | JSONB | NOT NULL, `'{}'` |
| `baseline_s3_key`, `actual_s3_key`, `diff_s3_key` | TEXT | NOT NULL, `''` |
| `diff_pixels`, `total_pixels` | INTEGER | NOT NULL, `0` |
| `diff_ratio_pct` | REAL | NOT NULL, `0` |
| `error_message`, `worker_id` | TEXT | NOT NULL, `''` |
| `started_at`, `finished_at` | TIMESTAMPTZ | cho phép NULL |
| `created_at` | TIMESTAMPTZ | NOT NULL, `NOW()` |

Không có ràng buộc duy nhất `(run_id, shard_key)`.

### 2.5 `visual_baselines` (`db.go:130-143`)

| Cột | Kiểu | Ràng buộc / mặc định |
|---|---|---|
| `id` | UUID | PK |
| `suite_id` | UUID | NOT NULL, FK `suites(id)` ON DELETE CASCADE |
| `shard_key` | TEXT | NOT NULL |
| `s3_key` | TEXT | NOT NULL |
| `width`, `height` | INTEGER | NOT NULL, `0` |
| `current_version` | INTEGER | NOT NULL, `1` |
| `approved_from_job_id` | UUID | không có FK |
| `updated_at` | TIMESTAMPTZ | NOT NULL, `NOW()` |
| | | UNIQUE `(suite_id, shard_key)` |

### 2.6 `baseline_versions` (`db.go:145-158`)

| Cột | Kiểu | Ràng buộc / mặc định |
|---|---|---|
| `id` | UUID | PK |
| `suite_id` | UUID | NOT NULL, FK `suites(id)` ON DELETE CASCADE |
| `shard_key` | TEXT | NOT NULL |
| `version_num` | INTEGER | NOT NULL |
| `s3_key` | TEXT | NOT NULL |
| `width`, `height` | INTEGER | NOT NULL, `0` |
| `approved_by` | TEXT | NOT NULL, `'system'` |
| `approved_from_job_id` | UUID | không có FK |
| `note` | TEXT | NOT NULL, `''` |
| `created_at` | TIMESTAMPTZ | NOT NULL, `NOW()` |
| | | UNIQUE `(suite_id, shard_key, version_num)` |

### 2.7 `worker_heartbeats`, `webhook_deliveries`, `audit_logs` (`db.go:160-192`)

| Bảng | Cột chính | Ghi chú |
|---|---|---|
| `worker_heartbeats` | `worker_id` TEXT PK; `hostname`, `chromium_version` TEXT; `concurrency`, `in_flight`, `completed_jobs` INTEGER; `last_seen_at` TIMESTAMPTZ | Không bao giờ bị dọn; mỗi lần worker khởi động lại với mã mặc định `worker-<hostname>-<pid>` tạo một dòng mới |
| `webhook_deliveries` | `id` UUID PK; `suite_id` FK CASCADE; `run_id` FK SET NULL; `event_type`, `target_url`, `format`, `status` TEXT; `http_status`, `latency_ms` INTEGER; `error_message` TEXT; `created_at` | Một dòng cho mỗi lần gửi, không có lần thử lại |
| `audit_logs` | `id` UUID PK; `actor_email`, `action`, `target_type`, `target_id` TEXT; `metadata_json` JSONB; `created_at` | Ghi ngoài transaction nghiệp vụ, lỗi ghi bị bỏ qua (`cp/api/handlers.go:125-138`) |

### 2.8 Index (`db.go:194-199`)

| Index | Bảng (cột) |
|---|---|
| `runs_suite_created_idx` | `runs (suite_id, created_at DESC)` |
| `jobs_run_idx` | `job_executions (run_id, row_index, viewport_name)` |
| `jobs_suite_shard_idx` | `job_executions (suite_id, shard_key, created_at DESC)` |
| `baseline_versions_lookup_idx` | `baseline_versions (suite_id, shard_key, version_num DESC)` — trùng chức năng với index của ràng buộc UNIQUE cùng ba cột |
| `webhook_deliveries_suite_idx` | `webhook_deliveries (suite_id, created_at DESC)` |
| `audit_logs_created_idx` | `audit_logs (created_at DESC)` |

Truy vấn `GET /v1/runs` không lọc suite sắp theo `runs.created_at DESC` (`suites_runs.go:611-616`) không có index riêng trên `created_at`.

### 2.9 Bố cục khoá trên S3

| Khoá | Ai ghi | Ý nghĩa |
|---|---|---|
| `runs/{runId}/{shardKey}/actual.png` | Worker (`wk/executor.ts:422-423`) | Ảnh chụp của lần thử cuối; mọi lần thử và mọi lần giao lại ghi đè cùng khoá |
| `runs/{runId}/{shardKey}/diff.png` | Worker (`executor.ts:440-441`) | Ảnh nhiệt vùng lệch |
| `baselines/{suiteId}/{shardKey}.png` | Worker khi bootstrap (`executor.ts:426-427`); control plane khi duyệt và hoàn tác (`jobs_baselines.go:312`, `:568`) | Baseline hiện hành — nội dung thay đổi theo thời gian |
| `baselines/{suiteId}/{shardKey}/v{N}.png` | Control plane (`jobs_baselines.go:232-233`, `:315`) | Bản lưu phiên bản N |

Bucket không bật versioning hay object lock; "bất biến" chỉ là quy ước đặt tên. Không có lifecycle rule.

## 3. Danh mục API

Mọi phản hồi lỗi có dạng `{"error": "<thông điệp>"}`. Lỗi 500 trả nguyên `err.Error()` của driver cho client (49 chỗ trong gói `api`).

### 3.1 Công khai

| Method | Path | Request | Phản hồi thành công | Mã lỗi |
|---|---|---|---|---|
| GET | `/health` | — | 200 `{status, version, postgres, jetstream{stream,messages,consumers}, minio, onlineWorkers, timestamp}` | 503 khi Postgres hoặc NATS lỗi |
| GET | `/demo-target` | query `variant`, `plan`, `coupon`, `flakeKey` | 200 HTML; lần đầu của mỗi `flakeKey` trả 500 | — |
| POST | `/v1/auth/register` | `{email, password, name}` | 201 `{user, accessToken, refreshToken, expiresIn}` | 400 dữ liệu sai; 409 email trùng; 500 |
| POST | `/v1/auth/login` | `{email, password}` | 200 như trên | 400; 401 sai thông tin; 500 |
| POST | `/v1/auth/refresh` | `{refreshToken}` | 200 như trên (cặp token mới) | 400; 401 token sai/hết hạn hoặc người dùng không còn |
| GET | `/v1/artifacts/*` | khoá S3 trên đường dẫn | 200 nội dung đối tượng, `Cache-Control: no-cache` | 400 khoá rỗng hoặc chứa `..`; 404 |
| POST | `/v1/webhooks/ci` | header `X-SpecWatch-Signature-256: sha256=<hex>`; thân `{suiteSlug, gitSha, gitBranch, targetOverrideUrl, varOverrides}` tối đa 1 MiB | 202 `{runId, suiteSlug, totalJobs, statusUrl, junitUrl}` | 400; 401 chữ ký sai; 404 slug không có; 500 |

### 3.2 Dành cho worker (header `X-Worker-Token`)

| Method | Path | Request | Phản hồi | Mã lỗi |
|---|---|---|---|---|
| POST | `/v1/internal/jobs/{id}/start` | `{workerId}` | 200 `{ok, cancelled}` | 401; 404; 500 (kể cả khi `id` không phải UUID) |
| POST | `/v1/internal/jobs/{id}/complete` | báo cáo job: `status`, `durationMs`, `attemptCount`, `isFlaky`, `assertions`, `consoleErrors`, `networkErrors`, `metrics`, `maskedBoxes`, `baselineS3Key`, `actualS3Key`, `diffS3Key`, `diffPixels`, `totalPixels`, `diffRatioPct`, `errorMessage`, `workerId`, `baselineBootstrapped`, `width`, `height` | 200 `{ok, runId, runStatus}` | 400 JSON sai; 401; **404 cho mọi lỗi của câu UPDATE**; 500 |
| POST | `/v1/internal/workers/heartbeat` | `{workerId, hostname, chromiumVersion, concurrency, inFlight, completedJobs}` | 200 `{ok}` | 400 thiếu `workerId`; 401; 500 |

### 3.3 Cần JWT — `viewer` trở lên

| Method | Path | Request | Phản hồi | Mã lỗi |
|---|---|---|---|---|
| GET | `/v1/auth/me` | — | 200 `{user{id,email,name,role}}` lấy từ claim, không đọc DB | 401 |
| GET | `/v1/events/stream` | token qua header hoặc `?token=` | 200 `text/event-stream` | 401; 503 |
| GET | `/v1/suites` | — | 200 `{suites[]}` kèm `runCount`, `baselineCount`; `webhookSecret` chỉ với admin trở lên | 500 |
| GET | `/v1/suites/{id}` | — | 200 `{suite}` | 400; 404; 500 |
| GET | `/v1/suites/{id}/baselines` | — | 200 `{baselines[{shardKey,s3Key,width,height,currentVersion,updatedAt,versions[]}]}` | 400; 500 |
| GET | `/v1/suites/{id}/analytics` | — | 200 `{suiteId, trend[≤20], shards[]}` | 400; 500 |
| GET | `/v1/suites/{id}/webhooks/deliveries` | — | 200 `{deliveries[≤30]}` | 400; 500 |
| GET | `/v1/runs` | query `suiteId` tuỳ chọn | 200 `{runs[≤30]}` | 500; `suiteId` không được kiểm tra định dạng UUID trước khi truy vấn |
| GET | `/v1/runs/{id}` | — | 200 `{run, jobs[]}` | 400; 404; 500 |
| GET | `/v1/runs/{id}/junit.xml` | — | 200 `application/xml`, `Content-Disposition: attachment` | 400; 404; 500 |
| GET | `/v1/workers` | — | 200 `{workers[≤30]}` kèm cờ `online` | 500 |
| GET | `/v1/audit-logs` | — | 200 `{logs[≤50]}` | 500 |

### 3.4 Cần JWT — `reviewer` trở lên

| Method | Path | Request | Phản hồi | Mã lỗi |
|---|---|---|---|---|
| POST | `/v1/suites/{id}/runs` | `{triggerSource, gitSha, gitBranch, targetOverrideUrl, varOverrides, onlyShardKeys, parentRunId}` — mọi trường tuỳ chọn, JSON sai bị bỏ qua | 202 `{runId, suiteId, totalJobs, status}` | 400; 403; 404; 500 (gồm lỗi mở rộng ma trận và lỗi publish) |
| POST | `/v1/runs/{id}/cancel` | — | 200 `{cancelled, runId}` | 400; 409 run đã xong hoặc không tồn tại; 500 |
| POST | `/v1/runs/{id}/retry-failed` | — | 202 `{runId, parentRunId, totalJobs, shardKeys}` | 400 không có shard hỏng; 404; 500 |
| POST | `/v1/runs/{id}/approve-all-diffs` | — | 200 `{approvedCount, runId, runStatus}` | 400; 500 |
| POST | `/v1/jobs/{id}/approve-baseline` | `{note}` | 200 `{approved, baselineS3Key, version, jobId, runId}` | 400 (gồm job chưa có ảnh và lỗi S3); 404; 500 |
| POST | `/v1/suites/{id}/baselines/{shardKey}/rollback` | `{versionNum}` | 200 `{rolledBack, shardKey, currentVersion, baselineS3Key}` | 400; 404 phiên bản không có; 500 |

### 3.5 Cần JWT — `admin` trở lên và `owner`

| Method | Path | Vai trò | Request | Phản hồi | Mã lỗi |
|---|---|---|---|---|---|
| POST | `/v1/suites` | admin | `{name, description, targetBaseUrl, steps, dataset, viewports, maskSelectors, diffThresholdPct, maxRetries, scheduleIntervalMin, webhookUrl, webhookFormat}` | 201 `{suite}` kèm `webhookSecret` | 400; 403; 500 |
| PATCH | `/v1/suites/{id}` | admin | các trường trên, tuỳ chọn | 200 `{suite}` | 400; 403; 404; 500 |
| POST | `/v1/suites/{id}/webhooks/test` | admin | — | 200 `{deliveryId, status, httpStatus, latencyMs, error}` | 400 chưa cấu hình URL; 403; 404; 500 |
| DELETE | `/v1/suites/{id}` | owner | — | 200 `{deleted: true}` | 400; 403; 404; 500 |

Đường dẫn README ghi là `GET /v1/webhooks/deliveries` không tồn tại; đường dẫn thật là `GET /v1/suites/{id}/webhooks/deliveries` (`cp/api/handlers.go:69`).

## 4. Các luồng kỹ thuật then chốt

### 4.1 Xác thực

```mermaid
sequenceDiagram
    autonumber
    participant B as Trình duyệt
    participant CP as Control plane
    participant PG as PostgreSQL
    B->>CP: POST /v1/auth/login {email, password}
    CP->>PG: SELECT users WHERE email
    CP->>CP: scrypt(N=16384, r=8, p=1), so sánh hằng thời gian
    CP-->>B: accessToken (24 giờ), refreshToken (7 ngày)
    B->>B: Lưu cả hai vào localStorage
    B->>CP: GET /v1/suites, Authorization Bearer access
    CP->>CP: Kiểm chữ ký HS256, type = access, exp
    CP->>CP: RequireRole đọc role từ claim
    CP-->>B: 200
    Note over B,CP: Khi access token hết hạn
    B->>CP: Yêu cầu bất kỳ
    CP-->>B: 401
    B->>CP: POST /v1/auth/refresh {refreshToken}
    CP->>PG: SELECT users WHERE id = sub (đọc lại role)
    CP-->>B: Cặp token mới (refresh cũ vẫn hợp lệ tới hạn)
    B->>CP: Gửi lại yêu cầu ban đầu
```

Chi tiết hiện thực:

- JWT tự viết bằng `crypto/hmac` (`cp/auth/auth.go:87-136`): header cố định `HS256`, claim gồm `sub`, `email`, `name`, `role`, `type`, `iat`, `exp`. Khi kiểm, mã tính lại chữ ký trên `header.payload` nhận được và so bằng `hmac.Equal`; không đọc `alg` trong header nên không có lỗ hổng `alg: none`.
- Token được nhận từ header `Authorization` **hoặc** tham số `?token=` trên **mọi** route cần JWT (`auth.go:153-162`), không riêng SSE.
- Vai trò lấy từ claim, không đọc lại DB ở mỗi yêu cầu; đổi vai trò trong DB chỉ có hiệu lực khi token được làm mới.
- Refresh token là JWT không trạng thái: không xoay vòng bắt buộc, không thu hồi, không có đăng xuất phía server.
- Phía client có khoá `refreshLock` để nhiều yêu cầu 401 đồng thời chỉ làm mới một lần (`web/lib/api.ts:277-307`).

### 4.2 Giao dịch ghi quan trọng: hoàn tất job và tổng hợp run

```mermaid
sequenceDiagram
    autonumber
    participant WA as Worker A
    participant WB as Worker B
    participant CP as Control plane
    participant PG as PostgreSQL
    par Hai job cùng run xong gần như đồng thời
        WA->>CP: /complete job a
        CP->>PG: BEGIN (tx A), UPDATE job a
        CP->>PG: SELECT runs FOR UPDATE (tx A giữ khoá)
    and
        WB->>CP: /complete job b
        CP->>PG: BEGIN (tx B), UPDATE job b
        CP->>PG: SELECT runs FOR UPDATE (tx B chờ)
    end
    CP->>PG: tx A đếm job (chưa thấy b), UPDATE runs, COMMIT
    PG-->>CP: tx B được khoá
    CP->>PG: tx B đếm job với snapshot mới (thấy a và b), UPDATE runs, COMMIT
```

Vì ở READ COMMITTED mỗi câu lệnh lấy snapshot mới, câu đếm của tx B chạy **sau** khi nhận khoá nên thấy kết quả đã commit của tx A. Thứ tự khoá luôn là dòng job rồi tới dòng run nên hai lần `/complete` không khoá chéo nhau. Thiết kế này đúng (`cp/api/jobs_baselines.go:93-150`, `:178-252`).

### 4.3 Thời gian thực (SSE)

```mermaid
sequenceDiagram
    autonumber
    participant B as Trình duyệt (EventSource)
    participant CP as Control plane
    participant N as NATS Core
    B->>CP: GET /v1/events/stream?token=JWT
    CP->>N: Subscribe specwatch.events (một subscription cho mỗi kết nối)
    CP-->>B: event connected
    loop Mỗi 15 giây
        CP-->>B: dòng chú thích ping
    end
    Note over CP,N: Handler khác publish sự kiện sau khi commit
    N-->>CP: LiveEvent JSON
    CP->>CP: Đẩy vào kênh đệm 64 phần tử, đầy thì bỏ
    CP-->>B: event job.completed + data
    B->>CP: GET /health, /v1/suites, /v1/runs, /v1/runs/{id}
```

- Loại sự kiện được publish: `run.created`, `run.updated`, `job.started`, `job.completed`, `baseline.updated`, `worker.heartbeat` (`cp/queue/nats.go:104-116` và các nơi gọi). Giao diện nghe 5 loại đầu (`web/app/page.tsx:162`).
- Sự kiện chỉ mang mã định danh và vài trường tóm tắt; giao diện coi mỗi sự kiện là tín hiệu "tải lại tất cả" và gọi 4 yêu cầu REST (`page.tsx:158-161`). Một run 24 shard sinh khoảng 50 sự kiện, tức khoảng 200 yêu cầu, không có gộp nhịp.
- Không có `id:` cho sự kiện nên không phát lại được qua `Last-Event-ID`. Sự kiện mất khi kết nối NATS gián đoạn hoặc kênh đầy; giao diện không có polling dự phòng.
- Sự kiện không được lọc theo người dùng hay suite.
- Chu kỳ ping trong mã là 15 giây (`cp/api/handlers.go:370`); ADR-02 ghi 20 giây.
- `EventSource` được tạo lại mỗi khi người dùng chọn run khác vì `selectedRunId` nằm trong danh sách phụ thuộc của effect (`page.tsx:170`). Khi access token hết hạn, URL vẫn mang token cũ; không có bước làm mới token cho SSE.
- Khi tắt server, `http.Server.Shutdown` không huỷ context của kết nối SSE đang mở nên sẽ chờ hết 10 giây (`apps/control-plane/cmd/server/main.go:75-77`).

### 4.4 Hàng đợi job (JetStream)

Cấu hình (`cp/queue/nats.go:67-86`):

| Đối tượng | Tham số | Giá trị |
|---|---|---|
| Stream `SPECWATCH_JOBS` | Subjects | `specwatch.jobs.execute` |
| | Retention | `WorkQueuePolicy` |
| | Storage | `FileStorage` |
| | MaxAge | 24 giờ |
| | Duplicates | 2 phút |
| Consumer `specwatch-playwright-workers` | Loại | pull, bền |
| | AckPolicy | `AckExplicit` |
| | AckWait | 90 giây |
| | MaxDeliver | 3 |
| | MaxAckPending, BackOff | không đặt (dùng mặc định của server) |

Hành vi của worker (`apps/worker/src/index.ts:105-150`):

```mermaid
flowchart TD
    A["consume(max_messages = concurrency)"] --> B{"Parse JSON được?"}
    B -- "Không" --> T["term()"]
    B -- "Có" --> C["POST /start"]
    C -- "cancelled = true" --> K["ack()"]
    C -- "Lỗi HTTP hoặc mạng" --> N["nak(3000)"]
    C -- "OK" --> D["executePlaywrightShard<br/>(1 + maxRetries lần thử)"]
    D -- "Ném lỗi (S3, trình duyệt)" --> N
    D --> E["POST /complete"]
    E -- "Lỗi" --> N
    E -- "200" --> K
    N --> R{"Đã giao đủ 3 lần?"}
    R -- "Chưa" --> A
    R -- "Rồi" --> X["Server ngừng giao lại<br/>job kẹt ở queued/running"]
```

Phân tích ngữ nghĩa giao nhận:

1. **Ít nhất một lần, có giới hạn.** Worker chết giữa chừng thì message không được ack, sau 90 giây server giao lại, tối đa 3 lần giao. Sau lần thứ ba không còn gì xảy ra: không có dead-letter, không ai nghe advisory `MAX_DELIVERIES`, control plane không có tiến trình dọn job quá hạn. Job giữ nguyên `running` và run không bao giờ kết thúc. Hành vi chính xác của message trong stream `WorkQueuePolicy` sau khi hết lượt giao (ở lại tới `MaxAge` hay không) cần kiểm chứng trên NATS 2.10 thật.
2. **Không có tín hiệu "đang xử lý".** Worker không gọi `msg.working()`. Job chạy quá 90 giây sẽ bị giao lại cho worker khác trong khi job đầu vẫn chạy. Thời lượng xấu nhất dễ vượt 90 giây (báo cáo 01, mục 7.7; đã đo 81,5 giây với 4 bước lỗi và `maxRetries = 1`).
3. **Bộ đệm phía client không giới hạn.** `consume({max_messages: concurrency})` của `nats` 2.29.3 giảm bộ đếm `pending` ngay khi message **đến từ server** và lập tức kéo lô mới khi `pending` xuống dưới ngưỡng, bất kể ứng dụng đã lấy message khỏi iterator hay chưa (`apps/worker/node_modules/nats/lib/jetstream/consumer.js:237-257`). Vòng `for await` của worker dừng ở `await Promise.race(inFlight)` khi đủ `concurrency`, nhưng thư viện vẫn tiếp tục kéo. Hệ quả: (a) message nằm chờ trong RAM của một worker trong khi đồng hồ `AckWait` của chúng đã chạy; (b) worker đầu tiên gom phần lớn hàng đợi, trái với "phân phối công bằng" README nêu; (c) hàng chờ dài hơn 90 giây sẽ bị giao lại và chạy trùng. Mức độ thực tế cần đo với một run vài chục shard chậm.
4. **Không idempotent ở phía nhận.** `/start` ghi `running` vô điều kiện (`jobs_baselines.go:44-47`); `/complete` ghi đè mọi trường không cần biết trạng thái hiện tại (`:186-213`). Lần giao trùng tới muộn sẽ: đưa job đã `passed` về `running`; ghi đè job đã được duyệt (`visual_diff → passed`) trở lại `visual_diff` và kéo run từ `passed` về `failed`; ghi đè job `cancelled`.
5. **Khử trùng khi publish có nhưng ít tác dụng.** `Nats-Msg-Id = jobId` với cửa sổ 2 phút (`nats.go:100`) chỉ chặn publish lặp; mã không publish lại bao giờ.
6. **Không có outbox.** Job được ghi DB rồi commit, sau đó mới publish từng message (`suites_runs.go:531-539`). Control plane chết hoặc NATS lỗi giữa vòng publish để lại run có job `queued` không bao giờ được giao; handler trả 500 nhưng run đã tồn tại. Kết nối NATS của control plane chỉ thử kết nối lại 10 lần cách nhau 2 giây (`nats.go:54-55`); quá 20 giây là đóng hẳn cho tới khi khởi động lại tiến trình.
7. **Lỗi không phân loại.** Mọi lỗi đều `nak(3000)`, kể cả lỗi vĩnh viễn (job đã bị xoá cùng suite trả 404). `/complete` lỗi sau khi đã chạy xong khiến **cả job** chạy lại thay vì chỉ gửi lại kết quả.
8. **Huỷ run.** Worker chỉ kiểm tra cờ huỷ tại `/start`. Message của run đã huỷ vẫn nằm trong hàng đợi cho tới khi có worker kéo về và ack.
9. **Tắt worker.** Khi nhận SIGTERM worker đóng trình duyệt ngay rồi `drain` (`index.ts:95-101`), không chờ job đang chạy. Kết quả của job dở dang phụ thuộc thứ tự lỗi phát sinh — có thể là `nak` (đúng) hoặc một báo cáo `failed` sai; cần kiểm chứng thực nghiệm.

### 4.5 Tích hợp ngoài

| Tích hợp | Chiều | Cơ chế | Mã |
|---|---|---|---|
| Kích hoạt từ CI | Vào | HMAC-SHA256 trên thân thô, một secret toàn cục `WEBHOOK_HMAC_SECRET`, không có dấu thời gian hay nonce | `cp/api/ops_webhooks.go:217-272` |
| Webhook cảnh báo | Ra | POST JSON, header `X-SpecWatch-Signature-256` ký bằng secret của suite, hết hạn 8 giây, theo chuyển hướng mặc định, chạy trong goroutine với `context.Background()`, không thử lại | `cp/webhook/webhook.go:111-154`, `jobs_baselines.go:270`, `:595-631` |
| Trang đích kiểm thử | Ra (từ worker) | `page.goto(target)` với URL bất kỳ | `wk/executor.ts:151` |

## 5. Tính nhất quán và tương tranh

| Thao tác | Ranh giới transaction | Khoá | Đánh giá |
|---|---|---|---|
| Tạo run (`suites_runs.go:476-533`) | Một tx: 1 dòng `runs` + N dòng `job_executions` | — | Đúng trong DB. Đọc suite và baseline nằm ngoài tx. Publish nằm sau commit, không có outbox (mục 4.4, điểm 6) |
| `/start` (`jobs_baselines.go:25-48`) | Không có tx; một SELECT và hai UPDATE rời | — | Huỷ run xen giữa SELECT và UPDATE làm job trở lại `running` trong một run đã huỷ |
| `/complete` (`:178-252`) | Một tx: UPDATE job, bootstrap baseline, tổng hợp run | Khoá dòng job, `FOR UPDATE` dòng run | Tổng hợp đúng. Thiếu điều kiện trạng thái ở câu UPDATE job. Lệnh `Store.Copy` sang `v1.png` chạy trong tx và lỗi bị bỏ qua (`:233`) — DB có thể ghi nhận `v1` mà S3 không có |
| Duyệt một baseline (`:354-402`) | Một tx gồm cả hai lệnh sao chép S3 | Advisory lock theo `(suiteId:shardKey)`, khoá dòng job, `FOR UPDATE` dòng run | Đánh số phiên bản đúng. Sao chép S3 không thể hoàn tác: lỗi ở các câu SQL sau đó hoặc lỗi commit để lại ảnh canonical đã đổi trong khi DB quay lui |
| Duyệt hàng loạt (`:404-469`) | Một tx cho N job; danh sách job đọc **trước** tx | N advisory lock theo thứ tự `shard_key` tăng dần | Thứ tự khoá nhất quán nên không khoá chéo. Lỗi ở job thứ k: DB quay lui toàn bộ nhưng `k − 1` ảnh canonical đã bị ghi đè. Hai yêu cầu đồng thời cùng run tạo phiên bản trùng vì trong tx không kiểm tra lại `status = 'visual_diff'` |
| Hoàn tác (`:535-593`) | Không có tx; đọc phiên bản, sao chép S3, UPDATE | **Không lấy advisory lock** | Chạy đua với một lần duyệt đồng thời: thứ tự hai lệnh sao chép S3 và hai lệnh UPDATE có thể đan xen, ảnh canonical và `current_version` lệch nhau. UPDATE không kiểm tra số dòng bị ảnh hưởng |
| Bootstrap (`:220-241` và `wk/executor.ts:425-429`) | Trong tx `/complete`, `ON CONFLICT DO NOTHING` | Không lấy advisory lock | Hai run đầu tiên chạy song song đều ghi đè khoá canonical trên S3; DB chỉ nhận job tới trước; bản `v1.png` là nội dung canonical tại thời điểm sao chép, có thể không khớp ảnh canonical cuối cùng |
| Huỷ run (`suites_runs.go:749-780`) | Một tx: UPDATE run có điều kiện trạng thái, UPDATE job | Khoá dòng | Đúng trong DB; lỗi của câu UPDATE job bị bỏ qua |
| Scheduler (`handlers.go:410-434`) | Không có tx | — | UPDATE `last_scheduled_at` rồi mới kích hoạt, lỗi kích hoạt bị nuốt; hai bản control plane cùng chạy sẽ kích hoạt đôi |
| Heartbeat (`ops_webhooks.go:34-45`) | Một câu UPSERT | — | Đúng |

Về advisory lock: `pg_advisory_xact_lock(hashtext(...))` dùng băm 32 bit; hai cặp khoá khác nhau trùng băm chỉ bị tuần tự hoá thừa, không sai dữ liệu. Khoá tự nhả khi tx kết thúc.

Idempotency tổng thể: không có khoá idempotency ở API công khai (kích hoạt run bấm hai lần tạo hai run), không có ở `/complete`, không có ở duyệt.

## 6. Bảo mật

### 6.1 Xác thực và phân quyền

| Chủ đề | Hiện trạng | Dẫn chứng |
|---|---|---|
| Băm mật khẩu | scrypt `N=16384, r=8, p=1`, salt 16 byte, so sánh hằng thời gian. ADR-07 ghi `N=32768` | `cp/auth/auth.go:45-75` |
| Đăng ký | Mở cho mọi người, cấp `reviewer` | `cp/api/handlers.go:197-248` |
| Vai trò | Lưu trong claim, tin trong 24 giờ | `auth.go:170-203` |
| Token trong URL | Nhận ở mọi route | `auth.go:158-160` |
| Lưu token | `localStorage` | `web/lib/api.ts:238-269` |
| Token worker | Một chuỗi tĩnh dùng chung; middleware **bỏ qua kiểm tra nếu chuỗi cấu hình rỗng** (không xảy ra với cấu hình hiện tại vì luôn có giá trị mặc định) | `auth.go:205-220` |
| Phân quyền theo tài nguyên | Không có; chỉ theo vai trò toàn cục | `handlers.go:59-100` |
| Tài khoản mẫu | `AUTO_SEED` mặc định `true` tạo `owner@specwatch.dev` / `specwatch123`; mật khẩu nằm sẵn trong mã giao diện; `docker-compose.yml` ghi cứng `AUTO_SEED: "true"` | `cp/config/config.go:44`, `cp/demo/target.go:203-230`, `web/components/AuthGate.tsx:179`, `docker-compose.yml:75` |

### 6.2 Quản lý secret

Mọi secret có giá trị mặc định ghi trong mã và được dùng khi biến môi trường vắng mặt (`config.go:30-44`, `apps/worker/src/index.ts:12-20`):

| Secret | Giá trị mặc định | Hệ quả nếu không đổi |
|---|---|---|
| `JWT_SECRET` | `specwatch-dev-jwt-secret-change-me` | Ai cũng tự ký được token `owner` |
| `WORKER_TOKEN` | `specwatch-dev-worker-token` | Ai cũng gọi được `/v1/internal/*`, ghi kết quả job tuỳ ý |
| `WEBHOOK_HMAC_SECRET` | `specwatch-dev-hmac-secret` | Ai cũng kích hoạt được run qua `/v1/webhooks/ci` với `targetOverrideUrl` tuỳ ý |
| `MINIO_ACCESS_KEY` / `MINIO_SECRET_KEY` | `specwatch` / `specwatch_secret` | Toàn quyền bucket |
| Mật khẩu Postgres | `specwatch_dev` | — |

Không có bước kiểm tra "đang ở production mà còn dùng giá trị mặc định thì từ chối khởi động". Secret webhook của suite lưu dạng rõ và được trả về trong mọi `GET /v1/suites` cho admin trở lên; hai suite mẫu có secret ghi cứng (`target.go:291`, `:321`).

### 6.3 Kiểm tra đầu vào

| Đầu vào | Kiểm tra hiện có | Thiếu |
|---|---|---|
| `targetBaseUrl`, `targetOverrideUrl`, `target` của bước `goto` | Chỉ kiểm tra không rỗng | Scheme, tên miền, dải IP nội bộ — không có ở cả control plane lẫn worker |
| `varOverrides` | Không | Có thể ghi đè cả biến `baseUrl` (`cp/matrix/expander.go:145-149`) |
| `webhookUrl` | Cắt khoảng trắng | Scheme, đích nội bộ |
| Selector che | Độ dài ≤ 200, bỏ trùng | — |
| `status` trong `/complete` | Không | Giá trị lạ làm run không bao giờ đạt đủ `done` |
| Kích thước thân request | Chỉ webhook CI giới hạn 1 MiB | Mọi endpoint khác đọc không giới hạn |
| Khoá ảnh | Cấm rỗng và `..` | Không giới hạn tiền tố; mọi đối tượng trong bucket đều tải được |
| Email | Chứa `@` | — |
| SQL | Toàn bộ dùng tham số hoá | — |

### 6.4 CORS, giới hạn tần suất, header

- CORS: `Access-Control-Allow-Origin: *` cho mọi route, cho phép cả header `X-Worker-Token` (`handlers.go:106-117`). Vì token nằm trong `localStorage` chứ không phải cookie, `*` không trực tiếp gây CSRF, nhưng mở cho mọi trang web gọi các endpoint công khai.
- Giới hạn tần suất: không có ở bất kỳ endpoint nào, kể cả đăng nhập (mỗi lần tốn một phép scrypt) và đăng ký.
- Header bảo mật (CSP, HSTS, `X-Content-Type-Options`): không đặt. Endpoint ảnh trả `Content-Type` theo metadata do bên tải lên S3 khai.
- Thời hạn HTTP server: chỉ có `ReadHeaderTimeout` 10 giây (`cmd/server/main.go:57-61`).

### 6.5 Các bề mặt tấn công chính

```mermaid
flowchart LR
    A["Kẻ tấn công ẩn danh"] -->|"1. POST /v1/auth/register"| R["Nhận vai trò reviewer"]
    R -->|"2. POST /v1/suites/{id}/runs<br/>targetOverrideUrl hoặc varOverrides.baseUrl"| J["Job trên JetStream"]
    J -->|"3. page.goto(URL bất kỳ)"| W["Worker Chromium --no-sandbox"]
    W -->|"file:// trên máy worker"| F["Tệp cục bộ"]
    W -->|"http nội bộ"| I["control-plane, MinIO, metadata đám mây"]
    W -->|"4. Ảnh chụp và innerText"| S["S3 + assertions_json"]
    S -->|"5. GET /v1/artifacts/* không xác thực<br/>GET /v1/runs/{id}"| A
```

1. **SSRF và đọc tệp cục bộ qua worker.** Đã chạy thử trực tiếp hàm thực thi của worker với bước `goto file:///etc/hostname`: bước điều hướng báo thành công, `assertText` trả nội dung tệp trong trường `actual`, ảnh chụp được lưu. Kẻ tấn công chỉ cần tự đăng ký. Nếu secret HMAC còn mặc định thì không cần cả tài khoản.
2. **Ảnh công khai.** `/v1/artifacts/*` không yêu cầu xác thực (`handlers.go:45`); khoá ảnh đoán được nếu biết `runId` và shard key, và cả hai đều lộ qua API cho mọi `viewer`.
3. **Worker là vùng tin cậy thấp nhưng có quyền cao.** Chromium chạy với `--no-sandbox` (`apps/worker/src/index.ts:66`) trên trang không tin cậy, trong khi tiến trình giữ thông tin xác thực ghi toàn bucket (gồm `baselines/`) và token gọi `/v1/internal/*` cho mọi job.
4. **SSRF từ control plane qua webhook** (cần `admin`): `webhookUrl` tuỳ ý, phản hồi trả về mã HTTP và độ trễ, đủ để dò cổng nội bộ (`ops_webhooks.go:122-145`).
5. **Từ chối dịch vụ rẻ:** bản đồ `flakeSeen` của `/demo-target` tăng không giới hạn theo `flakeKey` (`cp/demo/target.go:17-31`); `handleServeArtifact` đọc cả đối tượng vào RAM (`cp/storage/minio.go:52-72`); đăng nhập tốn CPU scrypt không giới hạn tần suất.
6. **Phát lại webhook CI:** chữ ký không gắn thời gian nên một request hợp lệ bị nghe lén có thể gửi lại vô hạn.

## 7. Kiến trúc frontend

| Khía cạnh | Hiện trạng | Dẫn chứng |
|---|---|---|
| Mô hình render | Next.js App Router với `output: 'standalone'`, nhưng chỉ có một route `/` và toàn bộ là client component (`'use client'`). Không dùng server component, route handler, middleware hay server action. Thực chất là SPA tĩnh | `web/app/page.tsx:1`, `apps/web/next.config.ts` |
| Cấu trúc component | `page.tsx` 715 dòng giữ 17 biến `useState`, mọi handler và JSX của tab chính; 7 component con cho đăng nhập, trình tạo suite, trình xem ảnh lệch, baseline, analytics, đội worker, đoạn mẫu CI | `page.tsx:74-90` |
| Điều hướng | Tab bằng state cục bộ; không có URL cho run hay job nên không chia sẻ liên kết tới một ảnh lệch được | `page.tsx:76`, `:259-264` |
| Quản lý state | Chỉ `useState`/`useEffect`; không có thư viện cache dữ liệu. Mỗi sự kiện SSE gọi lại toàn bộ | `page.tsx:108-170` |
| Gọi API | Một hàm `req` bọc `fetch`, tự gắn Bearer, tự làm mới token một lần khi gặp 401 | `web/lib/api.ts:309-344` |
| Địa chỉ API | `NEXT_PUBLIC_API_URL` được nhúng lúc build; đổi địa chỉ phải build lại image | `api.ts:1-3`, `apps/web/Dockerfile:3-4` |
| Xử lý lỗi | Không nhất quán: `loadOverview` và `handleRunSuite` hiển thị lỗi; `handleBulkApprove`, `handleRetryFailed`, `handleCancelRun`, `VisualDiffViewer.handleApprove` chỉ có `try/finally` nên lỗi thành promise bị từ chối không ai bắt; `loadRunDetail` nuốt lỗi | `page.tsx:216-251`, `web/components/VisualDiffViewer.tsx:46-56` |
| Phân quyền hiển thị | `canRole` ẩn hoặc khoá nút | `api.ts:226-236` |
| Trình xem ảnh lệch | 4 chế độ: thanh trượt (dùng `clip-path`), chồng mờ (opacity), cạnh nhau 3 cột, ảnh nhiệt. Vùng che chỉ hiện dưới dạng nhãn chữ toạ độ, không vẽ đè lên ảnh. Màu nhãn tỉ lệ lệch so với hằng số `0.5` chứ không so với ngưỡng của suite | `VisualDiffViewer.tsx:186-300`, `:163` |
| Trình tạo suite | Dataset nhập bằng JSON thô; một ô nhập dùng chung cho `expected` và `value` (đổi action sau khi nhập làm ô hiển thị giá trị cũ); không có ô cho `attribute` của `assertAttribute`; selector che tách bằng dấu phẩy nên selector chứa dấu phẩy bị cắt | `web/components/SuiteBuilderModal.tsx:330-342`, `:125-128` |
| Mã demo lẫn trong sản phẩm | Mọi suite đều có nút "Run Stable Matrix" và "Inject Regression Run" gửi `varOverrides.variant` và mã commit giả | `page.tsx:196-214`, `:422-440` |
| Ảnh | Thẻ `<img>` trỏ thẳng `/v1/artifacts/...` không kèm token — đây là lý do endpoint ảnh để công khai | `api.ts:271-275` |

## 8. Triển khai và vận hành

### 8.1 docker-compose (`docker-compose.yml`)

| Dịch vụ | Image / build | Cổng máy chủ | Healthcheck | Phụ thuộc |
|---|---|---|---|---|
| `postgres` | `postgres:16-alpine` | 5434 → 5432 | `pg_isready` | — |
| `nats` | `nats:2.10-alpine`, tham số `-js -m 8222` | 4222, 8222 | `wget /healthz` | — |
| `minio` | `coollabsio/minio:latest` | 9000, 9001 | `mc ready local` | — |
| `control-plane` | build `apps/control-plane` | 8080 | **không có** | postgres, nats, minio (healthy) |
| `worker` | build `apps/worker`, chạy `--scale worker=2` | — | không có | nats, minio (healthy), control-plane (started) |
| `web` | build `apps/web` | 3000 | không có | control-plane |

Nhận xét:

- Không dịch vụ nào có `restart:`. Worker thoát với mã 1 nếu sau 20 lần thử (30 giây) vẫn chưa thấy consumer (`apps/worker/src/index.ts:50-62`); control plane thoát nếu DB, MinIO hoặc NATS chưa sẵn sàng. Không có gì khởi động lại chúng.
- NATS không gắn volume: dữ liệu JetStream (`FileStorage`) mất khi container bị tạo lại, trong khi job trong Postgres vẫn `queued`.
- Mọi cổng hạ tầng (Postgres, NATS, bảng điều khiển MinIO) đều mở ra máy chủ.
- Image MinIO là bản dựng của bên thứ ba với tag `latest`, không cố định phiên bản.
- Image worker dựa trên `mcr.microsoft.com/playwright:v1.50.0-noble` nhưng `Dockerfile` chỉ sao chép `package.json` (không có lock file) rồi `npm install` với khoảng phiên bản `^1.50.0`; lock file trong repo đang ở 1.66.1. Phiên bản thư viện và bộ trình duyệt cài sẵn trong image sẽ lệch nhau; khả năng cao Chromium không khởi chạy được trong container. Chưa kiểm chứng vì không được chạy Docker.
- `Dockerfile` của control plane chạy `go mod tidy` trong lúc build; của web cũng không sao chép lock file.

### 8.2 Health check, logging, quan sát

| Khía cạnh | Hiện trạng |
|---|---|
| Health | `GET /health` kiểm tra Postgres (ping), NATS (thông tin stream), đếm worker online; **không** kiểm tra MinIO dù có trả tên bucket (`cp/api/handlers.go:140-165`). Không tách liveness và readiness |
| Log | Control plane chỉ ghi log trong `main.go` (7 lời gọi `log.Printf`/`Fatalf`/`Println`); toàn bộ `internal/` **không có một dòng log nào**. Không có log truy cập, không có mã yêu cầu. Middleware duy nhất là `Recoverer`. Worker dùng `console.log` dạng chuỗi |
| Lỗi bị bỏ qua | 41 chỗ trong gói `api` gán kết quả lỗi cho `_` |
| Metrics, tracing | Không có |
| Số đo hàng đợi | `/health` trả số message và số consumer của stream; không có độ trễ, số chưa ack, số giao lại |
| Kiểm toán | `audit_logs` ghi 9 loại hành động: `suite.created`, `suite.updated`, `suite.deleted`, `run.cancelled`, `run.retry_failed`, `baseline.approved`, `baseline.bulk_approved`, `baseline.rollback`, `webhook.tested`. Không ghi đăng nhập, đăng ký, kích hoạt run. Giao diện chỉ hiện hành động và email, không hiện đối tượng hay metadata |

### 8.3 Khởi động và tắt

Thứ tự khởi động của control plane (`cmd/server/main.go:20-79`): đọc cấu hình → kết nối Postgres và chạy DDL → kết nối MinIO, tạo bucket nếu thiếu → kết nối NATS, tạo hoặc cập nhật stream và consumer → seed nếu bật → chạy scheduler → mở HTTP. Tắt: nhận SIGINT/SIGTERM, huỷ context gốc, `Shutdown` với hạn 10 giây.

Chạy nhiều bản control plane: SSE hoạt động đúng nhờ mỗi kết nối tự subscribe NATS Core; nhưng scheduler chạy trong mọi bản nên run định kỳ bị nhân đôi, và DDL lúc khởi động có thể đụng nhau khi hai bản cùng tạo bảng lần đầu.

### 8.4 CI

Xem phân tích từng bước ở báo cáo 03, mục 5. Tóm tắt: 4 job (Go, worker, web, E2E toàn hệ thống), chạy trên `push` vào `main` và mọi pull request; không lint, không build image Docker, không quét bảo mật.

## 9. Các quyết định kiến trúc

README nói có ADR-01 đến ADR-09; `docs/architecture.md` có 8 mục (ADR-01 đến ADR-08).

| ADR | Quyết định | Được gì | Mất gì / chưa đạt |
|---|---|---|---|
| 01 — Go cho control plane, Node cho worker | Tách điều phối khỏi trình duyệt | Binary nhỏ, worker thay thế và co giãn độc lập | Hợp đồng message `JobMessage` khai báo hai lần ở hai ngôn ngữ, không có schema chung hay test hợp đồng (`cp/queue/nats.go:22-35` và `wk/executor.ts:14-27`). ADR nói worker "chỉ giao tiếp qua JetStream và callback HTTP" nhưng thực tế còn ghi thẳng S3 |
| 02 — JetStream cho job, NATS Core cho sự kiện | Hàng đợi bền + pub/sub nhẹ | Một hạ tầng cho hai nhu cầu; SSE chạy được với nhiều bản control plane | Cách tiêu thụ ở worker làm hỏng cam kết "không mất job" và "công bằng" (mục 4.4). Sự kiện mất không có bù. Lựa chọn thay thế hợp lý cho quy mô này: hàng đợi ngay trên Postgres bằng `SELECT ... FOR UPDATE SKIP LOCKED`, bỏ được vấn đề ghi kép DB–hàng đợi |
| 03 — Tổng hợp run bằng `FOR UPDATE` | Khoá dòng run rồi đếm lại từ bảng job | Đúng dưới tải đồng thời, đơn giản, tự sửa sai sau mỗi lần gọi | Mọi lần hoàn tất job của cùng run xếp hàng trên một khoá và chạy một câu đếm O(số job); chấp nhận được ở vài trăm job. Vì trạng thái luôn tính lại nên các lần ghi trùng làm run đổi trạng thái sau khi đã kết thúc |
| 04 — Căn khung và che vùng trước khi so | Không sập khi khác kích thước; loại vùng động | Đơn giản, có test | Phần đệm trong suốt bị coi như trắng; toạ độ che theo khung nhìn; che sau khi chụp nên ảnh lưu trữ vẫn chứa nội dung động. Playwright có sẵn tuỳ chọn `mask` và `animations: 'disabled'` cho `page.screenshot` nhưng không được dùng |
| 05 — Phiên bản baseline trên S3 + advisory lock | Mỗi lần duyệt sao chép hai lần; hoàn tác là sao chép ngược | Đánh số đơn điệu; hoàn tác nhanh | Khoá canonical có nội dung thay đổi; S3 và DB không cùng transaction; hoàn tác không lấy khoá. Thiết kế thay thế: chỉ ghi đối tượng bất biến (theo phiên bản hoặc theo băm nội dung) và để "baseline hiện hành" là một con trỏ trong DB — khi đó duyệt và hoàn tác chỉ còn là một câu UPDATE |
| 06 — Tự thử lại và gắn nhãn flaky | Thử lại trong cùng worker, context mới | Giảm báo động giả do mạng | Thử lại cả `visual_diff` (thường là lỗi tất định) làm job chậm gấp `1 + maxRetries` lần và đẩy thời lượng vượt hạn ack; thời lượng báo cáo chỉ của lần thử cuối |
| 07 — Tự viết mật mã bằng thư viện chuẩn | Không phụ thuộc thư viện JWT | Ít phụ thuộc, mã ngắn dễ đọc | Tự gánh phần thu hồi, xoay khoá, `kid`, `nbf`, `aud`. Tham số scrypt trong ADR (`N=32768`) khác mã (`16384`) |
| 08 — Trang demo tất định trong control plane | Demo chạy ngoại tuyến | Kiểm thử và trình diễn ổn định | Mã demo nằm trong binary production (route công khai, bản đồ `flakeSeen` trong RAM), seed tài khoản mặc định bật, giao diện gắn cứng nút demo. "Đồng hồ chạy" thực ra là dấu thời gian do server chèn lúc render, không đổi sau khi trang đã tải (`cp/demo/target.go:91`) |

Quyết định không được ghi thành ADR nhưng có ảnh hưởng lớn:

- **Worker ghi baseline trực tiếp lên S3 khi bootstrap** — tạo hai nơi ghi cùng một khoá và bỏ qua vòng duyệt.
- **Endpoint ảnh công khai** để thẻ `<img>` dùng được — đánh đổi bảo mật lấy sự đơn giản của giao diện.
- **DDL nội tuyến thay cho migration** — nhanh cho demo, không có đường lui khi cần đổi kiểu cột hay thêm ràng buộc.
- **Một transaction trộn cả lời gọi S3** — làm tx giữ khoá trong lúc chờ mạng và không đảm bảo được tính nguyên tử.
