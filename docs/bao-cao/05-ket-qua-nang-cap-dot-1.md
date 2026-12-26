# SpecWatch — Kết quả nâng cấp Đợt 1

- **Ngày thực hiện:** 2026-12-26
- **Nền:** commit `c967799` (nhánh `main`). Thay đổi nằm trên nhánh `fix/phase-1-hardening`, pull request số 1 của repo, commit theo nhóm (control plane, worker, web, hạ tầng/CI, tài liệu, và một bản sửa sau lượt CI đầu). **Chưa gộp vào `main`.**
- **Phạm vi:** Đợt 1 của [04-danh-gia-va-lo-trinh-nang-cap.md](04-danh-gia-va-lo-trinh-nang-cap.md) (R1-01 … R1-10).
- Các báo cáo 01–04 mô tả mã tại `c967799`; tài liệu này ghi phần đã đổi so với mốc đó.

## 1. Tóm tắt theo hạng mục lộ trình

| Mã | Mục tiêu | Trạng thái | Kiểm chứng bằng |
|---|---|---|---|
| R1-01 | Chặn SSRF và đọc tệp (SEC-01, SEC-05) | **Xong** | Unit test `netguard` (Go), `egress.test.ts` (worker); integration test Go `TestIntegrationSSRFDestinationsAreRejectedEverywhere`, `TestIntegrationStrictGuardBlocksLoopbackAndWebhookRedirects`; Chromium thật: `file://`, chuyển hướng vào mạng trong, tài nguyên nhúng đều bị chặn; kịch bản khai thác trước/sau (mục 3.2) |
| R1-02 | Khoá xác thực và secret (SEC-02, SEC-03, SEC-04, SEC-09) | **Xong** | `config_test.go`, `config.test.ts`; integration test đăng ký / demo / ảnh có chữ ký / audit log; container control plane thiếu secret thoát kèm thông báo; E2E xác nhận ảnh tải được qua URL ký và bị 401 khi bỏ chữ ký |
| R1-03 | Máy trạng thái job, `/complete` idempotent (BUG-03, BUG-18, BUG-23) | **Xong** | `TestIntegrationJobStateMachineIsIdempotent` (start trùng, tiếp quản khi hết lease, release, complete lặp, complete sau khi duyệt, sau khi huỷ) |
| R1-04 | Tiêu thụ JetStream đúng (BUG-01, BUG-02) | **Xong, tiêu chí kiểm chứng đạt một phần** | `jobRunner.test.ts` (13 test vòng đời một lần giao), `consumer.int.test.ts` trên NATS thật: 12 job, 2 worker × 2 slot, job dài gấp 2,5 lần `AckWait` → mỗi job chạy đúng 1 lần, 0 lần giao lại, `num_ack_pending ≤ 4`. Chưa có test SIGTERM giữa job trên NATS thật (mục 5) |
| R1-05 | Không còn job kẹt (BUG-04) | **Xong** | `TestIntegrationReaperResolvesStuckJobs`: chưa publish, mất message, worker chết, quá thời gian chạy, run đã huỷ; run kết thúc `failed` và webhook được gửi |
| R1-06 | So ảnh đóng khi lỗi, vùng che đúng toạ độ (BUG-05, BUG-06) | **Xong** | `chromium.int.test.ts`: baseline mất / hỏng → `failed`; storage không tới được → ném lỗi; vùng che dưới màn hình sau khi cuộn → lệch 0 điểm ảnh, bỏ che → `visual_diff` |
| R1-07 | Bootstrap baseline chỉ ở control plane, chỉ khi đạt (BUG-07, BUG-17) | **Xong** | `TestIntegrationBaselineBootstrapOnlyFromPassedJobs`: job hỏng không tạo baseline; hai lần hoàn tất đồng thời → đúng 1 `v1`, ảnh canonical trùng byte với `v1`; kích thước lưu là kích thước ảnh (1280×2400) |
| R1-08 | Docker tái lập được, CI kiểm chứng (BUG-14, DEBT-06, DEBT-09) | **Xong** | CI trên GitHub (lượt 51961805093, 2026-12-26): cả 5 job đạt, gồm job `docker-images` build cả ba image từ lock file (image worker trên nền `playwright:v1.66.1-noble`) và job E2E toàn hệ thống. Cục bộ: image control plane và web build và chạy thử (user không phải root). Chưa chạy `docker compose up` trọn bộ (mục 5) |
| R1-09 | Chạy lại đúng tham số (BUG-10, BUG-11) | **Xong** | `TestIntegrationRetryFailedKeepsVarOverrides`, unit test `expander_test.go` (trùng shard key, slug tiếng Việt, cấm `baseUrl`) |
| R1-10 | Tài liệu khớp mã (DEBT-12) | **Xong** | `README.md`, `docs/architecture.md` (thêm ADR-09, ADR-10) sửa theo bảng mục 1 của báo cáo 04 |

## 2. Những gì đã đổi

Tiền tố: `cp/` = `apps/control-plane/internal/`, `wk/` = `apps/worker/src/`, `web/` = `apps/web/src/`.

### 2.1 Control plane (Go)

| Vùng | Thay đổi | Tệp |
|---|---|---|
| Chặn đích truy cập | Gói mới `netguard`: chỉ `http`/`https`, không nhúng tài khoản, host phải nằm trong `ALLOWED_TARGET_HOSTS` (host, IP hoặc host:port) hoặc mọi địa chỉ phân giải được đều là địa chỉ công cộng. `HTTPClient` kiểm lại từng lần chuyển hướng và cả địa chỉ thực sự kết nối (chống DNS rebinding) | `cp/netguard/netguard.go` |
| Điểm áp dụng | Tạo/sửa suite (`targetBaseUrl`, `webhookUrl`, `goto` tuyệt đối), kích hoạt run (kiểm lại cả suite đã lưu từ trước), gửi webhook. Cấm `baseUrl` trong `vars` của dataset và trong `varOverrides`. `targetOverrideUrl` cần quyền `admin` | `cp/api/suites_runs.go`, `cp/matrix/expander.go`, `cp/webhook/webhook.go` |
| Cấu hình đóng khi thiếu | `config.Load()` trả lỗi nếu thiếu `JWT_SECRET` (≥ 32 ký tự), `WORKER_TOKEN`, `WEBHOOK_HMAC_SECRET`, `MINIO_ACCESS_KEY`, `MINIO_SECRET_KEY`. `AUTO_SEED` và `ALLOW_SIGNUP` mặc định `false`. `BOOTSTRAP_OWNER_EMAIL/PASSWORD` tạo owner đầu tiên | `cp/config/config.go`, `cmd/server/main.go` |
| Đăng ký và demo | Đăng ký trả 403 nếu không bật `ALLOW_SIGNUP`; tài khoản mới luôn là `viewer`. Chế độ demo (`AUTO_SEED=true`): tài khoản mẫu nhận mật khẩu ngẫu nhiên mỗi lần khởi động, đăng nhập qua `POST /v1/auth/demo-login`; route này và `/demo-target` không tồn tại ngoài chế độ demo | `cp/api/handlers.go`, `cp/demo/target.go` |
| Ảnh | `/v1/artifacts/<key>?exp=&sig=`: HMAC-SHA256 trên `key` và `exp`, khoá dẫn xuất từ `JWT_SECRET`; không chữ ký → 401, sai/hết hạn → 403; chỉ nhận khoá dưới `runs/` và `baselines/`. API trả sẵn `baselineUrl`, `actualUrl`, `diffUrl`, `url` | `cp/api/artifacts.go` |
| Lộ thông tin | `/health` chỉ còn trạng thái + cờ `demoMode`, `signupEnabled`; chi tiết hạ tầng chuyển sang `GET /v1/system/status` (cần đăng nhập). `/v1/audit-logs` cần `admin`. Lỗi 500 không còn trả `err.Error()`, chỉ trả mã yêu cầu. Token trên query string chỉ được nhận ở route SSE. Giới hạn thân yêu cầu 2 MiB. CORS theo `ALLOWED_ORIGINS` | `cp/api/handlers.go`, `cp/api/errors.go`, `cp/auth/auth.go` |
| Máy trạng thái job | `/start` chỉ nhận từ `queued`, từ chính worker đang giữ, hoặc khi lease đã hết; ngược lại trả `skip: true`. `/heartbeat` gia hạn lease, trả `alive: false` khi job bị huỷ, đã xong, bị tiếp quản hoặc quá thời gian. `/release` trả job về `queued`. `/complete` kiểm tra `status`, khoá ảnh phải thuộc `runs/<runId>/`, và idempotent (job đã kết thúc → `ignored: true`) | `cp/api/jobs_baselines.go` |
| Baseline | `v1` do control plane tạo trong `/complete`, chỉ khi `passed`, dưới advisory lock, lỗi sao chép làm cả yêu cầu thất bại. Duyệt chỉ nhận job `visual_diff`/`passed` (job `failed` → 409). Hoàn tác chạy trong transaction có khoá | `cp/api/jobs_baselines.go` |
| Outbox và reaper | Mỗi dòng job mang `message_json`, `publish_count`, `last_published_at`, `lease_expires_at`. Publish sau khi commit; reaper 4 lượt quét (chưa publish, quá hạn chạy, worker mất, message mất khi consumer rảnh), tối đa `JOB_MAX_PUBLISHES` lần publish rồi đánh `failed` và tổng hợp run | `cp/api/reaper.go`, `cp/db/db.go`, `cp/queue/nats.go` |
| JetStream | `AckWait` 60 giây, `MaxDeliver` 5, `MaxAckPending` 256; kết nối lại vô hạn và dựng lại stream/consumer khi kết nối lại | `cp/queue/nats.go` |
| Ma trận | `Slugify` bỏ dấu tiếng Việt thay vì thay chữ có dấu bằng gạch nối (`"Gói Pro"` → `goi-pro`, trước là `g-i-pro`); từ chối shard key trùng; UNIQUE `(run_id, shard_key)`; `runs.var_overrides_json` để chạy lại đúng tham số | `cp/matrix/expander.go`, `cp/db/db.go` |
| Scheduler | Nhận suite tới hạn bằng `FOR NO KEY UPDATE SKIP LOCKED`, không còn nuốt lỗi | `cp/api/handlers.go` |

Một lỗi mới phát hiện trong lúc làm và đã sửa: khi `/complete` cập nhật dòng job hai lần trong một transaction (kết quả, rồi khoá baseline), PostgreSQL kiểm lại khoá ngoại và giữ khoá `KEY SHARE` trên dòng run; 24 lần hoàn tất đồng thời của cùng một run khi đó **deadlock** lúc nâng lên `FOR UPDATE` để tổng hợp. Cách sửa: bootstrap trước, ghi dòng job đúng một lần. Stress test 24 shard bắt được lỗi này.

### 2.2 Worker (Node + Playwright)

| Vùng | Thay đổi | Tệp |
|---|---|---|
| Proxy chặn egress | Worker chạy một forward proxy trên loopback và mở Chromium với proxy đó là đường ra duy nhất (`<-loopback>`, WebRTC chỉ qua proxy, tắt QUIC). Proxy tự phân giải, áp cùng quy tắc với `netguard` cho điều hướng, chuyển hướng và tài nguyên nhúng, rồi kết nối tới đúng địa chỉ đã kiểm | `wk/egress.ts`, `wk/browser.ts` |
| `goto` | Từ chối scheme khác `http(s)` và URL có tài khoản; phản hồi bị proxy chặn làm bước thất bại kèm lý do | `wk/executor.ts` |
| Cấu hình | Thiếu `WORKER_TOKEN`, `MINIO_ACCESS_KEY`, `MINIO_SECRET_KEY` thì không khởi động | `wk/config.ts` |
| Vòng kéo message | Mỗi ô trống kéo đúng một message (`consumer.next`), thay cho `consume()` gom vào bộ đệm | `wk/pullLoop.ts`, `wk/index.ts` |
| Vòng đời một lần giao | `/start` quyết định có chạy hay không (`skip` → ack, 404 → term). Trong lúc chạy: `msg.working()` + heartbeat lease. Mất quyền → đóng context, ack. Quá hạn (`JOB_DEADLINE_SEC`, bị chặn trên bởi giới hạn của control plane) → báo `failed` kèm `timeout`. Lỗi khác → `/release` + `nak` trễ tăng dần (2, 4, 8, 16 giây, trần 30 giây); ở lần giao cuối thì báo `failed` thay vì để job biến mất. Tắt êm: ngừng kéo, chờ `SHUTDOWN_GRACE_SEC`, rồi trả lại job còn dở | `wk/jobRunner.ts`, `wk/controlPlane.ts` |
| So ảnh | Dùng baseline do `/start` trả về (không dùng khoá cũ trong message). Không bao giờ ghi vào `baselines/`. Baseline mất hoặc không giải mã được → `failed`; lỗi storage → ném lỗi để giao lại; không chụp được ảnh → `failed` | `wk/executor.ts`, `wk/s3.ts` |
| Vùng che | Playwright tự che khi chụp (`mask`, `maskColor`, `animations: 'disabled'`, `caret: 'hide'`); mask box lưu theo toạ độ trang (cộng độ cuộn) | `wk/executor.ts`, `wk/visual.ts` |
| Kích thước | Báo cáo `width`/`height` là kích thước ảnh chụp | `wk/executor.ts` |

### 2.3 Web (Next.js)

- Ảnh dùng URL có chữ ký do API trả (`baselineUrl`, `actualUrl`, `diffUrl`, `url`); client không còn tự ghép URL từ khoá S3 (`web/lib/api.ts`, `VisualDiffViewer.tsx`, `BaselinesView.tsx`, `app/page.tsx`).
- Màn hình đăng nhập đọc `/health`: chỉ hiện nút demo khi `demoMode`, chỉ hiện tab đăng ký khi `signupEnabled`; không còn email/mật khẩu điền sẵn, không còn mật khẩu demo trong bundle (`AuthGate.tsx`).
- Thanh trạng thái hạ tầng dùng `/v1/system/status`; tab Fleet chỉ gọi audit log khi là `admin` trở lên.
- Nút duyệt chỉ hiện với job `visual_diff`; job `failed` hiện lý do không duyệt được; lỗi duyệt từ server được hiển thị thay vì bị nuốt.

### 2.4 Hạ tầng và CI

- `apps/worker/package.json` ghim `playwright` `1.66.1`, trùng lock file và tag image `v1.66.1-noble`; cả ba Dockerfile sao chép lock file và dùng `npm ci` / `go mod download` + `-mod=readonly` (bỏ `go mod tidy`); image control plane và web chạy bằng user không phải root.
- `docker-compose.yml`: ba secret bắt buộc (`${VAR:?}`), `AUTO_SEED` mặc định `false`, cổng chỉ mở trên `BIND_ADDR` (mặc định `127.0.0.1`), MinIO ghim theo digest, NATS có volume (`-sd /data`), healthcheck cho control plane, `restart: unless-stopped`, `stop_grace_period` cho worker.
- `make env` sinh `.env` với secret ngẫu nhiên (không ghi đè tệp đã có); `.env.example` viết lại, có chú thích cho từng nhóm biến.
- CI: `npm ci`; kiểm `gofmt`, `go mod tidy -diff`, `go vet`; job worker khởi động thêm NATS; job E2E dùng secret sinh tại chỗ và in log khi hỏng; job mới `docker-images` kiểm ba nơi khai báo phiên bản Playwright trùng nhau rồi `docker compose build`.

## 3. Bằng chứng kiểm chứng

Môi trường: máy không cài Go nên Go được build và test trong container `golang:1.23-alpine` (`--network host`); Postgres 16, NATS 2.10, MinIO từ `docker-compose.yml`; Chromium hệ thống 151 (`/usr/bin/chromium`); Node 22.

### 3.1 Kết quả các bộ test (lần chạy cuối)

| Bộ test | Lệnh | Kết quả |
|---|---|---|
| Go unit + integration, có đo bao phủ | `go test -tags=integration -count=1 -cover ./...` | 7/7 gói đạt; 22 unit test + 13 integration test. Bao phủ: `api` 64,5 % (trước 52,1 %), `auth` 76,2 % (trước 57,8 %), `config` 92,3 %, `junit` 91,7 %, `matrix` 90,5 % (trước 87,3 %), `netguard` 91,1 %, `webhook` 84,8 % |
| Go với race detector | `go test -race -tags=integration -count=1 ./...` | 7/7 gói đạt, không có cảnh báo data race |
| Go tĩnh | `gofmt -l`, `go vet -tags=integration ./...`, `go mod tidy -diff` | Sạch |
| Worker unit | `npm test` | 71/71 đạt (trước 4/4) |
| Worker integration | `npm run test:int` | 6/6 đạt: 5 test Chromium thật + MinIO, 1 test NATS JetStream thật |
| Worker tĩnh | `npm run typecheck`, `npm run build` | Sạch |
| Web | `npm test`, `npm run typecheck`, `next build` | 5/5 component test đạt (trước 4/4); build đạt |
| E2E toàn hệ thống | Control plane (binary build từ mã sau khi sửa) + worker + web chạy trên máy, `npm run test:e2e` | Đạt cả 3 chặng, chạy 2 lần trên cơ sở dữ liệu trống. Worker tắt êm khi nhận SIGTERM |
| Docker | `docker build` cho `apps/control-plane` và `apps/web`; `docker compose config` | Hai image build được và khởi động được; compose hợp lệ khi có `.env`, báo lỗi rõ ràng khi thiếu secret |
| CI trên GitHub | Workflow `CI` trên pull request số 1 | Lượt đầu: 3 job đạt, job worker hỏng, E2E bị bỏ qua (mục 3.3). Lượt sau khi sửa: 5/5 job đạt, gồm E2E và build ba image |

### 3.2 Kịch bản khai thác, trước và sau

Cùng một kịch bản hộp đen (12 yêu cầu HTTP mà người ngoài gửi được, không cần mã nguồn) chạy lần lượt trên binary build từ `c967799` và binary build từ mã sau khi sửa, cả hai ở chế độ demo:

| Lỗi | Thao tác | Trước (`c967799`) | Sau |
|---|---|---|---|
| SEC-09 | `GET /health` ẩn danh | 200, lộ bucket MinIO, JetStream, số worker, trạng thái Postgres | 200, không còn thông tin nội bộ |
| SEC-02 | `POST /v1/auth/register` ẩn danh | 201, vai trò `reviewer` | 403 |
| SEC-01 | Kích hoạt run với `targetOverrideUrl=file:///etc/passwd` | 202 (bằng tài khoản vừa tự đăng ký) | 403 |
| SEC-01 | Kích hoạt run với `targetOverrideUrl=http://169.254.169.254/…` | 202 | 403 |
| SEC-01 | Kích hoạt run với `varOverrides.baseUrl=http://127.0.0.1:9001` | 202 | 400 |
| SEC-01 | Số run được tạo từ ba yêu cầu trên | 3 | 0 |
| SEC-01 | `reviewer` tạo suite trỏ tới `169.254.169.254` | 403 | 403 |
| SEC-03 | `GET /v1/artifacts/<khoá baseline>` ẩn danh | 200 | 401 |
| SEC-04 | API nội bộ của worker với token mặc định in trong mã | 200 | 401 |
| SEC-04 | Đăng nhập `owner@specwatch.dev` bằng mật khẩu demo in trong mã | 200 | 401 |
| SEC-09 | `GET /v1/audit-logs` với vai trò `viewer` | 200 | 403 |
| SEC-05 | `POST /v1/webhooks/ci` với chữ ký sai | 401 | 401 |
| | **Số thao tác thành công** | **10 / 12** | **0 / 12** |

Với quyền `owner`, `targetOverrideUrl` tới `file://`, `[::1]`, `169.254.169.254`, `10.x` vẫn bị từ chối 400 (integration test). Phía worker, test Chromium thật xác nhận máy chủ "nội bộ" không nhận một yêu cầu nào dù bị gọi trực tiếp, qua chuyển hướng 302 từ trang được phép, hay qua `<img>`/`fetch` nhúng.

### 3.3 Lượt CI đầu tiên và những gì nó bắt được

Lượt CI đầu trên pull request hỏng ở job worker: cả 4 test Chromium + MinIO báo `NoSuchBucket`. Nguyên nhân có sẵn từ trước Đợt 1: job này chỉ khởi động MinIO, không có control plane, nên không ai tạo bucket. Cùng job đã hỏng trên `main` ngày 2026-12-23 với đúng lỗi này, kéo theo job E2E chưa từng chạy được trên GitHub. Trên máy tôi không thấy vì bucket đã được integration test Go tạo sẵn. Tái hiện cục bộ bằng MinIO trống rồi sửa:

| Phát hiện | Sửa | Test |
|---|---|---|
| Bộ test Chromium phụ thuộc bucket do thành phần khác tạo | `chromium.int.test.ts` tự tạo bucket trước khi chạy | Chạy trên MinIO trống: 6/6 đạt |
| Proxy egress không huỷ yêu cầu tới đích khi trình duyệt ngắt giữa chừng (job bị huỷ trên trang chậm giữ kết nối tới khi hết thời gian chờ) | `wk/egress.ts`: huỷ upstream khi phía trình duyệt đóng trước lúc trả xong | `egress.test.ts`: test mới, đỏ khi chưa sửa |
| `isObjectNotFound` coi "thiếu bucket" (cũng là 404) như "thiếu baseline", biến lỗi triển khai thành kết luận `failed` | `wk/s3.ts`: `NoSuchBucket` là lỗi storage, được giao lại | `s3.test.ts`: test mới, đỏ khi chưa sửa |

## 4. Khác biệt so với lộ trình, có chủ đích

| Lộ trình ghi | Đã làm | Lý do |
|---|---|---|
| Worker chặn bằng `context.route` | Forward proxy trên loopback | Handler của `context.route` không được gọi lại cho yêu cầu đã bị chuyển hướng, nên không chặn được trang hợp lệ trả 302 vào mạng nội bộ. Proxy thấy từng chặng |
| Bảng `job_outbox` riêng | Cột outbox ngay trên dòng `job_executions` | Mỗi job đúng một message; thêm bảng chỉ thêm một chỗ có thể lệch. Reaper đọc thẳng trạng thái job |
| `BackOff` trên consumer | `nak` có trễ tăng dần ở worker + `/release` | Trễ do worker quyết định theo loại lỗi (tắt máy: 1 giây; lỗi hạ tầng: 2–30 giây); `/release` cho phép worker khác nhận ngay |
| `AckWait` giữ 90 giây, `msg.working()` mỗi 30 giây | `AckWait` 60 giây, `working()` mỗi ≤ 20 giây | Worker chết được phát hiện sớm hơn; job dài vẫn an toàn nhờ gia hạn |
| `MaxDeliver` 3 | 5 | Ở lần giao cuối worker tự báo `failed`; thêm số lần giao để lỗi hạ tầng ngắn không làm hỏng job |
| Job CI `docker compose up --build --wait` rồi chạy E2E qua compose | Job CI `docker compose build` | Chạy E2E qua compose cần cho phép trang demo trong container và đổi cách E2E tìm dịch vụ; để lại cho bước sau (mục 5) |
| Thêm endpoint không có trong lộ trình | `POST /v1/internal/jobs/:id/release`, `GET /v1/system/status`, `POST /v1/auth/demo-login` | Cần cho trả job khi tắt êm, cho `/health` tối giản, và cho việc bỏ mật khẩu demo |

## 5. Chưa làm hoặc chưa kiểm chứng

| Hạng mục | Tình trạng |
|---|---|
| Gộp vào `main` | Chưa làm; pull request số 1 đang mở, CI xanh. Tệp `.git/index.lock` cũ (0 byte, 2026-12-24) đã được xoá theo yêu cầu trước khi commit |
| Image worker | Build được trong CI; chưa build và chạy thử trên máy cục bộ |
| Chạy E2E qua image Docker | CI chạy E2E bằng tiến trình (binary Go, `node dist`, Next standalone), không qua ba image vừa build |
| `docker compose up` toàn hệ thống | Chưa chạy trọn bộ bằng compose; E2E chạy bằng tiến trình trên máy với cùng cấu hình |
| R1-04: SIGTERM giữa job trên NATS thật; job 150 giây | Chỉ có unit test cho nhánh tắt máy và test NATS thật với job dài 2,5 × `AckWait` (rút ngắn `AckWait` còn 1 giây) |
| R1-02: "người vừa đăng ký gọi `approve-baseline` → 403" | Test khẳng định tài khoản tự đăng ký là `viewer` và bị 403 khi kích hoạt run; `approve-baseline` nằm cùng nhóm route cần `reviewer` nhưng chưa có khẳng định riêng |
| SEC-06, SEC-07 | Mới làm phần giới hạn thân yêu cầu, CORS theo danh sách, token query chỉ cho SSE. Chưa có giới hạn tần suất, xoay vòng refresh token, vé SSE dùng một lần |
| SEC-08, SEC-10 | Chưa làm (secret webhook lưu rõ, không chống phát lại; worker chạy `--no-sandbox` bằng root trong container) |
| Mật khẩu Postgres/MinIO | Compose vẫn có giá trị mặc định cho môi trường phát triển; giảm rủi ro bằng cách chỉ mở cổng trên loopback |
| BUG-08, 09 (phần còn lại), 12, 13, 15, 16, 19 (phần còn lại), 20, 21, 22 | Thuộc Đợt 2, chưa đụng tới. Sao chép S3 vẫn nằm trong transaction; thử lại vẫn áp dụng cho `visual_diff` |

## 6. Thay đổi hành vi cần biết khi cập nhật một bản đang chạy

1. **Phải có `.env`.** Control plane, worker và `docker compose` đều từ chối khởi động nếu thiếu secret. Chạy `make env` một lần.
2. **Chế độ demo phải bật rõ ràng** (`AUTO_SEED=true`; `.env.example` bật sẵn cho máy cá nhân). Mật khẩu demo cũ không còn dùng được; ba tài khoản mẫu đã có trong DB sẽ bị đặt lại mật khẩu ngẫu nhiên khi khởi động ở chế độ demo.
3. **Đăng ký đóng** trừ khi `ALLOW_SIGNUP=true`; tài khoản mới là `viewer`. Tài khoản đầu tiên tạo bằng `BOOTSTRAP_OWNER_*`.
4. **Đích nội bộ phải khai báo** trong `ALLOWED_TARGET_HOSTS`, cùng giá trị cho control plane và worker. Suite đang trỏ tới host nội bộ chưa khai báo sẽ bị từ chối khi kích hoạt (400, có nêu lý do). Trình tạo suite trên giao diện mặc định điền địa chỉ API (`http://localhost:8080`), cũng cần có trong danh sách.
5. **Shard key của dòng dữ liệu có dấu thay đổi** (`"Gói Pro"`: trước `g-i-pro`, nay `goi-pro`). Baseline cũ gắn với key cũ sẽ không được dùng nữa; lần chạy đạt đầu tiên tạo baseline mới.
6. **Ảnh chụp có thể lệch một lần** so với baseline cũ ở trang có animation hoặc con trỏ nhập liệu, vì nay chụp với animation tắt và ẩn caret. Duyệt lại một lần là xong.
7. **URL ảnh hết hạn** sau 5–10 phút (`ARTIFACT_URL_TTL_SEC`); giao diện nhận URL mới mỗi lần tải lại dữ liệu. Liên kết ảnh dán ra ngoài sẽ hết hiệu lực.
8. **Cổng chỉ mở trên `127.0.0.1`.** Muốn truy cập từ máy khác, đặt `BIND_ADDR` hoặc đặt sau reverse proxy.
9. **Job `failed` không duyệt được** (409). Trước đây giao diện cho duyệt mọi job có ảnh lệch.
10. **Schema tự nâng** khi khởi động (thêm cột, chỉ mục). Nếu DB cũ có sẵn dòng trùng `(run_id, shard_key)`, chỉ mục UNIQUE bị bỏ qua kèm cảnh báo trong log, không chặn khởi động.

## 7. Bước tiếp theo đề xuất

1. Xem lại và gộp pull request số 1 vào `main`.
2. Chạy `make env && make up` một lần trên máy để xác nhận đường compose trọn vẹn, gồm cả image worker.
3. Vào Đợt 2 theo thứ tự đã nêu ở báo cáo 04: R2-02 (migration có phiên bản) → R2-01 (baseline bất biến + con trỏ) → R2-12 (test "giết worker" trên hệ thống thật, hợp đồng message Go ↔ TypeScript).
