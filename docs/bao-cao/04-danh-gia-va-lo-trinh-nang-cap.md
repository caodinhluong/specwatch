# SpecWatch — Đánh giá và lộ trình nâng cấp

> **Cập nhật 2026-12-26 — đã thực hiện Đợt 1.** Danh sách lỗi dưới đây giữ nguyên như lúc phân tích commit `c967799` để đối chiếu. Trạng thái sau khi sửa:
>
> - **Đã sửa và có test:** SEC-01, SEC-02, SEC-03, SEC-04, SEC-05, SEC-09; BUG-01, BUG-02, BUG-03, BUG-04, BUG-05, BUG-06, BUG-07, BUG-10, BUG-11, BUG-14, BUG-17, BUG-18, BUG-23; DEBT-06, DEBT-09, DEBT-12.
> - **Sửa một phần:** SEC-06, SEC-07 (giới hạn thân yêu cầu, CORS theo danh sách, token query chỉ cho SSE); BUG-09 (chỉ job `visual_diff`/`passed` được duyệt); BUG-19 (scheduler nhận suite bằng `SKIP LOCKED`, không nuốt lỗi); BUG-08 (hoàn tác đã có khoá; sao chép S3 vẫn trong transaction).
> - **Chưa làm (phần còn lại của Đợt 2 trở đi):** SEC-10; BUG-12, BUG-15, BUG-16, BUG-20, BUG-22; các mục DEBT còn lại.
>
> - **Đã xong ở Đợt 2 (R2-01, R2-02, R2-03, R2-06):** BUG-08, BUG-09, BUG-13, BUG-21; DEBT-01, DEBT-02; SEC-08 phần token theo suite và chống phát lại (secret webhook gửi đi vẫn lưu rõ). Xem [06-ket-qua-nang-cap-dot-2.md](06-ket-qua-nang-cap-dot-2.md).
> - **Đã xong R2-08:** SEC-06, SEC-07. Xem [07-ket-qua-tai-khoan-va-phien.md](07-ket-qua-tai-khoan-va-phien.md).
> - **R2-07, xong phần giám sát:** DEBT-05. Phần tách tầng (DEBT-03) chưa làm. Xem [08-ket-qua-giam-sat.md](08-ket-qua-giam-sat.md).
> - **Đã xong về so ảnh:** BUG-12, BUG-16, BUG-22; BUG-20 trừ việc hiển thị `webhookSecret`. Xem [09-ket-qua-so-anh.md](09-ket-qua-so-anh.md).
>
> Chi tiết thay đổi, bằng chứng trước/sau, khác biệt so với lộ trình và phần chưa kiểm chứng: [05-ket-qua-nang-cap-dot-1.md](05-ket-qua-nang-cap-dot-1.md). Mục 5 "Giới hạn của lần phân tích này" phản ánh thời điểm phân tích; nay Go test, integration test, E2E và build image control plane/web đều đã chạy được qua Docker.

Phân tích tại commit `c967799`, ngày 2026-12-26. Tiền tố viết tắt: `cp/` = `apps/control-plane/internal/`, `wk/` = `apps/worker/src/`, `web/` = `apps/web/src/`.

Cách đọc mức độ tin cậy của từng phát hiện:

- **Đã chạy thử** — tái hiện được bằng kịch bản kiểm chứng chạy trực tiếp mã đã build của worker (`apps/worker/dist`) với Chromium cục bộ, máy chủ HTTP cục bộ và storage giả trong RAM; ký hiệu T1–T8.
- **Đọc mã** — kết luận từ việc đọc mã, đường đi rõ ràng, chưa chạy vì cần Postgres/NATS/MinIO.
- **Cần kiểm chứng** — có cơ sở từ mã nhưng phụ thuộc hành vi của hệ thống bên ngoài chưa quan sát được.

## 1. Đối chiếu tuyên bố trong README và `docs/architecture.md` với mã

| # | Tuyên bố | Kết luận | Bằng chứng |
|---|---|---|---|
| 1 | Ba thành phần: control plane Go, worker Node + Playwright, dashboard Next.js | ĐÚNG | `apps/control-plane/go.mod`, `apps/worker/package.json`, `apps/web/package.json` |
| 2 | 15 action trong DSL | ĐÚNG | `cp/matrix/expander.go:20-36`; worker hiện thực đủ 15 nhánh trong `wk/executor.ts:148-359` |
| 3 | Mở rộng ma trận dòng × viewport, nội suy `{{var}}` nghiêm ngặt | ĐÚNG | `expander.go:113-195`; test `expander_test.go:5-48` |
| 4 | JetStream: `WorkQueuePolicy`, `AckExplicit`, `AckWait` 90 giây, `MaxDeliver` 3, khử trùng 2 phút | ĐÚNG | `cp/queue/nats.go:67-86`, `:100` |
| 5 | "Job không bị mất khi worker sập" | ĐÚNG MỘT PHẦN | Message được giao lại tối đa 3 lần; sau đó job kẹt vĩnh viễn, không có tiến trình dọn (BUG-04). Job dài hơn 90 giây bị chạy trùng (BUG-01) |
| 6 | "Phân phối công bằng giữa các worker" | ĐÚNG MỘT PHẦN | Pull consumer dùng chung là đúng; nhưng `consume()` gom message vào bộ đệm của từng worker không giới hạn (BUG-02) |
| 7 | Tổng hợp run an toàn tương tranh bằng `SELECT ... FOR UPDATE` | ĐÚNG | `cp/api/jobs_baselines.go:93-150`; có stress test 24 lần hoàn tất đồng thời |
| 8 | Advisory lock khi đánh số phiên bản baseline | ĐÚNG | `jobs_baselines.go:298-307` |
| 9 | "10 lần duyệt đồng thời tạo v1..v11" | ĐÚNG MỘT PHẦN | Test khẳng định `COUNT = 10` và `MAX = 10` (`integration_test.go:631-639`): job mục tiêu không bootstrap nên kết quả là v1..v10 |
| 10 | Phiên bản baseline "bất biến" trên S3 | ĐÚNG MỘT PHẦN | Khoá `v{N}.png` chỉ được ghi một lần theo quy ước; bucket không bật versioning hay object lock; khoá canonical bị ghi đè (BUG-08, BUG-21) |
| 11 | "Duyệt hàng loạt mang tính giao dịch" | ĐÚNG MỘT PHẦN | Chỉ phần DB là một transaction; các lệnh sao chép S3 không hoàn tác được (BUG-08) |
| 12 | Dynamic masking cho "0.00 % báo động giả" | ĐÚNG MỘT PHẦN | Đúng khi trang chưa cuộn (unit test và T3 đối chứng). Sai khi trang đã cuộn: toạ độ vùng che lệch (BUG-06, T3) |
| 13 | So ảnh an toàn khi khác kích thước | ĐÚNG MỘT PHẦN | Không sập; nhưng phần đệm trong suốt tương đương nền trắng nên trang nền trắng dài thêm không bị phát hiện (BUG-12, T1) |
| 14 | Tự thử lại và phát hiện flaky | ĐÚNG | `wk/executor.ts:485-515` |
| 15 | "Web Vitals telemetry" | ĐÚNG MỘT PHẦN | Chỉ là Navigation Timing (TTFB, DCL, Load) — `executor.ts:379-396`; không có LCP/CLS/INP |
| 16 | "Cron Scheduler" | ĐÚNG MỘT PHẦN | Chu kỳ cố định tính bằng phút (`cp/api/handlers.go:410-414`), không có cú pháp cron |
| 17 | SSE thời gian thực qua NATS Core | ĐÚNG | `handlers.go:342-389`, `nats.go:104-125` |
| 18 | SSE gửi keep-alive mỗi 20 giây (ADR-02) | ĐÚNG MỘT PHẦN | Mã dùng 15 giây (`handlers.go:370`) |
| 19 | RBAC 4 vai trò | ĐÚNG | `cp/auth/auth.go:22-43`, `:188-203` |
| 20 | `GET /v1/audit-logs` yêu cầu Admin+ | KHÔNG TÌM THẤY TRONG MÃ | Route nằm trong nhóm `viewer` (`handlers.go:74`) |
| 21 | Xoá suite thuộc quyền Admin | ĐÚNG MỘT PHẦN | Mã yêu cầu `owner` (`handlers.go:96-99`) |
| 22 | `GET /v1/webhooks/deliveries` | KHÔNG TÌM THẤY TRONG MÃ | Route thật: `GET /v1/suites/{id}/webhooks/deliveries` (`handlers.go:69`) |
| 23 | scrypt `N=32768` (ADR-07) | ĐÚNG MỘT PHẦN | Mã dùng `N=16384` (`auth.go:50`) |
| 24 | JWT HS256 tự viết, so sánh hằng thời gian | ĐÚNG | `auth.go:87-136` |
| 25 | Webhook Slack / Discord / generic có chữ ký HMAC | ĐÚNG | `cp/webhook/webhook.go:38-154` |
| 26 | Webhook CI xác thực HMAC | ĐÚNG | `cp/api/ops_webhooks.go:217-228`; không có chống phát lại (SEC-08) |
| 27 | Xuất JUnit XML cho CI | ĐÚNG MỘT PHẦN | Sinh XML đúng cho job đã xong; job chưa xong hoặc bị huỷ được tính là đạt; CI không có cách xác thực để tải (BUG-13) |
| 28 | "Huỷ run dừng các shard đang chờ" | ĐÚNG MỘT PHẦN | Trạng thái DB đổi; message vẫn nằm trong hàng đợi; shard đang chạy không bị ngắt; có khe đua với `/start` (BUG-18) |
| 29 | Analytics p95 bằng `PERCENTILE_CONT` | ĐÚNG | `cp/api/suites_runs.go:943-953` |
| 30 | "ADR-01 đến ADR-09" | KHÔNG TÌM THẤY TRONG MÃ | `docs/architecture.md` có 8 ADR |
| 31 | "5-Layer CI Pipeline" | ĐÚNG MỘT PHẦN | Workflow có 4 job; tầng stress là một hàm test trong job Go |
| 32 | 9 unit test Go, 4 unit test worker, 4 component test | ĐÚNG | Đếm được 9 / 4 / 4; hai nhóm sau đã chạy lại và đạt 4/4. Nhóm Go không chạy được vì máy không có Go |
| 33 | "3 hành trình E2E" | ĐÚNG MỘT PHẦN | Một kịch bản tuần tự duy nhất với 3 chặng in ra console (`apps/worker/tests/specwatch.e2e.ts`) |
| 34 | Tỉ lệ bao phủ `junit 91.7 %`, `matrix 87.3 %`, `webhook 84.8 %` | Chưa kiểm chứng được | Không chạy được `go test -cover` |
| 35 | `docker compose up --build` chạy được toàn hệ thống | Chưa kiểm chứng được | Không được chạy Docker; có dấu hiệu lệch phiên bản Playwright (BUG-14) |
| 36 | Vai trò `admin` | ĐÚNG MỘT PHẦN | Có trong thứ bậc; không có seed hay API nào gán được |

## 2. Danh sách lỗi và rủi ro

Mức độ: **Nghiêm trọng** (mất an toàn hoặc sai kết quả ở đường chạy chính, khai thác dễ) / **Cao** / **Trung bình** / **Thấp**.

### 2.1 Bảo mật

#### SEC-01 — Chuỗi SSRF và đọc tệp cục bộ, khởi đầu từ người ẩn danh — Nghiêm trọng — Đã chạy thử (khâu worker, T8); các khâu còn lại đọc mã

- **Vị trí:** `cp/api/handlers.go:224` (đăng ký cấp `reviewer`); `cp/api/suites_runs.go:417-431` (`varOverrides`, `targetOverrideUrl` không kiểm tra); `cp/matrix/expander.go:145-149` (biến của dòng ghi đè được `baseUrl`); `wk/executor.ts:151` (`page.goto` với URL bất kỳ); `handlers.go:45` và `cp/api/ops_webhooks.go:274-289` (ảnh công khai).
- **Tái hiện:** (1) `POST /v1/auth/register` → nhận token `reviewer`. (2) `GET /v1/suites` lấy một `id`. (3) `POST /v1/suites/{id}/runs` với `{"targetOverrideUrl": "file:///etc"}` hoặc `{"varOverrides": {"baseUrl": "http://minio:9000"}}`. (4) `GET /v1/runs/{runId}` đọc `assertions` (trường `actual` chứa `innerText` khi `assertText` hỏng) và tải `GET /v1/artifacts/runs/{runId}/{shardKey}/actual.png`.
- **Kết quả T8:** bước `goto file:///etc/hostname` báo thành công; nội dung tệp xuất hiện trong `actual` của assertion; ảnh chụp được lưu.
- **Hậu quả:** đọc tệp trên máy worker (T8 chỉ thử `/etc/hostname`; về nguyên tắc gồm cả `/proc/self/environ`, nơi có `WORKER_TOKEN` và khoá MinIO nếu chúng được truyền qua biến môi trường — chưa thử), chụp các dịch vụ nội bộ (bảng điều khiển MinIO, cổng giám sát NATS 8222, endpoint metadata của nhà cung cấp đám mây). Có token worker và khoá MinIO thì ghi đè được mọi baseline và kết quả job.
- **Hướng sửa:** kiểm tra URL ở cả hai phía: chỉ cho `http`/`https`; phân giải DNS rồi chặn loopback, link-local, dải riêng (cho phép danh sách tên miền tin cậy cấu hình được); trong worker dùng `context.route('**/*')` để chặn mọi yêu cầu (kể cả chuyển hướng và tài nguyên con) ra ngoài danh sách. Cấm `baseUrl` trong `varOverrides` và trong `vars` của dataset. `targetOverrideUrl` chỉ cho `admin` hoặc phải khớp danh sách cho phép của suite. Đăng ký mặc định `viewer` hoặc tắt hẳn.

#### SEC-02 — Secret mặc định ghi trong mã và tài khoản `owner` mẫu bật sẵn — Cao — Đọc mã

- **Vị trí:** `cp/config/config.go:33-44`; `apps/worker/src/index.ts:12`, `:18-19`; `cp/demo/target.go:203-230`; `docker-compose.yml:75`; `web/components/AuthGate.tsx:35-36`, `:179`.
- **Hậu quả:** triển khai không đặt biến môi trường thì bất kỳ ai cũng ký được JWT `owner`, gọi được endpoint nội bộ, kích hoạt được webhook CI, hoặc đăng nhập bằng `owner@specwatch.dev` / mật khẩu mẫu hiển thị ngay trên trang đăng nhập.
- **Hướng sửa:** bỏ mọi giá trị mặc định cho secret; thiếu thì từ chối khởi động. `AUTO_SEED` mặc định `false`, chỉ bật qua biến môi trường trong compose dành cho demo. Tách nút đăng nhập mẫu khỏi bản build production (cờ build).

#### SEC-03 — Endpoint ảnh không xác thực — Cao — Đọc mã

- **Vị trí:** `handlers.go:45`, `ops_webhooks.go:274-289`.
- **Hậu quả:** mọi ảnh chụp (có thể chứa dữ liệu thật của ứng dụng được kiểm thử) tải được không cần đăng nhập nếu biết khoá; khoá theo mẫu cố định từ `runId` và shard key. Ảnh còn tồn tại và tải được sau khi suite bị xoá.
- **Hướng sửa:** phát URL ký sẵn có thời hạn ngắn từ một endpoint cần JWT (ký bằng HMAC của server hoặc dùng presigned URL của S3 qua một endpoint công khai của MinIO), thay cho proxy công khai. Giới hạn tiền tố `runs/` và `baselines/`.

#### SEC-04 — Đăng ký mở cấp quyền duyệt baseline — Trung bình — Đọc mã

- **Vị trí:** `handlers.go:197-248`.
- **Hậu quả:** người lạ duyệt, hoàn tác baseline, kích hoạt và huỷ run. Không có giới hạn tần suất nên tạo tài khoản hàng loạt được.
- **Hướng sửa:** vai trò mặc định `viewer`; thêm cấu hình `ALLOW_SIGNUP`; thêm API quản lý người dùng cho `owner`.

#### SEC-05 — SSRF từ control plane qua webhook — Trung bình — Đọc mã

- **Vị trí:** `suites_runs.go:160-163`, `:322`; `cp/webhook/webhook.go:120-128`; `ops_webhooks.go:122-145`.
- **Hậu quả:** `admin` đặt `webhookUrl` trỏ vào dịch vụ nội bộ; endpoint thử webhook trả mã HTTP và độ trễ, dùng để dò mạng nội bộ. Client theo chuyển hướng.
- **Hướng sửa:** dùng chung bộ kiểm tra URL của SEC-01; `http.Client` có `CheckRedirect` chặn và `DialContext` kiểm tra địa chỉ sau phân giải.

#### SEC-06 — Vòng đời token yếu — Trung bình — Đọc mã

- **Vị trí:** `cp/auth/auth.go:153-162` (token trong URL ở mọi route); `handlers.go:288-322` (refresh không xoay vòng, không thu hồi); `web/lib/api.ts:238-269` (`localStorage`); `web/lib/api.ts:476-479`.
- **Hậu quả:** token 24 giờ xuất hiện trong log truy cập, lịch sử và header `Referer`; không có cách vô hiệu một token bị lộ; hạ quyền người dùng không có hiệu lực tới 24 giờ; XSS đọc được cả refresh token.
- **Hướng sửa:** chỉ nhận `?token=` ở route SSE và chỉ với vé dùng một lần sống 30–60 giây; access token 15 phút; refresh token lưu DB (băm), xoay vòng mỗi lần dùng, phát hiện dùng lại; thêm `POST /v1/auth/logout`.

#### SEC-07 — Không giới hạn tần suất, kích thước và bộ nhớ — Trung bình — Đọc mã

- **Vị trí:** `handlers.go:106-117` (CORS `*`); mọi handler đọc thân không giới hạn trừ `ops_webhooks.go:218`; `cp/demo/target.go:17-31` (bản đồ `flakeSeen` tăng vô hạn); `cp/storage/minio.go:52-72`; `apps/control-plane/cmd/server/main.go:57-61`.
- **Hậu quả:** tấn công từ chối dịch vụ rẻ: dội đăng nhập (mỗi lần một phép scrypt), gửi thân lớn, gọi `/demo-target?flakeKey=<ngẫu nhiên>` làm đầy RAM.
- **Hướng sửa:** middleware giới hạn tần suất theo IP cho nhóm `auth`; `http.MaxBytesReader` toàn cục; `ReadTimeout`/`IdleTimeout`; CORS theo danh sách nguồn cấu hình; bỏ `/demo-target` khỏi bản production hoặc giới hạn kích thước bản đồ.

#### SEC-08 — Secret webhook: lưu rõ, trả về qua API, dùng chung, không chống phát lại — Trung bình — Đọc mã

- **Vị trí:** `suites_runs.go:90-92`; `cp/db/db.go:63`; `ops_webhooks.go:224-228`; `cp/demo/target.go:291`, `:321`.
- **Hậu quả:** secret webhook của suite lộ trong mọi phản hồi danh sách cho `admin`; webhook CI dùng một secret toàn cục cho mọi suite và không có dấu thời gian nên request bị bắt có thể phát lại vô hạn để tạo run.
- **Hướng sửa:** chỉ trả secret một lần lúc tạo hoặc khi xoay; secret CI riêng cho từng suite (hoặc token máy); ký kèm `timestamp` và từ chối lệch quá 5 phút; lưu mã yêu cầu đã thấy để chặn trùng.

#### SEC-09 — Lộ thông tin nội bộ — Thấp — Đọc mã

- **Vị trí:** `handlers.go:74` (nhật ký kiểm toán cho `viewer`, gồm email mọi người thao tác); 49 chỗ trả `err.Error()` trong phản hồi 500; `/health` công khai trả tên bucket và số liệu hàng đợi (`handlers.go:140-165`).
- **Hướng sửa:** đưa `/audit-logs` vào nhóm `admin`; phản hồi 500 chung kèm mã yêu cầu, chi tiết ghi vào log.

#### SEC-10 — Worker chạy trang không tin cậy với quyền rộng — Trung bình — Đọc mã

- **Vị trí:** `apps/worker/src/index.ts:64-71` (`--no-sandbox`), `:12`, `:18-19`; `wk/s3.ts:7-21`.
- **Hậu quả:** một lỗ hổng thoát khỏi renderer của Chromium cho kẻ tấn công toàn quyền bucket và token gọi endpoint nội bộ cho mọi job của mọi suite.
- **Hướng sửa:** chạy container với người dùng không phải root và seccomp của Playwright để bật lại sandbox; worker không giữ khoá S3 mà nhận URL ký sẵn theo từng job từ control plane; token theo job (HMAC của `jobId`) thay cho token dùng chung.

### 2.2 Lỗi chức năng và tính đúng đắn

#### BUG-01 — Job dài hơn 90 giây bị giao lại và chạy trùng — Cao — Đọc mã; thời lượng đã chạy thử (T7)

- **Vị trí:** `cp/queue/nats.go:83` (`AckWait` 90 giây); `apps/worker/src/index.ts:131-134` (không có `msg.working()`).
- **Tái hiện:** suite có 1 bước `goto` và 5 bước trỏ tới selector không tồn tại, `maxRetries = 1`. T7 đo 4 bước lỗi cho 40,7 giây mỗi lần thử, 81,5 giây cả job; 5 bước lỗi vượt 90 giây.
- **Hậu quả:** worker thứ hai nhận cùng job, gọi `/start` (job về `running`), chạy lại, ghi đè `actual.png`; hai báo cáo `/complete` tới theo thứ tự bất kỳ. Tốn gấp đôi tài nguyên đúng lúc hệ thống đang chậm.
- **Hướng sửa:** gọi `msg.working()` mỗi 30 giây trong lúc chạy; đặt hạn tổng cho job (ví dụ 5 phút) và huỷ context khi quá hạn; dừng kịch bản ở bước lỗi đầu tiên (hoặc cho cấu hình) để thời lượng xấu nhất không cộng dồn.

#### BUG-02 — `consume()` gom message vào bộ đệm không giới hạn — Cao — Đọc mã thư viện; mức độ thực tế cần kiểm chứng

- **Vị trí:** `apps/worker/src/index.ts:105-149`; cơ chế trong `apps/worker/node_modules/nats/lib/jetstream/consumer.js:237-257`.
- **Hậu quả:** với hàng đợi dài, worker đầu tiên kéo về nhiều hơn `concurrency` message; các message chờ trong RAM đã bắt đầu tính `AckWait`, quá 90 giây bị giao lại cho worker khác trong khi bản đầu vẫn sẽ được chạy; worker khác bị đói việc. Worker chết làm cả lô đã gom phải chờ hết `AckWait`.
- **Hướng sửa:** thay bằng vòng kéo theo nhu cầu: `consumer.fetch({max_messages: concurrency - inFlight.size, expires: 5000})` hoặc `consumer.next()` cho từng ô trống; đặt `MaxAckPending` trên consumer bằng tổng số ô dự kiến của đội worker.
- **Cách kiểm chứng:** kích hoạt run 40 shard, mỗi shard `waitForTimeout` 5 giây, 2 worker `concurrency = 2`; quan sát `num_ack_pending` của consumer qua cổng 8222 và số lần mỗi job nhận `/start`.

#### BUG-03 — `/start` và `/complete` không kiểm tra trạng thái, không idempotent — Cao — Đọc mã

- **Vị trí:** `cp/api/jobs_baselines.go:44-47` (UPDATE `running` vô điều kiện); `:186-213` (UPDATE mọi trường, không điều kiện, `status` nhận nguyên giá trị worker gửi).
- **Tái hiện (bằng HTTP với token worker):** (1) job `visual_diff`; (2) người duyệt bấm duyệt → job `passed`, run `passed`; (3) gửi lại `/complete` cũ với `status: visual_diff` → job về `visual_diff`, run về `failed`, trong khi baseline đã là ảnh mới.
- **Hậu quả khác:** `/start` trùng đưa job đã xong về `running` và run hiển thị chưa xong; `/complete` tới sau khi huỷ ghi đè job `cancelled`; `status` lạ (ví dụ `"error"`) làm run không bao giờ đủ `done`.
- **Hướng sửa:** `/start`: `UPDATE ... WHERE id = $1 AND status = 'queued'`, kiểm tra số dòng; nếu job đã kết thúc trả `{"skip": true}` để worker ack. `/complete`: `WHERE status = 'running' AND worker_id = $n` (hoặc so mã lượt chạy do `/start` cấp); kiểm tra `status ∈ {passed, failed, visual_diff}`; lần gọi trùng trả 200 không ghi gì.

#### BUG-04 — Job và run kẹt vĩnh viễn — Cao — Đọc mã; hành vi sau `MaxDeliver` cần kiểm chứng

- **Vị trí:** `apps/worker/src/index.ts:138-141` (`nak(3000)` cho mọi lỗi); `cp/queue/nats.go:84` (`MaxDeliver` 3), `:54` (`MaxReconnects(10)`); `cp/api/suites_runs.go:531-539` (publish sau commit, không outbox); `docker-compose.yml` (NATS không có volume).
- **Các đường dẫn tới kẹt:** (a) ba lần giao đều lỗi (control plane khởi động lại 10 giây là đủ: 3 lần `nak` cách nhau 3 giây); (b) control plane chết giữa commit và publish; (c) NATS mất kết nối quá 20 giây, control plane ngừng publish cho tới khi khởi động lại; (d) container NATS bị tạo lại, mất stream; (e) không có worker nào chạy trong 24 giờ (`MaxAge`).
- **Hậu quả:** run ở `queued`/`running` mãi mãi; chỉ có thể huỷ tay. Webhook cảnh báo không được gửi vì run không bao giờ `failed`.
- **Hướng sửa:** (1) tiến trình dọn trong control plane: job `queued` quá X phút được publish lại; job `running` quá hạn job + dự phòng được đánh `failed` với `error_message = 'timeout'` rồi tổng hợp run; (2) bảng outbox ghi trong cùng transaction tạo run, một vòng lặp publish và đánh dấu đã gửi; (3) `MaxReconnects(-1)`; (4) phân loại lỗi ở worker: 404/409 từ control plane → `term()`, lỗi tạm → `nak` với trễ tăng dần; (5) volume cho NATS.

#### BUG-05 — So ảnh "mở khi lỗi": không tải hoặc không giải mã được baseline thì job vẫn đạt — Cao — Đã chạy thử (T4)

- **Vị trí:** `wk/executor.ts:430-448` — khối `catch` chỉ ghi `console.error`, không đổi trạng thái.
- **Kết quả T4:** storage ném lỗi khi đọc baseline → job `passed`, `diffPixels = 0`, không có `diffS3Key`.
- **Hậu quả:** MinIO trục trặc, đối tượng baseline bị xoá hoặc hỏng làm **mọi** kiểm tra hình ảnh báo đạt một cách im lặng. Đây là hướng sai nguy hiểm nhất của một công cụ kiểm thử.
- **Hướng sửa:** lỗi hạ tầng khi so ảnh phải ném ra để message được `nak` và thử lại; nếu baseline thật sự không tồn tại (404) thì job `failed` với thông điệp rõ ràng.

#### BUG-06 — Toạ độ vùng che lệch khi trang đã cuộn — Cao — Đã chạy thử (T3)

- **Vị trí:** `wk/executor.ts:113-136` (`boundingBox()` trả toạ độ theo khung nhìn), `:347-349` (chụp `fullPage`).
- **Kết quả T3:** phần tử ở `y = 1500`; sau bước `click` làm trang cuộn, mask box có `y = −351`; job `visual_diff` 0,58 % (11.852 điểm ảnh) dù chỉ vùng động đổi. Đối chứng không cuộn: `y = 1500`, lệch 0.
- **Hậu quả:** báo động giả ở mọi kịch bản có `click`/`fill`/`hover` vào phần tử dưới nếp gấp (Playwright tự cuộn phần tử vào khung nhìn); đồng thời che nhầm vùng không động.
- **Hướng sửa:** dùng tuỳ chọn `mask: [locator...]` và `maskColor` của `page.screenshot` (Playwright tự tính toạ độ trang); hoặc cộng `window.scrollX/scrollY` vào toạ độ. Vẫn lưu toạ độ theo trang để tô lên baseline cũ và để giao diện vẽ khung.

#### BUG-07 — Baseline đầu tiên sinh từ job thất bại, do worker ghi thẳng, có đua — Trung bình — Đã chạy thử (T5); phần đua đọc mã

- **Vị trí:** `wk/executor.ts:425-429` (ghi khoá canonical trước khi biết kết luận); `cp/api/jobs_baselines.go:220-241` (`ON CONFLICT DO NOTHING`, lỗi `Copy` bị bỏ qua tại `:233`).
- **Kết quả T5:** trang trả HTTP 500 và assertion hỏng → `status: failed`, `baselineBootstrapped: true`, baseline được lưu.
- **Hậu quả:** (a) baseline là trang lỗi, các lần chạy sau so với trang lỗi; (b) hai run đầu tiên song song cùng ghi đè khoá canonical, DB chỉ ghi nhận job tới trước, `v1.png` có thể khác ảnh canonical; (c) sao chép sang `v1.png` lỗi thì DB có `v1` mà S3 không có, hoàn tác về `v1` sẽ hỏng.
- **Hướng sửa:** worker không ghi vào `baselines/`. Control plane tạo baseline trong `/complete` chỉ khi job `passed` và chưa có baseline, dưới advisory lock, kiểm tra lỗi sao chép. Tuỳ chọn theo suite: bootstrap tự động hoặc bắt buộc người duyệt (job ở trạng thái `new`).

#### BUG-08 — Sao chép S3 nằm trong transaction DB; hoàn tác không có khoá — Trung bình — Đọc mã

- **Vị trí:** `jobs_baselines.go:312-317` (hai lệnh `Copy` trong tx); `:442-449` (vòng duyệt hàng loạt); `:535-593` (hoàn tác: không tx, không advisory lock, UPDATE không kiểm tra số dòng).
- **Hậu quả:** lỗi ở job thứ k của duyệt hàng loạt làm DB quay lui nhưng `k − 1` ảnh canonical đã đổi — các run sau so với ảnh "chưa được duyệt" theo DB. Hoàn tác đồng thời với duyệt có thể để ảnh canonical là bản cũ trong khi `current_version` là bản mới. Transaction giữ khoá dòng run và advisory lock trong suốt thời gian gọi mạng.
- **Hướng sửa (gốc):** bỏ khoá canonical có nội dung thay đổi. Mỗi phiên bản là một đối tượng bất biến; "baseline hiện hành" là cột `current_version_id` trong DB. Duyệt = ghi đối tượng mới (trước tx, idempotent theo khoá) rồi một tx DB; hoàn tác = một câu UPDATE dưới cùng advisory lock.

#### BUG-09 — Duyệt không kiểm tra trạng thái, độ mới, và không idempotent — Trung bình — Đọc mã

- **Vị trí:** `jobs_baselines.go:286-351`; test `integration_test.go:601-639` duyệt 10 lần cùng một job `passed` và mong 10 phiên bản.
- **Hậu quả:** duyệt được job `failed` (ảnh trang lỗi thành baseline, job vẫn `failed`), job `passed`, job của run cũ đè lên baseline mới hơn; bấm đúp tạo hai phiên bản giống hệt; hai người cùng bấm "duyệt tất cả" tạo phiên bản trùng.
- **Hướng sửa:** trong tx, khoá dòng job và yêu cầu `status = 'visual_diff'`; so `baseline_version_id` mà job đã được so với `current_version_id` hiện tại, khác nhau thì trả 409 "baseline đã đổi, hãy chạy lại". Sửa stress test cho đúng nghiệp vụ: 10 lần duyệt đồng thời cùng job → đúng 1 phiên bản mới và 9 phản hồi 409/200 không đổi.

#### BUG-10 — Chạy lại shard hỏng làm mất `varOverrides` — Trung bình — Đọc mã

- **Vị trí:** `suites_runs.go:829-836`; bảng `runs` không có cột lưu override (`cp/db/db.go:68-86`).
- **Tái hiện trên giao diện:** bấm "Inject Regression Run" (gửi `varOverrides: {variant: regression}`, ghi đè giá trị `variant: stable` có sẵn trong dataset của suite mẫu — `cp/demo/target.go:259`, `:268`) → run hỏng → bấm "Retry Failed" → run con không còn override nên chạy với `variant = stable` và báo đạt. Người dùng thấy "chạy lại đã xanh" trong khi lỗi chưa hề được kiểm tra lại. Với suite mà biến chỉ đến từ override, run con hỏng ở khâu mở rộng ma trận (thiếu biến) và trả 500.
- **Hướng sửa:** lưu `var_overrides_json` và ảnh chụp định nghĩa suite (bước, dataset, viewport, vùng che, ngưỡng) vào `runs` lúc tạo; chạy lại dùng đúng ảnh chụp đó.

#### BUG-11 — Trùng shard key — Trung bình — Đọc mã

- **Vị trí:** `cp/matrix/expander.go:63-71`, `:184`; không có kiểm tra trùng trong `ExpandMatrix`; không có ràng buộc duy nhất `(run_id, shard_key)`.
- **Ví dụ:** `"Pro Plan"` và `"pro-plan"` → `pro-plan`; `"Gói Pro"` và `"Gọi Pro"` → `g-i-pro`; `"日本語"` và `"한국어"` → `default`; hai dòng không đặt tên → `default`.
- **Hậu quả:** hai job cùng run dùng chung baseline, cùng ghi `runs/{runId}/{shardKey}/actual.png`; kết quả phụ thuộc job nào xong sau. Bộ lọc chạy lại theo shard key chọn cả hai.
- **Hướng sửa:** `ExpandMatrix` trả lỗi khi trùng khoá; slug chuyển ký tự có dấu về không dấu trước khi lọc (`đ → d`, chuẩn hoá NFD rồi bỏ dấu kết hợp); thêm ràng buộc UNIQUE.

#### BUG-12 — Thay đổi kích thước trang và vùng lệch nhỏ bị bỏ qua — Trung bình — Đã chạy thử (T1, T2)

- **Vị trí:** `wk/visual.ts:26-36`, `:103-104`; `wk/executor.ts:433`, `:443`.
- **Kết quả:** T1 — trang nền trắng 80×60 so với 80×90: 0 điểm ảnh lệch. T2 — 1280×800, khối 70×70 đổi màu hoàn toàn: 0,48 %, đạt ở ngưỡng 0,5 %. T2b — đổi màu nhẹ toàn ảnh: 0 điểm ảnh lệch.
- **Hướng sửa:** coi khác kích thước là tín hiệu riêng (cấu hình: hỏng ngay, hoặc tô phần đệm bằng màu tương phản); thêm ngưỡng tuyệt đối `maxDiffPixels` và ngưỡng theo cụm (kích thước vùng lệch liền kề lớn nhất); cho cấu hình ngưỡng màu theo suite; so sánh trước khi làm tròn.

#### BUG-13 — JUnit báo đạt cho job chưa chạy; CI không tải được báo cáo — Trung bình — Đọc mã

- **Vị trí:** `cp/junit/junit.go:78-98`; `handlers.go:71-72`; `ops_webhooks.go:265-271`.
- **Hậu quả:** tải JUnit khi run đang chạy hoặc đã huỷ cho báo cáo không có lỗi; pipeline chỉ có secret HMAC nên nhận 401 khi gọi `statusUrl` và `junitUrl` mà chính webhook trả về.
- **Hướng sửa:** `queued`/`running`/`cancelled` → `<skipped>`; thuộc tính `skipped` trên `<testsuite>`; trả 409 khi run chưa kết thúc (hoặc tham số `?wait=`); token máy theo suite cho CI.

#### BUG-14 — Image worker lệch phiên bản Playwright — Trung bình — Cần kiểm chứng bằng `docker build`

- **Vị trí:** `apps/worker/Dockerfile:1-4`; `apps/worker/package.json` (`"playwright": "^1.50.0"`); `apps/worker/package-lock.json` (1.66.1).
- **Lập luận:** image nền `v1.50.0-noble` cài sẵn bộ trình duyệt của Playwright 1.50.0. `Dockerfile` không sao chép lock file và chạy `npm install`, nên bản được cài là bản mới nhất thoả `^1.50.0` tại thời điểm build — khác 1.50.0. Mỗi phiên bản Playwright tìm đúng một bản dựng Chromium theo số hiệu riêng; thiếu thì `chromium.launch()` báo thiếu tệp thực thi. `Dockerfile` không chạy `npx playwright install`.
- **Hậu quả dự kiến:** worker trong `docker compose up --build` — đường chạy README hướng dẫn — không khởi chạy được trình duyệt. CI không phát hiện vì chạy worker trực tiếp trên runner.
- **Hướng sửa:** ghim `playwright` đúng một phiên bản trong `package.json`, tag image nền trùng phiên bản đó, sao chép `package-lock.json` và dùng `npm ci`; thêm job CI build ba image và chạy một run mẫu qua compose.

#### BUG-15 — Nhiều bước `screenshot` chỉ lưu ảnh cuối — Thấp — Đã chạy thử (T6)

- **Vị trí:** `wk/executor.ts:347-358`, `:422`. Tên trong `target` của bước bị bỏ qua.
- **Hướng sửa:** mỗi bước `screenshot` là một điểm kiểm tra có tên, baseline theo `(shardKey, checkpoint)`; xem mục R2-05.

#### BUG-16 — `durationMs` chỉ tính lần thử cuối — Thấp — Đã chạy thử (T7)

- **Vị trí:** `wk/executor.ts:461`, `:495-501`. T7: báo 40.727 ms trong khi cả job tốn 81.487 ms.
- **Hậu quả:** p95 và tổng thời gian trong JUnit thấp hơn thực tế đúng ở những shard flaky.
- **Hướng sửa:** đo ở `executePlaywrightShard`; lưu thêm thời lượng từng lần thử.

#### BUG-17 — `width`/`height` của baseline không nhất quán — Thấp — Đọc mã

- **Vị trí:** `jobs_baselines.go:225` (bootstrap dùng kích thước **ảnh** do worker báo) so với `:287-289`, `:324` (duyệt dùng kích thước **viewport**).
- **Hướng sửa:** luôn lưu kích thước ảnh thật; worker gửi kèm trong báo cáo.

#### BUG-18 — Huỷ run không ngắt shard đang chạy; có khe đua với `/start` — Thấp — Đọc mã

- **Vị trí:** `suites_runs.go:757-775`; `jobs_baselines.go:25-48`.
- **Hậu quả:** job đang chạy vẫn chạy tới cùng và `/complete` ghi đè `cancelled` (BUG-03); `/start` đọc trạng thái run rồi mới UPDATE, huỷ xen giữa làm job về `running` trong run đã huỷ.
- **Hướng sửa:** điều kiện trạng thái trong chính câu UPDATE; `/complete` của job thuộc run đã huỷ bị bỏ qua; worker hỏi lại trạng thái giữa các lần thử.

#### BUG-19 — Scheduler không chống chồng lấn và nuốt lỗi — Thấp — Đọc mã

- **Vị trí:** `handlers.go:410-434`.
- **Hậu quả:** suite chạy lâu hơn chu kỳ sẽ chồng run; nhiều bản control plane kích hoạt đôi; lỗi kích hoạt (ví dụ thiếu biến) không được ghi ở đâu trong khi `last_scheduled_at` đã cập nhật.
- **Hướng sửa:** `UPDATE ... WHERE id = $1 AND (điều kiện tới hạn) RETURNING id` để giành lượt nguyên tử; bỏ qua nếu còn run `scheduler` chưa xong; ghi log và audit khi lỗi.

#### BUG-20 — Lỗi phía giao diện — Thấp — Đọc mã

| Điểm | Vị trí | Hậu quả |
|---|---|---|
| Một ô nhập dùng chung cho `expected` và `value`; không có ô `attribute` | `web/components/SuiteBuilderModal.tsx:330-342` | Không tạo được bước `assertAttribute` với thuộc tính khác `data-state`; đổi action sau khi nhập làm ô hiện giá trị cũ |
| Selector che tách theo dấu phẩy | `SuiteBuilderModal.tsx:125-128` | Selector dạng `a, b` hoặc `:is(a,b)` bị cắt |
| Handler không có `catch` | `web/app/page.tsx:216-251`; `web/components/VisualDiffViewer.tsx:46-56`; `web/components/BaselinesView.tsx:33-41` | Lỗi API không hiện cho người dùng |
| So với hằng `0.5` | `VisualDiffViewer.tsx:163` | Nhãn màu sai với suite có ngưỡng khác |
| Mỗi sự kiện SSE gọi 4 yêu cầu, không gộp nhịp | `page.tsx:150-170` | Run lớn tạo hàng trăm yêu cầu |
| `EventSource` không làm mới token, không có polling dự phòng | `page.tsx:150-170`, `web/lib/api.ts:476-479` | Sau 24 giờ luồng sự kiện ngắt im lặng |
| Nút duyệt hiện khi `diffRatioPct > 0` dù job `passed` hay `failed` | `VisualDiffViewer.tsx:84` | Mời gọi thao tác dẫn tới BUG-09 |
| Nút demo gắn cứng cho mọi suite | `page.tsx:196-214` | Suite thật nhận `varOverrides.variant` và mã commit giả |
| `webhookSecret` không hiển thị ở đâu | — | Người nhận webhook không có cách lấy secret để kiểm chữ ký ngoài việc gọi API tay |

#### BUG-21 — Job cũ trỏ tới baseline đã thay đổi — Thấp — Đọc mã

- **Vị trí:** `jobs_baselines.go:339-346` (sau duyệt, `baseline_s3_key` của job = khoá canonical); `suites_runs.go:455-465` (job mới nhận khoá canonical).
- **Hậu quả:** mở một run cũ, cột "Baseline" hiển thị ảnh baseline **hiện tại**, không phải ảnh đã dùng để so; ảnh nhiệt không còn khớp với hai ảnh bên cạnh. Lịch sử không kiểm toán được.
- **Hướng sửa:** job lưu `baseline_version_id`; giải quyết cùng BUG-08.

#### BUG-22 — Ngữ nghĩa bước lỏng lẻo — Thấp — Đọc mã

| Điểm | Vị trí |
|---|---|
| `goto` chỉ hỏng khi mã `≥ 500`; 404 và 403 được coi là thành công | `wk/executor.ts:151-154` |
| `waitUntil: 'networkidle'` hết hạn với trang có kết nối dài | `executor.ts:151` |
| `assertVisible` không chờ | `executor.ts:253-264` |
| `assertAttribute`, `assertCount` không đặt thời hạn, dùng mặc định 30 giây của Playwright | `executor.ts:306-346` |
| `assertText`, `assertUrl` so chứa chuỗi con: mong `$9.00` vẫn đạt với `$19.00` | `executor.ts:265-305` |
| Bước lỗi không dừng kịch bản | `executor.ts:362-375` |

- **Hướng sửa:** `waitUntil: 'load'` mặc định, cho cấu hình; `expect(locator).toBeVisible()` có chờ; thêm chế độ so khớp chính xác; mặc định dừng ở lỗi đầu tiên.

#### BUG-23 — Xử lý lỗi và đầu vào ở API — Thấp — Đọc mã

| Điểm | Vị trí | Hậu quả |
|---|---|---|
| Mọi lỗi của UPDATE trong `/complete` trả 404 | `jobs_baselines.go:214-217` | Lỗi DB tạm thời trông như "job không tồn tại" |
| `suiteId` trong `GET /v1/runs` không kiểm tra UUID | `suites_runs.go:598-610` | Chuỗi sai cho 500 kèm thông điệp lỗi của Postgres |
| Lỗi giải mã JSON khi kích hoạt run bị bỏ qua | `suites_runs.go:557-558` | Thân sai cú pháp vẫn tạo run với tham số mặc định |
| `triggerSource`, `parentRunId` do client tự khai | `suites_runs.go:467-470` | Giả mạo nguồn kích hoạt trong lịch sử |
| Lỗi mở rộng ma trận lúc kích hoạt trả 500 | `suites_runs.go:433-436` | Lỗi của người dùng (thiếu biến) bị báo như lỗi server |
| Xoá suite để lại đối tượng S3 | `suites_runs.go:362-380` | Rác lưu trữ; ảnh vẫn tải được công khai |
| `varOverrides` chỉ áp vào các dòng dataset có sẵn | `suites_runs.go:417-426` | Suite có dataset rỗng (dùng dòng `default` sinh trong `ExpandMatrix`) bỏ qua override một cách im lặng |

### 2.3 Nợ kỹ thuật (có số đo)

| Mã | Nợ | Số đo | Vị trí |
|---|---|---|---|
| DEBT-01 | Không có migration có phiên bản | 1 chuỗi DDL khoảng 170 dòng chạy mỗi lần khởi động; 0 tệp migration | `cp/db/db.go:27-200` |
| DEBT-02 | Thiếu ràng buộc dữ liệu | 0 CHECK; 4 cột trạng thái/vai trò dạng TEXT tự do (`users.role`, `runs.status`, `job_executions.status`, `webhook_deliveries.status`); 2 cột `approved_from_job_id` không FK; thiếu UNIQUE `(run_id, shard_key)` | `db.go` |
| DEBT-03 | Handler chứa cả SQL lẫn nghiệp vụ | Gói `api` 2.340 dòng trong 4 tệp; danh sách cột của `suites` lặp 3 lần, của `runs` 3 lần; không có tầng service/repository | `cp/api/*.go` |
| DEBT-04 | Trang chính nguyên khối | `page.tsx` 715 dòng, 17 `useState`; không có route cho run/job | `web/app/page.tsx` |
| DEBT-05 | Không quan sát được | 0 lời gọi log trong `internal/`; 41 lỗi bị gán cho `_` và 49 chỗ trả `err.Error()` trong gói `api`; không metrics, không mã yêu cầu | `cp/api/*.go` |
| DEBT-06 | Chuỗi công cụ chất lượng thiếu | 0 cấu hình linter cho cả ba ứng dụng; CI dùng `npm install`; không build image trong CI | `.github/workflows/ci.yml` |
| DEBT-07 | Lỗ hổng kiểm thử ở đúng phần rủi ro nhất | 0 test tiêu thụ JetStream; 0 test cho `index.ts` của worker (156 dòng); integration test tự đóng vai worker; không test giao lại/trùng lặp | báo cáo 03, mục 4.4 |
| DEBT-08 | Mã đặt sai chỗ và mã chết | HMAC nằm trong gói `matrix`; `Server.HTTPClient` không bao giờ được gán; 3 trường `RunSummary` không dùng; `PutBytes`, `IsValidRole` chỉ dùng trong test | báo cáo 03, mục 3.1 |
| DEBT-09 | Build không tái lập được | 1 image tag `latest`; 2 Dockerfile Node không sao chép lock file; `go mod tidy` chạy trong lúc build image; Playwright dùng khoảng phiên bản | `docker-compose.yml:33`, `apps/*/Dockerfile` |
| DEBT-10 | Dữ liệu tăng không giới hạn | `worker_heartbeats` không dọn (mỗi lần khởi động lại worker thêm 1 dòng); 0 chính sách lưu giữ ảnh; `audit_logs`, `webhook_deliveries` không phân trang (giới hạn cứng 50 và 30) | `ops_webhooks.go`, `suites_runs.go:362-380` |
| DEBT-11 | Hợp đồng liên ngôn ngữ khai báo tay hai nơi | `JobMessage` (12 trường) và báo cáo job (20 trường) viết riêng ở Go và TypeScript, không có schema hay test hợp đồng | `cp/queue/nats.go:22-35`, `wk/executor.ts:14-69` |
| DEBT-12 | Tài liệu lệch mã | 10 điểm "ĐÚNG MỘT PHẦN"/"KHÔNG TÌM THẤY" về số liệu và đường dẫn trong bảng mục 1 (dòng 9, 18, 20, 21, 22, 23, 30, 31, 33, 36) | `README.md`, `docs/architecture.md` |

## 3. Lộ trình nâng cấp

Kích thước: **S** dưới 1 ngày, **M** 1–3 ngày, **L** trên 3 ngày, cho một người đã quen mã.

### Đợt 1 — Sửa cho đúng và an toàn

**Trạng thái (2026-12-26):** R1-01, 02, 03, 05, 06, 07, 08, 09, 10 xong (CI trên GitHub xanh cả 5 job); R1-04 xong, tiêu chí kiểm chứng đạt một phần. Xem bảng mục 1 của báo cáo 05.

| Mã | Mục tiêu | Tệp bị ảnh hưởng | Cách làm | Tiêu chí hoàn thành kiểm chứng được | Cỡ | Phụ thuộc |
|---|---|---|---|---|:-:|---|
| R1-01 | Chặn SSRF và đọc tệp (SEC-01, SEC-05) | `cp/matrix/expander.go`, `cp/api/suites_runs.go`, `cp/webhook/webhook.go`, tệp mới `cp/netguard/`, `wk/executor.ts`, `apps/worker/src/index.ts` | Hàm `ValidateTargetURL` (scheme, phân giải DNS, chặn dải nội bộ, danh sách cho phép qua `ALLOWED_TARGET_HOSTS`); gọi khi tạo/sửa suite, khi kích hoạt, và trước `Deliver`. Cấm khoá `baseUrl` trong `varOverrides` và `vars`. Worker: `context.route` chặn yêu cầu ngoài `http(s)` và ngoài danh sách; từ chối `goto` có scheme khác | Unit test bảng cho `file://`, `http://127.0.0.1`, `http://169.254.169.254`, tên miền phân giải về dải riêng → bị từ chối. Test worker: `goto file:///etc/hostname` → bước hỏng, không có ảnh. Trang demo vẫn chạy khi `control-plane` nằm trong danh sách cho phép | M | — |
| R1-02 | Khoá xác thực và secret (SEC-02, SEC-03, SEC-04, SEC-09) | `cp/config/config.go`, `cp/api/handlers.go`, `cp/api/ops_webhooks.go`, `apps/worker/src/index.ts`, `docker-compose.yml`, `.env.example`, `web/lib/api.ts`, `web/components/AuthGate.tsx` | Bỏ mặc định cho `JWT_SECRET`, `WORKER_TOKEN`, `WEBHOOK_HMAC_SECRET`, khoá MinIO: thiếu thì thoát kèm thông báo. `AUTO_SEED` mặc định `false`. Đăng ký cấp `viewer`, có `ALLOW_SIGNUP`. Ảnh: endpoint cần JWT trả URL có chữ ký HMAC và hạn 5 phút; `/v1/artifacts/*` kiểm chữ ký. `/audit-logs` chuyển sang `admin` | Khởi động thiếu `JWT_SECRET` → thoát mã khác 0. `curl /v1/artifacts/...` không chữ ký → 401. Integration test: người vừa đăng ký gọi `approve-baseline` → 403. Dashboard vẫn hiển thị ảnh | M | — |
| R1-03 | Máy trạng thái job có ràng buộc, `/complete` idempotent (BUG-03, BUG-18, BUG-23) | `cp/api/jobs_baselines.go`, `cp/api/suites_runs.go`, `apps/worker/src/index.ts`, `cp/api/integration_test.go` | Điều kiện trạng thái trong câu UPDATE của `/start` và `/complete`; `/start` trả `skip` khi job không còn `queued`; kiểm tra `status` hợp lệ; phân biệt 404 thật với lỗi DB (500). Worker `ack` khi `skip`, `term` khi 404 | Integration test mới: `/complete` hai lần → lần hai 200 không đổi dữ liệu; `/complete` sau khi duyệt → job vẫn `passed`, run vẫn `passed`; `/complete` sau khi huỷ → job vẫn `cancelled`; `/start` lần hai → `skip: true` | M | — |
| R1-04 | Tiêu thụ JetStream đúng (BUG-01, BUG-02) | `apps/worker/src/index.ts`, `cp/queue/nats.go`, tệp test mới `apps/worker/tests/consumer.int.test.ts` | Vòng `fetch`/`next` theo số ô trống; `msg.working()` mỗi 30 giây; hạn tổng job cấu hình `JOB_DEADLINE_SEC`; `MaxAckPending` và `BackOff` trên consumer; `nak` có trễ tăng dần theo `msg.info.redeliveryCount`; tắt êm: ngừng kéo, chờ job đang chạy tới hạn rồi mới đóng trình duyệt | Test với NATS thật: 2 worker `concurrency = 2`, 20 job mỗi job 5 giây → `num_ack_pending ≤ 4` suốt quá trình; job 150 giây không bị giao lại (`/start` nhận đúng 1 lần); SIGTERM giữa job → job hoàn tất hoặc được `nak` đúng 1 lần | M | R1-03 |
| R1-05 | Không còn job kẹt (BUG-04) | tệp mới `cp/api/reaper.go`, `cp/db/db.go`, `cp/api/suites_runs.go`, `cp/queue/nats.go`, `apps/control-plane/cmd/server/main.go`, `docker-compose.yml` | Bảng `job_outbox` ghi trong tx tạo run; vòng publish đánh dấu `published_at`. Tiến trình dọn mỗi 30 giây: `queued` quá hạn → publish lại; `running` quá `JOB_DEADLINE_SEC + 60` → `failed` với `error_message = 'timeout'` rồi tổng hợp run. `MaxReconnects(-1)`. Volume cho NATS | Integration test: tạo run rồi không chạy worker → trong `hạn + 90 giây` run thành `failed`, webhook được gửi. Test: làm lỗi publish giữa chừng → mọi job vẫn tới hàng đợi sau khi NATS trở lại | L | R1-03 |
| R1-06 | So ảnh "đóng khi lỗi" và vùng che đúng toạ độ (BUG-05, BUG-06) | `wk/executor.ts`, `wk/visual.ts`, `apps/worker/tests/` | Lỗi tải/giải mã baseline: ném lỗi (hạ tầng) hoặc `failed` (404). Chụp với `mask` + `maskColor` của Playwright, `animations: 'disabled'`, `caret: 'hide'`; lưu mask box theo toạ độ trang | Đưa T3 và T4 thành test tự động: trang cuộn có vùng động được che → `passed`, lệch 0; storage ném lỗi → job không `passed` | M | — |
| R1-07 | Bootstrap baseline chỉ ở control plane và chỉ khi job đạt (BUG-07, BUG-17) | `wk/executor.ts`, `cp/api/jobs_baselines.go`, `cp/api/integration_test.go` | Worker bỏ ghi `baselines/`; `/complete` tạo `v1` khi `status = 'passed'` và chưa có baseline, dưới advisory lock, kiểm tra lỗi sao chép; lưu kích thước ảnh thật | Đưa T5 thành test: lần chạy đầu `failed` → không có dòng `visual_baselines`, không có đối tượng `baselines/...`. Hai `/complete` bootstrap đồng thời cùng shard → đúng 1 phiên bản, ảnh `v1` trùng byte với ảnh canonical | M | R1-03 |
| R1-08 | Docker tái lập được và được CI kiểm chứng (BUG-14, DEBT-06, DEBT-09) | `apps/worker/Dockerfile`, `apps/worker/package.json`, `apps/web/Dockerfile`, `apps/control-plane/Dockerfile`, `docker-compose.yml`, `.github/workflows/ci.yml` | Ghim `playwright` một phiên bản trùng tag image; sao chép lock file, `npm ci`; bỏ `go mod tidy` khỏi build; ghim tag MinIO; `restart: unless-stopped`; healthcheck cho control plane; job CI `docker compose up --build --wait` rồi chạy E2E qua compose | Job CI mới xanh; E2E chạy trên container thật. Vòng chờ trong CI thất bại khi quá hạn | M | — |
| R1-09 | Chạy lại đúng tham số (BUG-10, BUG-11) | `cp/db/db.go`, `cp/api/suites_runs.go`, `cp/matrix/expander.go` | Cột `runs.var_overrides_json`; chạy lại truyền đúng override; `ExpandMatrix` từ chối khoá trùng; slug bỏ dấu tiếng Việt; UNIQUE `(run_id, shard_key)` | Test: run với `variant = regression` hỏng → chạy lại vẫn dùng `regression`. Unit test: hai dòng `"Pro Plan"` và `"pro-plan"` → lỗi 400; `Slugify("Gói Pro") == "goi-pro"` | S | — |
| R1-10 | Sửa tài liệu cho khớp mã (DEBT-12) | `README.md`, `docs/architecture.md` | Sửa 10 điểm lệch ở mục 1; ghi rõ giới hạn đã biết | Mỗi dòng "ĐÚNG MỘT PHẦN" về số liệu/đường dẫn ở mục 1 được sửa hoặc mã được sửa theo | S | — |

### Đợt 2 — Hoàn thiện nghiệp vụ và kiến trúc

| Mã | Mục tiêu | Tệp bị ảnh hưởng | Cách làm | Tiêu chí hoàn thành | Cỡ | Phụ thuộc |
|---|---|---|---|---|:-:|---|
| R2-01 | Baseline bất biến + con trỏ (BUG-08, BUG-09, BUG-21) | `cp/db/db.go` (hoặc migration), `cp/api/jobs_baselines.go`, `cp/api/suites_runs.go`, `web/components/BaselinesView.tsx`, `web/components/VisualDiffViewer.tsx` | Đối tượng theo băm nội dung `baselines/{suite}/{sha256}.png`; `baseline_versions` là nguồn sự thật; `visual_baselines.current_version_id` là con trỏ; `job_executions.baseline_version_id`. Duyệt: yêu cầu `visual_diff` và con trỏ chưa đổi, nếu đổi trả 409. Hoàn tác: một UPDATE dưới advisory lock, tạo bản ghi lịch sử. Không còn lời gọi S3 trong tx | Test: 10 lần duyệt đồng thời cùng job → 1 phiên bản mới. Duyệt job của run cũ sau khi baseline đổi → 409. Mở run cũ thấy đúng ảnh baseline đã dùng. Hoàn tác đồng thời với duyệt không làm lệch con trỏ và ảnh | L | R1-03, R1-07 |
| R2-02 | Migration có phiên bản và ràng buộc (DEBT-01, DEBT-02) | thư mục mới `apps/control-plane/migrations/`, `cp/db/db.go` | Dùng `golang-migrate` hoặc `goose`; migration đầu là schema hiện tại; migration sau thêm CHECK cho trạng thái/vai trò, FK, UNIQUE; advisory lock khi migrate | Khởi động trên DB trống và trên DB của phiên bản cũ đều thành công; chèn `status = 'abc'` bị từ chối | M | — |
| R2-03 | Vòng duyệt đầy đủ | `cp/api/jobs_baselines.go`, `cp/db/`, `web/components/VisualDiffViewer.tsx` | Thêm quyết định `rejected` có ghi chú; bảng `reviews(job_id, decision, reviewer_id, note)`; run có trạng thái duyệt riêng (`unreviewed` / `approved` / `rejected`) tách khỏi kết quả chạy; chặn người kích hoạt tự duyệt là tuỳ chọn | Từ chối một ảnh lệch → run giữ `failed`, lịch sử ghi người và lý do; JUnit phân biệt "chưa duyệt" và "đã từ chối" | M | R2-01 |
| R2-04 | Baseline theo nhánh | `cp/db/`, `cp/api/suites_runs.go`, `cp/api/jobs_baselines.go` | Khoá baseline `(suite, shard, branch)`; tra cứu theo nhánh rồi lùi về nhánh mặc định của suite; duyệt trên nhánh tính năng chỉ ghi cho nhánh đó; API "promote nhánh" khi merge | Test: duyệt trên `feature/x` không đổi kết quả run trên `main`; run đầu của nhánh mới so với baseline của `main` | L | R2-01 |
| R2-05 | Nhiều điểm chụp có tên trong một job (BUG-15) | `wk/executor.ts`, `cp/db/`, `cp/api/jobs_baselines.go`, `web/components/VisualDiffViewer.tsx` | Bảng `job_checkpoints(job_id, name, actual_key, diff_key, diff_pixels, ...)`; baseline theo `(shard, checkpoint)`; job `visual_diff` khi có ít nhất một điểm lệch | Đưa T6 thành test: 2 bước `screenshot` → 2 điểm chụp, 2 baseline, duyệt riêng từng điểm | L | R2-01 |
| R2-06 | Cổng chất lượng cho CI (BUG-13, SEC-08) | `cp/api/ops_webhooks.go`, `cp/junit/junit.go`, `cp/auth/auth.go`, `web/components/CiSnippetModal.tsx` | Token máy theo suite (băm trong DB, xoay được); `GET /v1/runs/{id}/wait?timeout=` trả khi run kết thúc; JUnit có `<skipped>`; chữ ký webhook kèm dấu thời gian; đoạn mẫu CI có bước chờ và thoát mã khác 0 khi hỏng | E2E: workflow mẫu kích hoạt → chờ → tải JUnit bằng token máy → job CI đỏ khi có ảnh lệch. Phát lại request cũ quá 5 phút → 401 | M | R1-02 |
| R2-07 | Tách tầng control plane và quan sát được (DEBT-03, DEBT-05, DEBT-08) | toàn bộ `cp/api/`, gói mới `cp/store/`, `cp/service/` | `sqlc` hoặc tầng repository cho truy vấn; service cho nghiệp vụ run/baseline; `log/slog` JSON kèm mã yêu cầu; middleware log truy cập; `/metrics` Prometheus (độ sâu hàng đợi, tuổi job, số giao lại, thời lượng job, độ trễ webhook); xử lý mọi lỗi đang bị bỏ qua; tách `/healthz` và `/readyz` (có kiểm MinIO) | 0 chỗ gán lỗi cho `_` ngoài `defer`; 0 chỗ trả `err.Error()` cho mã 500; `golangci-lint` xanh trong CI; mỗi yêu cầu có 1 dòng log | L | R2-02 |
| R2-08 | Tài khoản và phiên (SEC-06, SEC-07) | `cp/api/handlers.go`, `cp/auth/auth.go`, `cp/db/`, `web/lib/api.ts`, `web/app/page.tsx` | API quản lý người dùng cho `owner` (mời, đổi vai trò, khoá); refresh token trong DB, xoay vòng, phát hiện dùng lại; access token 15 phút; vé SSE dùng một lần; giới hạn tần suất nhóm `auth`; `MaxBytesReader`; CORS theo danh sách | Test: refresh token cũ dùng lại → 401 và thu hồi cả chuỗi; đổi vai trò có hiệu lực trong ≤ 15 phút; lần đăng nhập thứ 11 trong 1 phút → 429 | M | R2-02 |
| R2-09 | Tái cấu trúc giao diện (BUG-20, DEBT-04) | `web/app/`, `web/components/`, `web/lib/` | Route `/runs/[id]`, `/runs/[id]/jobs/[jobId]`, `/suites/[id]`; thư viện dữ liệu (TanStack Query hoặc SWR) với vô hiệu hoá theo sự kiện SSE có gộp nhịp; xử lý lỗi thống nhất (toast); vẽ khung vùng che lên ảnh; ô `attribute`; hiện ngưỡng của suite; bỏ nút demo khỏi suite thường; trang hiển thị và xoay secret; ESLint | Chia sẻ được liên kết tới một ảnh lệch; run 24 shard tạo ≤ 10 yêu cầu tải lại; mỗi handler có nhánh lỗi hiển thị; `page.tsx` dưới 200 dòng; component test cho luồng làm mới token | L | R1-02 |
| R2-10 | Ổn định ảnh và ngữ nghĩa bước (BUG-12, BUG-16, BUG-22) | `wk/executor.ts`, `wk/visual.ts`, `cp/matrix/expander.go`, `web/components/SuiteBuilderModal.tsx` | Cấu hình theo suite: `waitUntil`, dừng ở lỗi đầu, coi 4xx là hỏng, coi lỗi console là hỏng; chờ font (`document.fonts.ready`); ngưỡng `maxDiffPixels` và ngưỡng màu; khác kích thước là tín hiệu riêng; assertion có chờ và có chế độ khớp chính xác; thời lượng cộng mọi lần thử; không thử lại `visual_diff` theo mặc định | Đưa T1, T2 thành test: trang trắng cao thêm → `visual_diff`; khối 70×70 đổi màu với `maxDiffPixels = 1000` → `visual_diff`. `durationMs` ≥ tổng các lần thử | M | R1-06 |
| R2-11 | Lưu giữ và dọn dẹp (DEBT-10) | `cp/api/`, tệp mới `cp/api/retention.go` | Chính sách theo suite: giữ N ngày ảnh của run; tiến trình dọn xoá đối tượng S3 và đánh dấu; xoá suite xoá tiền tố S3 (bất đồng bộ); dọn `worker_heartbeats` quá 24 giờ; phân trang cho audit và deliveries | Test: run quá hạn → đối tượng `runs/{id}/` không còn, bản ghi DB còn và giao diện báo "ảnh đã hết hạn"; baseline không bị xoá | M | R2-01 |
| R2-12 | Kiểm thử phần lõi (DEBT-07, DEBT-11) | `apps/worker/tests/`, `cp/api/integration_test.go`, tệp schema chung | Test đầu-cuối control plane → JetStream → worker thật trong CI; test hỗn loạn: giết worker giữa job; schema JSON chung cho `JobMessage` và báo cáo, sinh kiểu cho cả hai ngôn ngữ hoặc test hợp đồng bằng dữ liệu mẫu dùng chung; ngưỡng bao phủ trong CI | Test "giết worker" xanh: job hoàn tất đúng 1 lần ở worker khác; đổi tên một trường ở một phía làm CI đỏ | M | R1-04, R1-05 |

### Đợt 3 — Tính năng nâng tầm

| Mã | Mục tiêu | Tệp / vùng bị ảnh hưởng | Cách làm | Tiêu chí hoàn thành | Cỡ | Phụ thuộc |
|---|---|---|---|---|:-:|---|
| R3-01 | Tích hợp GitHub: check trên pull request | gói mới `cp/github/`, `cp/api/` | GitHub App: nhận sự kiện `pull_request`, kích hoạt run theo nhánh, đăng Check Run với số ảnh lệch và liên kết tới trang duyệt; duyệt xong cập nhật check thành đạt | Pull request mẫu có check đỏ khi lệch, chuyển xanh sau khi duyệt trên dashboard, không cần chạy lại | L | R2-03, R2-04, R2-06 |
| R3-02 | So ảnh thông minh hơn | `wk/visual.ts`, `cp/db/`, giao diện | Gom điểm ảnh lệch thành vùng (thành phần liên thông), hiển thị danh sách vùng; ngưỡng theo vùng; vùng bỏ qua vẽ tay trên giao diện lưu thành toạ độ hoặc selector; tuỳ chọn so sánh cảm nhận (SSIM) cho ảnh có khử răng cưa khác nhau giữa các máy | Bộ ảnh mẫu có nhãn: tỉ lệ báo động giả và bỏ sót được đo và ghi trong tài liệu, tốt hơn cấu hình hiện tại trên cùng bộ ảnh | L | R2-05, R2-10 |
| R3-03 | Đa trình duyệt và giả lập thiết bị | `wk/executor.ts`, `apps/worker/src/index.ts`, `cp/matrix/expander.go`, giao diện | Thêm trục `browser` (chromium/firefox/webkit) và `device` (bộ mô tả thiết bị của Playwright: DPR, user agent, touch) vào ma trận; consumer riêng theo trình duyệt để worker chuyên biệt | Suite mẫu chạy 3 trình duyệt × 2 thiết bị, baseline tách theo từng tổ hợp | L | R2-01 |
| R3-04 | Dự án và đa tổ chức | `cp/db/`, `cp/auth/`, toàn bộ `cp/api/`, giao diện | Thực thể `projects`, thành viên theo dự án với vai trò riêng; mọi truy vấn lọc theo dự án; khoá API theo dự án; tiền tố S3 theo dự án; sự kiện SSE lọc theo dự án | Test: người dùng của dự án A nhận 404 với mọi tài nguyên của dự án B, kể cả ảnh và sự kiện SSE | L | R2-07, R2-08 |
| R3-05 | Tự co giãn worker theo hàng đợi | `cp/api/` (metrics), tài liệu triển khai mới | Xuất metrics độ sâu và tuổi hàng đợi; ví dụ cấu hình KEDA (bộ co giãn NATS JetStream) cho Kubernetes; worker tắt êm khi bị thu hồi | Tài liệu và manifest mẫu; thử tải: 200 job → số worker tăng rồi giảm về tối thiểu, không job nào chạy trùng | M | R1-04, R2-07 |
| R3-06 | Hỗ trợ gỡ lỗi khi hỏng | `wk/executor.ts`, `cp/db/`, giao diện | Ghi trace Playwright và ảnh DOM khi job hỏng (giữ theo chính sách lưu giữ); liên kết mở trace viewer; lưu ảnh của từng lần thử cho job flaky | Job hỏng có nút tải trace; job flaky xem được ảnh của lần thử hỏng | M | R2-11 |
| R3-07 | Phân tích flaky và cách ly | `cp/api/suites_runs.go`, giao diện | Tỉ lệ flaky theo cửa sổ thời gian; tự đề xuất cách ly shard vượt ngưỡng (kết quả không làm hỏng run nhưng vẫn được báo cáo); xu hướng thời lượng và cảnh báo khi p95 tăng | Shard flaky 3/10 lần gần nhất được gắn nhãn; cách ly bật/tắt được và ghi audit | M | R2-07 |
| R3-08 | Định nghĩa suite dưới dạng mã | `cp/api/`, công cụ CLI mới | Tệp `specwatch.yml` trong repo của ứng dụng được kiểm thử; CLI `specwatch run` đẩy định nghĩa kèm commit, chờ kết quả; suite có phiên bản theo commit | Chạy được một suite hoàn toàn từ tệp trong repo, không cần tạo trước trên giao diện; định nghĩa của mỗi run xem lại được | L | R1-09, R2-06 |

## 4. Năm việc nên làm đầu tiên

1. **R1-01 + R1-02 — Chặn chuỗi SSRF và khoá secret, đăng ký, ảnh (SEC-01..04).** Đây là lỗ hổng duy nhất mà người ẩn danh khai thác được để lấy thông tin xác thực của hệ thống, đã tái hiện được khâu cốt lõi (T8). Mọi việc khác vô nghĩa nếu kết quả job và baseline có thể bị người ngoài ghi đè. Hai mục độc lập với phần còn lại nên làm được ngay.

2. **R1-03 — Ràng buộc trạng thái và idempotency cho `/start`, `/complete` (BUG-03).** Thay đổi nhỏ (vài mệnh đề `WHERE` và kiểm tra số dòng) nhưng vô hiệu hoá phần lớn hậu quả của giao trùng. Là điều kiện tiên quyết cho R1-04, R1-05, R1-07: sửa cách tiêu thụ hàng đợi trước khi phía nhận chịu được trùng lặp sẽ chỉ đổi lỗi này lấy lỗi khác.

3. **R1-04 + R1-05 — Tiêu thụ JetStream đúng và dọn job kẹt (BUG-01, BUG-02, BUG-04).** Hệ thống phân tán này hiện không đảm bảo một run luôn kết thúc. Một công cụ CI mà run có thể treo vĩnh viễn hoặc chạy trùng sẽ không được tin dùng. Đây cũng là phần mã hoàn toàn chưa có test.

4. **R1-06 + R1-07 — So ảnh "đóng khi lỗi", vùng che đúng toạ độ, bootstrap có kiểm soát (BUG-05, BUG-06, BUG-07).** Ba lỗi này làm sai chính kết quả kiểm thử: một cái báo đạt khi không so được, một cái báo lệch khi không có gì lệch, một cái lấy trang lỗi làm chuẩn. Cả ba đã tái hiện được (T3, T4, T5) nên có sẵn kịch bản để chuyển thành test hồi quy.

5. **R1-08 — Docker tái lập được và CI kiểm chứng đường chạy compose (BUG-14).** Đường chạy mà README hướng dẫn chưa từng được CI kiểm tra và có dấu hiệu không chạy được. Làm việc này sớm để mọi thay đổi ở các mục trên được kiểm chứng trên chính môi trường người dùng sẽ chạy, và để xác nhận hoặc bác bỏ BUG-14 bằng một lần build thật.

Sau năm việc này, nên đi tiếp theo thứ tự R1-09 → R2-02 → R2-01: mô hình baseline bất biến (R2-01) là nền cho hầu hết tính năng nghiệp vụ ở Đợt 2 và Đợt 3 (duyệt/từ chối, theo nhánh, nhiều điểm chụp, tích hợp pull request).

## 5. Giới hạn của lần phân tích này

| Hạng mục | Tình trạng |
|---|---|
| Unit test và integration test Go | Không chạy được: máy phân tích không có Go; chỉ đọc mã test |
| Integration test worker, E2E | Không chạy: cần MinIO / toàn hệ thống; Docker bị cấm theo quy định phân tích |
| `docker compose up --build`, build ba image | Không chạy; BUG-14 vì thế ở mức "cần kiểm chứng" |
| Hành vi NATS 2.10 sau khi hết `MaxDeliver` trên stream `WorkQueuePolicy`; mức gom message thực tế của `consume()` | Chưa quan sát trên server thật; BUG-02 và một phần BUG-04 nêu rõ cách kiểm chứng |
| Lịch sử chạy CI trên GitHub, tỉ lệ bao phủ README nêu | Không kiểm tra được (không gọi mạng, không chạy `go test -cover`) |
| Các kịch bản SEC-01 (khâu HTTP), BUG-03, BUG-08, BUG-09, BUG-10 | Kết luận từ đọc mã; chưa chạy trên hệ thống đầy đủ |
| Kiểm chứng T1–T8 | Chạy trên Chromium cài sẵn của máy (`/usr/bin/chromium`), không phải bản Chromium đi kèm Playwright; kết quả về toạ độ và số điểm ảnh có thể lệch nhỏ giữa các phiên bản trình duyệt, kết luận định tính không đổi |
