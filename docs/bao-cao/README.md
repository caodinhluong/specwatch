# SpecWatch — Tóm tắt điều hành

- **Ngày phân tích:** 2026-12-26
- **Commit đã phân tích:** `c967799` (nhánh `main`, 2 commit, 61 file được theo dõi, khoảng 9.970 dòng không tính lock file)
- **Phạm vi đã đọc:** toàn bộ mã nguồn `apps/control-plane` (Go), `apps/worker` (TypeScript), `apps/web` (Next.js), test, Dockerfile, `docker-compose.yml`, `Makefile`, `.github/workflows/ci.yml`, `.env.example`, `README.md`, `docs/architecture.md`.

## Cập nhật sau Đợt 1 (2026-12-26)

Đợt 1 của lộ trình đã được thực hiện trên nhánh `fix/phase-1-hardening` (pull request số 1, đã gộp vào `main`): 41 tệp sửa, 19 tệp/thư mục mới. Tóm tắt, chi tiết ở [05-ket-qua-nang-cap-dot-1.md](05-ket-qua-nang-cap-dot-1.md):

| Hạng mục | Kết quả ngày 2026-12-26 |
|---|---|
| Go: unit + integration (`-tags=integration`), cả với `-race` | ĐẠT — 22 unit test + 13 integration test, 7/7 gói |
| Worker: unit / integration (Chromium + MinIO + NATS thật) | ĐẠT — 71/71 và 6/6 |
| Web: component test, typecheck, build | ĐẠT — 5/5 |
| E2E toàn hệ thống (control plane + worker + web, Chromium thật) | ĐẠT — 3 chặng |
| Kịch bản khai thác 12 bước (SEC-01..05, 09) | Trước: 10/12 thành công. Sau: 0/12 |
| Image Docker | Cả ba image build được trong CI; control plane và web đã chạy thử cục bộ |
| CI trên GitHub (pull request số 1) | ĐẠT — 5/5 job, gồm E2E toàn hệ thống |

Trong "5 vấn đề lớn nhất" bên dưới, vấn đề 1, 2, 3 và 5 đã được xử lý; vấn đề 4 xử lý phần bootstrap và kiểm tra trạng thái khi duyệt, phần sao chép S3 trong transaction đã được giải quyết ở Đợt 2 (R2-01). Dự án **vẫn chưa nên mở ra Internet**: còn thiếu giới hạn tần suất, xoay vòng refresh token, quản lý người dùng và cách ly worker (SEC-06, 07, 08, 10).

## Cập nhật Đợt 2 (2026-12-26)

Đã xong bốn hạng mục nền của Đợt 2: migration có phiên bản (R2-02), baseline bất biến (R2-01), vòng duyệt có từ chối (R2-03) và cổng CI (R2-06). Chi tiết, bằng chứng và phần còn lại: [06-ket-qua-nang-cap-dot-2.md](06-ket-qua-nang-cap-dot-2.md).

## Cập nhật tài khoản và phiên (2026-12-27)

Đã xong R2-08: phiên thu hồi được ngay, refresh token xoay vòng, quản lý người dùng cho owner, giới hạn tần suất đăng nhập. Chi tiết: [07-ket-qua-tai-khoan-va-phien.md](07-ket-qua-tai-khoan-va-phien.md).

## Cập nhật giám sát (2026-12-27)

Đã xong phần giám sát của R2-07: log JSON có mã yêu cầu, số đo Prometheus, tách `/healthz` và `/readyz`, lint trong CI. Chi tiết: [08-ket-qua-giam-sat.md](08-ket-qua-giam-sat.md).

## Cập nhật độ chính xác so ảnh (2026-12-27)

Đã xử lý các trường hợp thay đổi thật bị bỏ sót khi so ảnh, siết ngữ nghĩa các bước và sửa lỗi im lặng trên giao diện. Chi tiết: [09-ket-qua-so-anh.md](09-ket-qua-so-anh.md).

## Dự án giải bài toán gì

SpecWatch là hệ thống chạy kiểm thử hồi quy giao diện (visual regression) kết hợp kiểm thử chức năng E2E theo dữ liệu, dành cho nhóm QA/frontend. Người dùng khai báo một *suite* (danh sách bước Playwright dạng DSL + bảng dữ liệu + danh sách viewport); control plane viết bằng Go nhân chéo `dòng dữ liệu × viewport` thành các *shard*, đẩy vào NATS JetStream; worker Node.js mở Chromium, chạy các bước, chụp ảnh toàn trang, so với ảnh gốc (baseline) trên MinIO bằng `pixelmatch`, rồi báo kết quả về. Người duyệt xem ảnh lệch trên bảng điều khiển Next.js và duyệt ảnh mới thành baseline (có đánh số phiên bản và hoàn tác).

## Trạng thái thực tế

| Hạng mục | Kết quả kiểm chứng ngày 2026-12-26 |
|---|---|
| Worker: `npm run typecheck`, `npm run build`, `npm test` | ĐẠT — 4/4 unit test |
| Web: `npm run typecheck`, `npm test`, `next build` | ĐẠT — 4/4 component test, build tĩnh 2 route |
| Go: `go test` (9 unit test + 3 integration test đếm được trong mã) | KHÔNG CHẠY ĐƯỢC — máy không có Go, không được dùng Docker |
| Integration worker (`test:int`), E2E, `docker compose up` | KHÔNG CHẠY — cần MinIO/Postgres/NATS |
| Harness cục bộ tự viết (Chromium thật + storage giả trong RAM) | Đã chạy, xác nhận 8 hành vi nêu trong báo cáo 04 |

Dự án là bản demo portfolio chạy được luồng chính, **chưa an toàn để mở ra Internet** và có nhiều kẽ hở về độ tin cậy khi worker/hàng đợi gặp sự cố.

## 5 điểm mạnh thật

1. Tổng hợp trạng thái run dùng `SELECT ... FOR UPDATE` rồi đếm lại từ bảng job, đúng với mức cô lập READ COMMITTED (`apps/control-plane/internal/api/jobs_baselines.go:93-150`).
2. Đánh số phiên bản baseline được tuần tự hoá bằng `pg_advisory_xact_lock` theo `(suiteId, shardKey)` (`jobs_baselines.go:298-307`).
3. Bộ mở rộng ma trận gọn, thuần hàm, nội suy `{{var}}` nghiêm ngặt, có unit test (`internal/matrix/expander.go:113-195`).
4. So ảnh không sập khi kích thước khác nhau và có che vùng động áp lên cả hai ảnh (`apps/worker/src/visual.ts:26-115`).
5. JWT HS256, scrypt, HMAC tự viết ngắn gọn, so sánh hằng thời gian, phân quyền 4 bậc bằng middleware (`internal/auth/auth.go`).

## 5 vấn đề lớn nhất

1. **Chuỗi SSRF/đọc file cục bộ không cần quyền:** đăng ký công khai được cấp `reviewer` → kích hoạt run với `targetOverrideUrl` tuỳ ý → worker mở cả `file://` → ảnh chụp được phục vụ công khai qua `/v1/artifacts/*` (SEC-01).
2. **Ngữ nghĩa giao nhận job sai:** `AckWait` 90 giây nhưng không gửi tín hiệu "đang xử lý", client `consume()` kéo message về bộ đệm không giới hạn, `/start` và `/complete` không kiểm tra trạng thái → chạy trùng, ghi đè kết quả đã duyệt; không có cơ chế dọn job kẹt (BUG-01..04).
3. **So ảnh "mở khi lỗi":** không tải được baseline thì job vẫn `passed` (BUG-05); toạ độ vùng che lệch khi trang đã cuộn (BUG-06).
4. **Tính toàn vẹn baseline yếu:** baseline đầu tiên tự sinh kể cả khi job thất bại, do worker ghi thẳng lên S3; duyệt không kiểm tra trạng thái; sao chép S3 nằm trong transaction DB (BUG-07..09).
5. **Đường chạy Docker chưa được kiểm chứng:** image Playwright `v1.50.0` lệch với `playwright` 1.66.1 trong lock file, Dockerfile không sao chép lock file, CI không build image (BUG-14).

## Mục lục

| Tài liệu | Nội dung |
|---|---|
| [01-nghiep-vu.md](01-nghiep-vu.md) | Bài toán, vai trò, mô hình miền, quy trình, máy trạng thái, quy tắc BR-xx, công thức có ví dụ số |
| [02-kien-truc.md](02-kien-truc.md) | Thành phần, schema vật lý, danh mục API, luồng kỹ thuật, tương tranh, bảo mật, frontend, vận hành, ADR |
| [03-cong-nghe.md](03-cong-nghe.md) | Bảng công nghệ kèm phiên bản, cách dùng, kiểm thử, CI/CD, biến môi trường |
| [04-danh-gia-va-lo-trinh-nang-cap.md](04-danh-gia-va-lo-trinh-nang-cap.md) | Đối chiếu README ↔ mã, danh sách lỗi/rủi ro, nợ kỹ thuật, lộ trình 3 đợt, top 5 việc đầu tiên |
| [05-ket-qua-nang-cap-dot-1.md](05-ket-qua-nang-cap-dot-1.md) | Kết quả Đợt 1: những gì đã đổi, bằng chứng kiểm chứng trước/sau, khác biệt so với lộ trình, phần chưa làm, lưu ý khi cập nhật |
| [06-ket-qua-nang-cap-dot-2.md](06-ket-qua-nang-cap-dot-2.md) | Kết quả Đợt 2, phần nền: migration, baseline bất biến, vòng duyệt, cổng CI |
| [07-ket-qua-tai-khoan-va-phien.md](07-ket-qua-tai-khoan-va-phien.md) | Kết quả phần tài khoản, phiên đăng nhập, giới hạn tần suất |
| [08-ket-qua-giam-sat.md](08-ket-qua-giam-sat.md) | Kết quả phần giám sát: log, số đo, kiểm tra sẵn sàng, lint |
| [09-ket-qua-so-anh.md](09-ket-qua-so-anh.md) | Kết quả nâng cấp độ chính xác khi so ảnh |
