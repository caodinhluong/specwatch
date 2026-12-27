# SpecWatch — Báo cáo công nghệ

> **Cập nhật 2026-12-26 — đã thực hiện Đợt 1 và một phần Đợt 2.** Nội dung dưới đây mô tả mã tại commit `c967799`. Những phần đã thay đổi sau đó (chặn SSRF, secret bắt buộc, URL ảnh có chữ ký, máy trạng thái job có lease, reaper, proxy egress ở worker, so ảnh đóng khi lỗi, bootstrap baseline ở control plane, Docker/CI) được ghi trong [05-ket-qua-nang-cap-dot-1.md](05-ket-qua-nang-cap-dot-1.md). Đợt 1 đã gộp vào `main` (pull request số 1). Baseline bất biến, migration có phiên bản, vòng duyệt và cổng CI được ghi trong [06-ket-qua-nang-cap-dot-2.md](06-ket-qua-nang-cap-dot-2.md).

Phân tích tại commit `c967799`, ngày 2026-12-26. Phiên bản lấy từ manifest trong repo; cột "Đã khoá" là phiên bản trong `package-lock.json` (cũng là bản đang cài trong `node_modules` trên máy phân tích). Báo cáo không khẳng định phiên bản nào là mới nhất.

## 1. Bảng công nghệ theo tầng

### 1.1 Control plane (`apps/control-plane/go.mod`)

| Công nghệ | Phiên bản khai báo | Dùng để làm gì | Dùng ở đâu |
|---|---|---|---|
| Go | `go 1.23` | Ngôn ngữ của control plane | toàn bộ `apps/control-plane` |
| `github.com/go-chi/chi/v5` | v5.2.0 | Router HTTP, nhóm route theo middleware, `URLParam`, `middleware.Recoverer` | `internal/api/handlers.go:30-104` |
| `github.com/jackc/pgx/v5` | v5.7.2 | Driver PostgreSQL và pool `pgxpool`, transaction | `internal/db/db.go`, toàn bộ `internal/api` |
| `github.com/nats-io/nats.go` | v1.38.0 | Kết nối NATS, API `jetstream` mới (stream, consumer, publish có `MsgID`), pub/sub Core | `internal/queue/nats.go` |
| `github.com/minio/minio-go/v7` | v7.0.84 | `BucketExists`, `MakeBucket`, `PutObject`, `GetObject`, `CopyObject` | `internal/storage/minio.go` |
| `golang.org/x/crypto` | v0.31.0 | Chỉ dùng `scrypt` | `internal/auth/auth.go:50`, `:70` |
| `github.com/google/uuid` | v1.6.0 | Kiểm tra tham số đường dẫn là UUID; lấy 6 ký tự cho hậu tố slug | `internal/api/*.go`, `suites_runs.go:144` |
| Thư viện chuẩn | — | `crypto/hmac`, `crypto/sha256` (JWT, chữ ký webhook), `encoding/xml` (JUnit), `net/http`, `html` (thoát ký tự trang demo) | `auth`, `matrix`, `junit`, `webhook`, `demo` |

Phụ thuộc gián tiếp đáng kể: `klauspost/compress`, `goccy/go-json`, `minio/md5-simd`, `rs/xid` (kéo theo bởi `minio-go`); `nats-io/nkeys`, `nats-io/nuid`; `jackc/puddle/v2`.

### 1.2 Worker (`apps/worker/package.json`)

| Công nghệ | Khai báo | Đã khoá | Dùng để làm gì | Dùng ở đâu |
|---|---|---|---|---|
| Node.js | 22 (theo CI và image web) | máy phân tích: v22.23.2 | Runtime | — |
| TypeScript | `^5.7.2` | 5.9.3 | Ngôn ngữ; `strict`, `noUncheckedIndexedAccess`, ESM | `tsconfig.json` |
| `playwright` | `^1.50.0` | 1.66.1 | Khởi chạy Chromium, context cô lập, locator, chụp toàn trang | `src/index.ts:71`, `src/executor.ts` |
| `nats` | `^2.29.2` | 2.29.3 | Client JetStream: `consumers.get`, `consume`, `ack`/`nak`/`term` | `src/index.ts:47-150` |
| `pixelmatch` | `^6.0.0` | 6.0.0 | So điểm ảnh, sinh ảnh nhiệt | `src/visual.ts:89-101` |
| `pngjs` | `^7.0.0` | 7.0.0 | Giải mã và mã hoá PNG, `bitblt` để căn khung | `src/visual.ts`, `src/executor.ts:418` |
| `@aws-sdk/client-s3` | `^3.726.0` | 3.1195.0 | `PutObjectCommand`, `GetObjectCommand` tới MinIO với `forcePathStyle` | `src/s3.ts` |
| `vitest` | `^2.1.8` | 2.1.9 | Unit test và integration test | `tests/*.test.ts` |
| `tsx` | `^4.19.2` | 4.23.16 | Chạy `dev` và kịch bản E2E | script `dev`, `test:e2e` |
| `@types/node`, `@types/pngjs` | `^22.10.2`, `^6.0.5` | 22.20.8, 6.0.5 | Kiểu | — |

`pixelmatch` không có kiểu đi kèm nên dự án tự khai báo trong `src/pixelmatch.d.ts`.

### 1.3 Web (`apps/web/package.json`)

| Công nghệ | Khai báo | Đã khoá | Dùng để làm gì | Dùng ở đâu |
|---|---|---|---|---|
| `next` | `^15.1.7` | 15.5.31 | App Router, build `standalone` | `next.config.ts`, `src/app` |
| `react`, `react-dom` | `^19.0.0` | 19.3.1 | Giao diện | toàn bộ `src` |
| `lucide-react` | `^0.469.0` | 0.469.0 | Biểu tượng | mọi component |
| `tailwindcss`, `@tailwindcss/postcss` | `^4.0.0` | 4.3.5 | CSS tiện ích; cấu hình chỉ gồm `@import "tailwindcss"` | `src/app/globals.css`, `postcss.config.mjs` |
| `postcss` | `^8.4.49` | 8.5.35 | Nền cho plugin Tailwind | — |
| `typescript` | `^5.7.2` | 5.9.3 | `strict`, bí danh `@/*` | `tsconfig.json` |
| `vitest` | `^2.1.9` | 2.1.9 | Component test | `tests/components.test.tsx` |
| `@testing-library/react`, `@testing-library/jest-dom` | `^16.3.3`, `^6.9.1` | 16.3.3, 6.9.1 | Render và matcher DOM | như trên |
| `happy-dom` | `^21.0.4` | 21.0.4 | Môi trường DOM cho test | `vitest.config.ts:14` |

### 1.4 Hạ tầng và công cụ

| Công nghệ | Phiên bản / tag | Vai trò | Nơi khai báo |
|---|---|---|---|
| PostgreSQL | image `postgres:16-alpine` | Lưu trạng thái | `docker-compose.yml:3` |
| NATS | image `nats:2.10-alpine`, cờ `-js -m 8222` | Hàng đợi job và pub/sub sự kiện | `docker-compose.yml:20-22` |
| MinIO | image `coollabsio/minio:latest` (không cố định phiên bản, không phải image `minio/minio`) | Lưu ảnh | `docker-compose.yml:33` |
| Image build Go | `golang:1.23-alpine` → chạy trên `alpine:3.21` | Đóng gói control plane | `apps/control-plane/Dockerfile` |
| Image worker | `mcr.microsoft.com/playwright:v1.50.0-noble` | Chromium và phụ thuộc hệ thống | `apps/worker/Dockerfile:1` |
| Image web | `node:22-alpine` (hai giai đoạn) | Build và chạy `server.js` standalone | `apps/web/Dockerfile` |
| GitHub Actions | `actions/checkout@v4`, `actions/setup-go@v5` (Go 1.23), `actions/setup-node@v4` (Node 22) | CI | `.github/workflows/ci.yml` |
| Make | — | Lệnh tắt cho hạ tầng và test | `Makefile` |

## 2. Đánh giá cách dùng từng công nghệ cốt lõi

### 2.1 chi

- **Dùng:** `Route`, `Group`, `Use` để xếp lớp quyền theo nhóm route; `Recoverer`.
- **Đúng cách:** cấu trúc nhóm lồng nhau theo vai trò là cách dùng chuẩn và dễ đọc (`handlers.go:59-100`).
- **Chưa dùng:** `middleware.Logger`, `RequestID`, `Timeout`, `Throttle`, `RealIP` — đều có sẵn trong chi; không có `http.MaxBytesReader`.
- **Thay thế:** `net/http` thuần với `ServeMux` có mẫu method và tham số đường dẫn (có từ Go 1.22) đủ cho số route này; giữ chi cũng hợp lý.

### 2.2 pgx / PostgreSQL

- **Dùng:** `pgxpool` với cấu hình mặc định, `Begin`/`Commit`/`Rollback` trì hoãn, `QueryRow().Scan`, JSONB qua ép kiểu `$n::jsonb` từ chuỗi, `ON CONFLICT`, `FOR UPDATE`, `pg_advisory_xact_lock`, `COUNT(*) FILTER`, `PERCENTILE_CONT ... WITHIN GROUP`, `RETURNING`.
- **Đúng cách:** tham số hoá toàn bộ; mẫu `defer tx.Rollback` đúng; dùng `FILTER` gọn.
- **Chưa đúng:**
  - Không nơi nào kiểm tra `rows.Err()` sau vòng `rows.Next()`; lỗi giữa chừng cho kết quả thiếu mà không báo.
  - So sánh lỗi bằng `err == pgx.ErrNoRows` thay vì `errors.Is`.
  - Nhận biết trùng khoá bằng cách dò chuỗi `"duplicate"`/`"unique"` trong thông điệp (`handlers.go:229`) thay vì kiểm tra mã `23505` của `pgconn.PgError`.
  - Trong `triggerRunForSuite`, `defer bRows.Close()` giữ một kết nối của pool mở tới hết hàm trong khi hàm mở tiếp một transaction (`suites_runs.go:456-476`); vòng `Next()` chạy tới hết nên kết nối đã được trả, nhưng cách viết này dễ gây cạn pool khi sửa đổi.
  - Chèn N job bằng N câu `INSERT` tuần tự trong tx (`suites_runs.go:499-513`) thay vì `pgx.Batch` hoặc `CopyFrom`.
  - Lời gọi mạng tới S3 nằm trong transaction đang giữ khoá (`jobs_baselines.go:312-317`).
  - Không dùng CHECK, enum, khoá ngoại cho các cột tham chiếu job.
- **Thay thế cho lớp truy vấn:** `sqlc` sinh mã từ SQL sẽ loại bỏ ba chỗ lặp lại danh sách 16 cột của `suites` và ba chỗ lặp danh sách 17 cột của `runs`.

### 2.3 NATS JetStream

- **Dùng ở control plane:** gói `jetstream` mới của `nats.go`, `CreateOrUpdateStream`, `CreateOrUpdateConsumer`, `Publish` kèm `WithMsgID`. Idiomatic.
- **Dùng ở worker:** `consumer.consume()` làm nguồn cho vòng `for await`, tự giới hạn song song bằng `Promise.race`.
- **Chưa đúng:**
  - `consume()` là API đẩy liên tục vào bộ đệm; dùng nó cho công việc dài cần giới hạn song song là sai công cụ. Cách đúng là kéo theo nhu cầu (`consumer.fetch({max_messages: số ô trống})` hoặc `consumer.next()`), và đặt `MaxAckPending` trên consumer.
  - Không gọi `msg.working()` định kỳ cho job dài; không đặt `BackOff`; không xử lý advisory hết lượt giao.
  - Control plane đặt `MaxReconnects(10)` — hữu hạn — trong khi worker đặt vô hạn.
  - Không có test nào đi qua đường publish → consume → ack.
- **Thay thế:** với quy mô demo, hàng đợi trên Postgres (`FOR UPDATE SKIP LOCKED` + cột `locked_until`) bỏ được hạ tầng NATS và vấn đề ghi kép; nếu giữ NATS thì cần outbox. NATS Core cho SSE có thể thay bằng `LISTEN/NOTIFY` của Postgres.

### 2.4 Playwright

- **Dùng:** một tiến trình Chromium cho mỗi worker, `browser.newContext` cho mỗi lần thử, `page.locator(...).first()`, `page.screenshot({fullPage: true})`, sự kiện `console`/`pageerror`/`response`, `page.evaluate` để lấy Navigation Timing.
- **Đúng cách:** context mới cho mỗi lần thử cho cô lập cookie và storage; đóng context trong `finally`.
- **Chưa đúng / chưa tận dụng:**
  - `waitUntil: 'networkidle'` (`executor.ts:151`) là chế độ tài liệu Playwright khuyên tránh cho kiểm thử; trang có kết nối dài sẽ hết hạn.
  - `locator.isVisible()` trả kết quả ngay, không chờ (`:254`); `getAttribute` và `count` không đặt thời hạn riêng.
  - Không dùng các tuỳ chọn sẵn có của `page.screenshot`: `mask` (che vùng ngay lúc chụp, đúng toạ độ trang), `animations: 'disabled'`, `caret: 'hide'`, `scale`.
  - Không dùng `expect(...).toHaveScreenshot` hay web-first assertion; DSL tự viết lại một tập con.
  - `--no-sandbox` cho trang không tin cậy; không chặn điều hướng theo scheme hay địa chỉ (có thể làm bằng `context.route`).
  - Không ghi trace hay video khi hỏng.
- **Thay thế:** giữ Playwright; cân nhắc `@playwright/test` làm runner để có sẵn thử lại, trace, so ảnh, sau đó SpecWatch chỉ còn lo điều phối và vòng duyệt.

### 2.5 pixelmatch + pngjs

- **Dùng:** `threshold: 0.12`, `includeAA: false`, `diffColor` hồng, `alpha: 0.15`; `PNG.sync.read/write`, `PNG.bitblt`.
- **Đúng cách:** gọi đúng chữ ký; tự căn khung vì `pixelmatch` yêu cầu hai ảnh cùng kích thước.
- **Hạn chế:** giải mã đồng bộ chặn vòng lặp sự kiện của worker (ảnh toàn trang vài megapixel mất hàng trăm mili giây, trong lúc đó heartbeat và các job khác đứng); ngưỡng màu cố định; phần đệm trong suốt bị `pixelmatch` trộn với trắng.
- **Thay thế / bổ sung:** `odiff` (nhanh hơn, có sẵn vùng bỏ qua), SSIM cho so sánh cảm nhận, hoặc so theo cụm điểm ảnh liền kề thay vì tỉ lệ toàn trang.

### 2.6 AWS SDK S3 và minio-go

- Worker dùng AWS SDK v3, control plane dùng `minio-go` — hai client cho cùng một bucket. Cả hai đọc toàn bộ đối tượng vào bộ nhớ (`s3.ts:47`, `minio.go:63`) thay vì truyền luồng.
- Không dùng URL ký sẵn (presigned URL): control plane làm proxy công khai cho mọi ảnh. URL ký sẵn có thời hạn sẽ vừa bỏ được proxy vừa giải quyết việc ảnh công khai.
- Không đặt `ContentType` kiểm soát phía đọc; không dùng `If-Match`/ETag để phát hiện ghi đè đồng thời lên khoá baseline.

### 2.7 Next.js 15 / React 19 / Tailwind 4

- **Dùng thực tế:** một trang client duy nhất, `fetch` từ trình duyệt, `EventSource`. Tính năng riêng của Next.js được dùng: bố cục gốc với `metadata`, build `standalone`, bí danh đường dẫn.
- **Không dùng:** server component, route handler, middleware, `next/image`, `next/font`, định tuyến theo thư mục. Khoá `images.unoptimized` trong `next.config.ts` không có tác dụng vì không có `next/image`.
- **Đánh giá:** Next.js ở đây chỉ đóng vai trò công cụ build cho một SPA. Vite + React sẽ nhẹ hơn; hoặc ngược lại, tận dụng Next.js thật sự (route theo `/runs/[id]`, route handler làm BFF giữ token trong cookie `httpOnly` và ký URL ảnh) sẽ giải quyết luôn hai vấn đề bảo mật ở frontend.
- **React:** không có thư viện dữ liệu; effect phụ thuộc `selectedRunId` làm `EventSource` bị tạo lại; dùng chỉ số mảng làm `key` cho danh sách sửa được trong trình tạo suite (`SuiteBuilderModal.tsx:303`, `:373`).
- **Tailwind 4:** cấu hình tối thiểu, dùng đúng kiểu v4 (`@import "tailwindcss"`, plugin PostCSS riêng). Màu ghi cứng dạng `bg-[#070b14]` lặp ở nhiều nơi thay vì biến chủ đề.

### 2.8 Mật mã tự viết

- JWT HS256 và scrypt hiện thực đúng ở mức cơ bản (so sánh hằng thời gian, salt ngẫu nhiên, kiểm `type` và `exp`). Chuỗi băm không lưu tham số `N`, `r`, `p` nên sau này tăng chi phí sẽ không phân biệt được băm cũ và mới.
- Thay thế: `golang-jwt/jwt/v5` cho JWT; `argon2id` (cùng nằm trong `x/crypto`) cho mật khẩu.

## 3. Phụ thuộc và mã thừa; thứ README nêu nhưng không có

### 3.1 Khai báo nhưng không dùng / mã chết

| Mục | Hiện trạng | Dẫn chứng |
|---|---|---|
| Phụ thuộc trong manifest | Mọi phụ thuộc trực tiếp của ba ứng dụng đều được import ít nhất một lần | — |
| `storage.Store.PutBytes` | Chỉ được gọi trong integration test | `internal/storage/minio.go:40-50` |
| `auth.IsValidRole` | Chỉ được gọi trong unit test | `internal/auth/auth.go:36-39` |
| `api.Server.HTTPClient` | Không nơi nào gán; luôn `nil`, `webhook.Deliver` tự tạo client mặc định | `handlers.go:27`, `webhook.go:119-121` |
| `junit.RunSummary.Status`, `.TotalJobs`, `.FailedJobs` | Được truyền vào nhưng `BuildXML` không đọc | `internal/junit/junit.go:9-16`, `:63-125` |
| `JobMessage.rowName`, `rowVars` | Control plane gửi, worker khai báo kiểu nhưng không dùng (các bước đã được nội suy sẵn) | `wk/executor.ts:19-20` |
| `VisualDiffResult.maskedPixels` | Được tính nhưng không đưa vào báo cáo job | `wk/visual.ts:113`, `wk/executor.ts:433-438` |
| `metrics.slowRequestsCount` | Được thu và lưu, giao diện không hiển thị | `wk/executor.ts:393` |
| Sự kiện `specwatch.run_passed` | Chỉ có trong chú thích; không bao giờ được gửi | `internal/webhook/webhook.go:23` |
| Sự kiện SSE `worker.heartbeat` | Được publish mỗi 10 giây cho mỗi worker; giao diện không nghe | `ops_webhooks.go:51-54`, `web/app/page.tsx:162` |
| `images.unoptimized` | Không có `next/image` | `apps/web/next.config.ts:5-7` |
| Extension `pgcrypto` | `gen_random_uuid()` không cần extension trên PostgreSQL 16 | `internal/db/db.go:28` |
| `WORKER_ID=worker-1` trong `.env.example` | `docker-compose.yml` không truyền biến này vào worker | `.env.example:32` |
| `AUTO_SEED` trong `.env.example` | `docker-compose.yml` ghi cứng `"true"`, giá trị trong `.env` không có tác dụng | `docker-compose.yml:75` |

### 3.2 README nêu nhưng không có trong manifest hoặc mã

| README nêu | Thực tế |
|---|---|
| "Cron Scheduler" | Không có thư viện hay cú pháp cron; chỉ là chu kỳ phút (`handlers.go:410-414`) |
| "Web Vitals telemetry" | Không dùng thư viện `web-vitals`, không đo LCP/CLS/INP; chỉ là Navigation Timing |
| "MinIO S3 Versioned Baselines" | Không bật versioning của bucket; phiên bản là quy ước tên khoá |
| "ADR-01 through ADR-09" | `docs/architecture.md` có 8 ADR |
| "5-Layer CI Pipeline" | Workflow có 4 job; "tầng 4" là một hàm test trong job Go |
| `GET /v1/webhooks/deliveries` | Route thật: `GET /v1/suites/{id}/webhooks/deliveries` |
| `scrypt (N=32768...)` trong ADR-07 | Mã dùng `16384` |
| "20s heartbeat keep-alives" trong ADR-02 | Mã dùng 15 giây |

## 4. Chiến lược kiểm thử

### 4.1 Các tầng và số test đếm được

| Tầng (theo README) | File | Số hàm test | Cần gì để chạy | Kết quả ngày 2026-12-26 |
|---|---|---|---|---|
| 1 — Unit Go | `internal/auth/auth_test.go` | 3 | Go | Không chạy được: máy không có Go |
| | `internal/matrix/expander_test.go` | 4 | Go | Không chạy được |
| | `internal/junit/junit_test.go` | 1 | Go | Không chạy được |
| | `internal/webhook/webhook_test.go` | 1 | Go | Không chạy được |
| 1 — Unit worker | `apps/worker/tests/visual.test.ts` | 4 | Node | **ĐẠT 4/4** |
| 2 — Component web | `apps/web/tests/components.test.tsx` | 4 | Node | **ĐẠT 4/4** |
| 3 — Integration Go | `internal/api/integration_test.go` (tag `integration`) | 2 | Go, Postgres, NATS, MinIO | Không chạy |
| 3b — Integration worker | `apps/worker/tests/chromium.int.test.ts` | 1 (bỏ qua khi thiếu `RUN_INTEGRATION=true`) | Chromium, MinIO | Không chạy: cần MinIO |
| 4 — Stress | cùng file integration Go, hàm `TestStress24ParallelShardsAnd10ConcurrentBaselineApprovals` | 1 | như tầng 3 | Không chạy |
| 5 — E2E | `apps/worker/tests/specwatch.e2e.ts` | 1 kịch bản tuần tự, 3 chặng in ra console | Toàn hệ thống đang chạy | Không chạy |

Tổng: 22 hàm/kịch bản test (9 unit Go, 3 integration Go, 4 unit worker, 1 integration worker, 1 E2E, 4 component). Con số "9 Go unit tests", "4 Worker unit tests", "4/4 Component Tests" trong README khớp với số đếm; hai con số sau đã được chạy lại và đạt. Các tỉ lệ bao phủ README nêu (`junit 91.7%`, `matrix 87.3%`, `webhook 84.8%`) chưa kiểm chứng được. Không có ngưỡng bao phủ nào được cấu hình hay bắt buộc trong CI.

### 4.2 Lệnh đã chạy thật

| Lệnh | Thư mục | Kết quả |
|---|---|---|
| `npm run typecheck` | `apps/worker` | Thoát 0 |
| `npm test` | `apps/worker` | 1 file, 4 test đạt |
| `npm run build` | `apps/worker` | Thoát 0 |
| `npm run typecheck` | `apps/web` | Thoát 0 |
| `npm test` | `apps/web` | 1 file, 4 test đạt |
| `NEXT_TELEMETRY_DISABLED=1 npm run build` | `apps/web` | Thoát 0; 2 route tĩnh (`/`, `/_not-found`), JS tải lần đầu của `/` là 121 kB |
| `go version` | — | `command not found` |
| Kịch bản kiểm chứng tự viết (ngoài repo) dùng `apps/worker/dist` với Chromium tại `/usr/bin/chromium`, máy chủ HTTP cục bộ và storage giả trong RAM | — | Chạy xong, 8 kiểm tra; kết quả dùng làm bằng chứng trong báo cáo 01 và 04 |

Sau khi chạy, `git status --short` không hiện thay đổi nào ngoài `docs/bao-cao/` (các thư mục `dist`, `.next`, `*.tsbuildinfo` đã nằm trong `.gitignore`).

### 4.3 Cái được phủ

- Mở rộng ma trận 2×2, khoá shard, nội suy, thiếu biến, action lạ, làm sạch selector.
- Băm và kiểm mật khẩu; ký và kiểm JWT (sai loại, hết hạn, sai khoá, bị sửa); bảng `HasRole` 4×4; middleware token worker.
- JUnit: số test, số lỗi, loại lỗi, ghi chú flaky, XML đọc lại được.
- Webhook: ba định dạng, chữ ký, mã không 2xx.
- So ảnh: giống hệt, khối dịch chuyển, khác chiều cao (nền tối), che vùng.
- Integration Go (khi có hạ tầng): 401/403 theo vai trò, vòng đời suite, SSE nhận `connected` và `job.completed`, bootstrap, webhook Slack có chữ ký, duyệt hàng loạt, hoàn tác đúng byte trên S3, chạy lại chỉ shard hỏng, huỷ, JUnit, analytics; 24 lần `/complete` đồng thời; 10 lần duyệt đồng thời.
- Component: đăng nhập một chạm, chuyển chế độ xem ảnh, nút duyệt bị khoá với `viewer`, tạo suite, hoàn tác.

### 4.4 Cái không được phủ

| Vùng | Chi tiết |
|---|---|
| Đường đi của message | Integration test Go **tự đóng vai worker** bằng cách gọi thẳng `/complete`; không test nào tiêu thụ từ JetStream. `apps/worker/src/index.ts` (vòng tiêu thụ, ack/nak/term, heartbeat, tắt) không có test. Message do integration test publish nằm lại trong stream tới 24 giờ |
| Giao lại và trùng lặp | Không có test cho worker chết giữa chừng, `/complete` hai lần, `/start` sau khi đã xong, `/complete` sau khi huỷ |
| So ảnh | Không có test cho nền trắng khi khác kích thước, trang đã cuộn, ngưỡng biên (`=` ngưỡng), baseline hỏng hoặc không tải được, nhiều bước `screenshot` |
| Bảo mật | Không có test cho URL `file://` hay địa chỉ nội bộ, đăng ký cấp vai trò gì, endpoint ảnh không xác thực, token trong URL |
| Nghiệp vụ duyệt | Không test duyệt job `failed`/job cũ; stress test còn **dựa vào** việc duyệt lặp một job `passed` tạo ra 10 phiên bản |
| Scheduler | Không có test |
| Handler auth | `register`, `refresh` không có test |
| Frontend | `page.tsx`, `AnalyticsView`, `FleetWebhooksView`, `CiSnippetModal`, lớp `req` (làm mới token), luồng SSE không có test; component test thay toàn bộ API bằng mock |
| Hợp đồng Go ↔ TypeScript | `JobMessage` và báo cáo job khai báo hai nơi, không có test hợp đồng |
| Docker | Không test hay build nào chạy qua `Dockerfile` |

Nhận xét về chất lượng test hiện có: integration test Go nhét một chuỗi dài hành động vào một hàm (`TestIntegrationFullPipeline...` dài khoảng 275 dòng), dùng `time.Sleep(350ms)` để chờ webhook bất đồng bộ (`integration_test.go:404`), và dùng chung DB thật không dọn giữa các lần chạy ngoài việc xoá suite. E2E dùng `waitForTimeout(800)` sau khi bấm duyệt (`specwatch.e2e.ts:92`).

## 5. Build và CI/CD

### 5.1 Workflow `.github/workflows/ci.yml`

Kích hoạt: `push` vào `main` và mọi `pull_request`. Bốn job; ba job đầu chạy song song, job thứ tư chờ cả ba.

**Job `control-plane-go`**

| Bước | Nội dung | Nhận xét |
|---|---|---|
| 1 | checkout, cài Go 1.23 | — |
| 2 | `docker compose up -d --wait postgres nats minio` | Dùng đúng compose của dự án |
| 3 | `go test -v -race -tags=integration -cover ./...` rồi `go build` | Chạy cả unit lẫn integration với trình phát hiện đua; in tỉ lệ bao phủ nhưng không đặt ngưỡng; không có `go vet`, `gofmt`, `staticcheck`/`golangci-lint`, `govulncheck` |
| 4 | `docker compose down -v` (luôn chạy) | — |

**Job `worker-ts`**

| Bước | Nội dung | Nhận xét |
|---|---|---|
| 1 | checkout, cài Node 22 | Không bật cache npm |
| 2 | `npm install`, `npx playwright install --with-deps chromium` | `npm install` có thể sửa lock file thay vì thất bại như `npm ci` |
| 3 | `typecheck`, `build`, `npm test` | — |
| 4 | Bật MinIO, `npm run test:int` | Chromium thật + MinIO thật |
| 5 | Dọn | — |

**Job `web-nextjs`:** `npm install` → `npm test` → `typecheck` → `next build`. Không có ESLint (repo không có cấu hình ESLint hay Prettier nào).

**Job `fullstack-e2e`:** build binary Go, worker, web; bật hạ tầng; chạy ba tiến trình trực tiếp trên runner; chạy kịch bản E2E. Nhận xét:

- Vòng chờ `for i in $(seq 1 30); do curl ... && break; sleep 0.5; done` không làm bước thất bại nếu dịch vụ không lên sau 15 giây.
- Log của ba tiến trình ghi vào `/tmp/*.log` nhưng không được tải lên làm artifact khi hỏng.
- Toàn hệ thống chạy **không qua Docker**: ba `Dockerfile` và phần `control-plane`/`worker`/`web` của `docker-compose.yml` không được CI kiểm chứng, dù đó là đường chạy README hướng dẫn.

Không có bước phát hành: không build và đẩy image, không gắn tag phiên bản, không triển khai. Không thể xác nhận workflow đã từng chạy trên GitHub vì phân tích không gọi mạng.

### 5.2 Biến môi trường

| Biến | Thành phần đọc | Mặc định trong mã | Có trong `.env.example` | Ghi chú |
|---|---|---|:-:|---|
| `PORT` | control plane | `8080` | Không | compose đặt `8080` |
| `DATABASE_URL` | control plane | `postgres://specwatch:specwatch_dev@localhost:5434/specwatch?sslmode=disable` | Có | compose tự ghép từ `POSTGRES_*` |
| `NATS_URL` | control plane, worker | `nats://localhost:4222` | Có | — |
| `MINIO_ENDPOINT` | control plane (dạng `host:port`), worker (dạng URL đầy đủ) | `localhost:9000` / `http://localhost:9000` | Có (dạng `host:port`) | Hai định dạng khác nhau cho cùng một tên biến |
| `MINIO_ACCESS_KEY`, `MINIO_SECRET_KEY`, `MINIO_BUCKET` | control plane, worker | `specwatch`, `specwatch_secret`, `specwatch-artifacts` | Có | — |
| `MINIO_USE_SSL` | control plane | `false` | Có | Worker không đọc; suy từ scheme của endpoint |
| `INTERNAL_BASE_URL` | control plane | `http://localhost:8080` | Không | URL gốc của suite mẫu khi seed |
| `WEBHOOK_HMAC_SECRET` | control plane | `specwatch-dev-hmac-secret` | Có | Secret cho webhook CI |
| `JWT_SECRET` | control plane | `specwatch-dev-jwt-secret-change-me` | Có | — |
| `JWT_EXPIRES_IN_SEC` | control plane | `86400` | Không | — |
| `REFRESH_EXPIRES_IN_SEC` | control plane | `604800` | Không | — |
| `WORKER_TOKEN` | control plane, worker | `specwatch-dev-worker-token` | Có | — |
| `SCHEDULER_TICK_SEC` | control plane | `30` | Không | — |
| `AUTO_SEED` | control plane | `true` | Có | compose ghi cứng `true` |
| `CONTROL_PLANE_URL` | worker | `http://localhost:8080` | Có | — |
| `WORKER_ID` | worker | `worker-<hostname>-<pid>` | Có | compose không truyền |
| `WORKER_CONCURRENCY` | worker | `2` | Có | — |
| `CHROMIUM_EXECUTABLE_PATH` | worker, test | không đặt | Không | — |
| `NEXT_PUBLIC_API_URL` | web (lúc build) | `http://localhost:8080` | Gián tiếp qua `PUBLIC_API_URL` | Nhúng vào bundle |
| `POSTGRES_USER`, `POSTGRES_PASSWORD`, `POSTGRES_DB`, `*_PORT` | compose | xem `.env.example` | Có | — |
| `RUN_INTEGRATION` | test worker | — | Không | Bật integration test |
| `E2E_API_URL`, `E2E_WEB_URL` | E2E | `http://localhost:8080`, `http://localhost:3000` | Không | — |
| `TEST_DATABASE_URL`, `TEST_NATS_URL`, `TEST_MINIO_ENDPOINT` | integration test Go | — | Không | Ghi đè cấu hình khi test |

Hàm `getEnvInt` bỏ qua giá trị `≤ 0` (`internal/config/config.go:55-62`), nên không thể tắt scheduler bằng cách đặt `SCHEDULER_TICK_SEC=0`.

### 5.3 Cách chạy cục bộ

| Mục tiêu | Lệnh | Điều kiện |
|---|---|---|
| Toàn hệ thống | `cp .env.example .env && docker compose up --build --scale worker=2` | Docker; chưa được kiểm chứng trong lần phân tích này — xem cảnh báo về image worker ở báo cáo 02, mục 8.1 |
| Chỉ hạ tầng | `make infra-up` | Docker |
| Unit test Go | `make test-go` (chạy trong container `golang:1.23-alpine`) hoặc `go test ./...` trong `apps/control-plane` | Docker hoặc Go 1.23 |
| Integration Go | `make test-go-int` | Docker |
| Unit worker | `make test-worker` | `npm install` trong `apps/worker` |
| Integration worker | `make test-worker-int` | MinIO + Chromium |
| Component web | `make test-web` | `npm install` trong `apps/web` |
| E2E | `make test-e2e` | Toàn hệ thống đang chạy sẵn; Makefile không tự bật |
| Build web | `make build-web` | — |

Chạy từng thành phần không qua Docker (theo cách CI làm): chạy binary Go với các biến ở mục 5.2, `node apps/worker/dist/index.js`, `node apps/web/.next/standalone/server.js` sau khi sao chép `.next/static`.
