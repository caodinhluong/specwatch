# SpecWatch — Kết quả nâng cấp Đợt 2 (phần nền)

- **Ngày thực hiện:** 2026-12-26
- **Nhánh:** `feat/phase-2-baselines-and-review`, tách từ `main` tại `5978ac3` (sau khi gộp Đợt 1)
- **Phạm vi:** bốn trong mười hai hạng mục của Đợt 2: R2-01, R2-02, R2-03, R2-06

## 1. Tóm tắt

| Mã | Hạng mục | Trạng thái |
|---|---|---|
| R2-02 | Migration có phiên bản và ràng buộc dữ liệu | Xong |
| R2-01 | Baseline bất biến và con trỏ phiên bản | Xong |
| R2-03 | Vòng duyệt: duyệt, từ chối kèm lý do, lịch sử | Xong |
| R2-06 | Cổng chất lượng cho CI | Xong, trừ chữ ký webhook gửi đi (xem mục 5) |
| R2-04, R2-05, R2-07 đến R2-12 | Các mục còn lại | Chưa làm |

## 2. Những gì đã đổi

### 2.1 Migration có phiên bản

- Schema tách thành các tệp SQL đánh số trong `apps/control-plane/internal/db/migrations`, nhúng vào file chạy và ghi nhận trong bảng `schema_migrations`.
- Tệp đầu tiên là schema cũ, nên cơ sở dữ liệu của bản trước và cơ sở dữ liệu trống đi cùng một đường.
- Cột trạng thái, vai trò và định dạng webhook có ràng buộc `CHECK`. Giá trị lạ do bản cũ lưu được đưa về giá trị an toàn trước (trạng thái lạ thành `failed`, vai trò lạ thành `viewer`).

### 2.2 Baseline bất biến

- Ảnh lưu theo mã băm nội dung và không bao giờ bị ghi đè. `baseline_versions` là lịch sử, `visual_baselines.current_version` là con trỏ, có khoá ngoại bảo đảm phiên bản được trỏ tới tồn tại.
- Mỗi job ghi lại phiên bản baseline nó đã so sánh. Mở run cũ sẽ thấy đúng ảnh đã dùng lúc đó.
- Chỉ duyệt được job `visual_diff`, và chỉ khi baseline chưa đổi kể từ lúc so sánh. Ngược lại, API trả 409.
- Khôi phục phiên bản cũ chỉ là dời con trỏ. Không còn lời gọi S3 nào nằm trong transaction.
- Duyệt hàng loạt bỏ qua ảnh đã bị từ chối, và báo lại những ảnh không duyệt được thay vì hỏng cả lô.
- Quyết định duyệt, từ chối và khôi phục được ghi nhật ký trong cùng transaction.

### 2.3 Vòng duyệt

- Thêm `POST /v1/jobs/:id/reject`, bắt buộc có ghi chú. Run giữ trạng thái `failed`.
- Bảng `job_reviews` giữ mọi quyết định. Người duyệt được đổi ý, cả hai lần đều còn trong lịch sử.
- Run có trạng thái duyệt riêng: `unreviewed`, `rejected`, `approved`.
- Ảnh đã duyệt giữ nguyên tỉ lệ khác biệt làm bằng chứng. Trước đây con số này bị đưa về 0.

### 2.4 Cổng CI

- Token máy theo từng suite, do admin tạo, chỉ hiện một lần, chỉ lưu mã băm, thu hồi được.
- `POST /v1/ci/runs` kích hoạt, `GET /v1/ci/runs/:id?wait=` chờ kết quả, `GET /v1/ci/runs/:id/junit.xml` tải báo cáo.
- Giao diện sinh sẵn workflow GitHub Actions: kích hoạt, chờ, tải JUnit và báo hỏng nếu có shard chưa đạt.
- JUnit tách "chờ duyệt" khỏi "đã từ chối". Shard bị huỷ hoặc chưa chạy được ghi là `skipped`; trước đây chúng hiện như test đã đạt.
- Webhook CI cũ phải ký kèm dấu thời gian, yêu cầu cũ hơn 5 phút bị từ chối.

### 2.5 Giao diện

- Thanh duyệt có ô ghi chú, nút từ chối và quyết định đang có hiệu lực. Nhãn trạng thái duyệt hiện ở danh sách run và từng shard.
- Lỗi khi duyệt hàng loạt, chạy lại và huỷ run nay hiện ra; trước đây bị nuốt.
- Shard đã đạt hiện ảnh chụp thật thay cho ảnh so khác biệt trắng mờ.

## 3. Bằng chứng kiểm chứng

### 3.1 Các bộ test, lần chạy cuối trên hạ tầng trống

| Bộ test | Kết quả |
|---|---|
| Go: unit | ĐẠT, 22 test |
| Go: integration với Postgres, NATS, MinIO thật | ĐẠT, 22 test (thêm 9); chạy lại với `-race` không thấy tranh chấp dữ liệu |
| Worker: unit / integration với Chromium thật | ĐẠT, 71 và 6 |
| Web: component test, kiểm kiểu, build | ĐẠT, 7 test (thêm 2) |
| E2E toàn hệ thống | ĐẠT, 3 chặng |

Các tiêu chí của lộ trình đều có test:

- 10 lần duyệt đồng thời cùng một job tạo đúng 1 phiên bản, 9 lần còn lại nhận 409.
- Duyệt job của run cũ sau khi baseline đổi trả 409. Run cũ vẫn trỏ tới ảnh baseline đã dùng.
- Duyệt đơn, duyệt hàng loạt và khôi phục chạy đồng thời trên 6 shard không gây khoá chéo, ảnh của mọi phiên bản đều khớp.
- Cơ sở dữ liệu trống, cơ sở dữ liệu bản cũ và bốn tiến trình khởi động cùng lúc đều migrate thành công; `status = 'abc'` bị từ chối.
- Yêu cầu webhook cũ quá 5 phút trả 401.
- E2E chạy đúng đoạn lệnh mà giao diện sinh ra: thoát với mã 1 khi còn thay đổi chưa duyệt, mã 0 sau khi khôi phục baseline.

### 3.2 Thử nâng cấp từ bản trước

Chạy file control plane của Đợt 1 để tạo baseline và ảnh khác biệt chờ duyệt, rồi khởi động bản mới trên cùng cơ sở dữ liệu. Bốn baseline giữ nguyên ảnh, run mới đạt 4/4. Lần thử này cho thấy ảnh chờ duyệt từ trước bị từ chối oan. Migration đã được bổ sung để xử lý, và ngày 2026-12-27 đã thử lại bằng file chạy của Đợt 1: baseline giữ nguyên, ảnh chờ duyệt duyệt được.

### 3.3 Đánh giá độc lập

Một lượt đọc mã độc lập nêu 1 lỗi mức trung bình và 6 lỗi mức thấp, cả bảy đã sửa:

- "Duyệt tất cả" có thể đè lên một lượt từ chối xảy ra cùng lúc.
- Worker đã mất quyền giữ job vẫn nộp được kết quả so với baseline cũ.
- Job đang chạy lúc nâng cấp không bao giờ duyệt được.
- Run có job mang trạng thái lạ bị kẹt ở `running`.
- Thứ tự khoá khi đánh dấu đã gửi có thể gây khoá chéo với lệnh huỷ.
- Giao diện có thể hiện nhầm run hoặc hiện lỗi duyệt ở nhầm shard.

Lỗi thứ nhất, thứ hai và thứ tư có test riêng.

## 4. Khác biệt so với lộ trình, có chủ đích

- Không dùng `golang-migrate` hay `goose`. Phần cần thiết chỉ khoảng 60 dòng với thư viện chuẩn và pgx.
- Con trỏ là `(suite_id, shard_key, current_version)` thay cho `current_version_id`. Khoá ngoại ghép cho cùng bảo đảm mà không thêm cột.
- Đường chờ kết quả nằm ở `/v1/ci/runs/:id?wait=`, không phải `/v1/runs/:id/wait`, để token máy không chạm tới API của người dùng.
- Bảng tên `job_reviews`, lưu email người duyệt giống các bảng khác thay cho `reviewer_id`.

## 5. Chưa làm hoặc chưa kiểm chứng

- Webhook gửi đi vẫn ký theo kiểu cũ (không có dấu thời gian) và secret của nó vẫn lưu rõ trong cơ sở dữ liệu. Đổi chữ ký sẽ làm hỏng bên nhận, nên cần quyết định riêng.
- Ảnh baseline không còn được tham chiếu chưa có cơ chế dọn (R2-11).
- Workflow mẫu đã chạy bằng `bash` trên máy cục bộ, chưa chạy trong một pull request GitHub thật.
- Dự án vẫn chưa nên mở ra Internet: còn thiếu giới hạn tần suất, xoay vòng refresh token và quản lý người dùng (R2-08).

## 6. Cần biết khi cập nhật một bản đang chạy

1. Sao lưu cơ sở dữ liệu trước. Migration chỉ đi tới: bản cũ không chạy được trên schema mới.
2. Dừng mọi control plane bản cũ trước khi khởi động bản mới.
3. Nơi gọi `POST /v1/webhooks/ci` phải gửi thêm `X-SpecWatch-Timestamp` và ký trên `<timestamp>.<body>`.
4. Ảnh khác biệt đang chờ duyệt vẫn duyệt được nếu baseline chưa đổi từ lúc job chạy. Trường hợp còn lại phải chạy lại.
5. JUnit đổi loại lỗi `VisualRegression` thành `VisualDiffUnreviewed` và `VisualDiffRejected`.

## 7. Bước tiếp theo đề xuất

1. R2-08: quản lý người dùng, xoay vòng refresh token, giới hạn tần suất đăng nhập. Đây là điều kiện để mở ra Internet.
2. R2-07 phần quan sát được: log có cấu trúc, số đo, tách kiểm tra sống và sẵn sàng.
3. R2-12: test giết worker giữa job và test hợp đồng message giữa Go và TypeScript.
4. R2-04: baseline theo nhánh, dựa trên con trỏ vừa có.
