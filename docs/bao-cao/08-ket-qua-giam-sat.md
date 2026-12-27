# SpecWatch — Kết quả nâng cấp: giám sát

- **Ngày thực hiện:** 2026-12-27
- **Nhánh:** `feat/observability`, tách từ `main` tại `66aeb93` (sau khi gộp pull request số 3)
- **Phạm vi:** phần giám sát của R2-07 (DEBT-05), kèm chỉnh CI

## 1. Trước và sau

| Tình huống | Trước | Sau |
|---|---|---|
| Người dùng báo lỗi | Dòng log rời, khó ghép với yêu cầu | Mỗi yêu cầu có mã, trả về trong `X-Request-Id`; tìm mã đó là ra nguyên nhân |
| Worker chết, hàng đợi ứ | Phải mở giao diện mới thấy | Có số đo và biểu thức cảnh báo sẵn trong README |
| Kiểm tra sức khoẻ | Một địa chỉ trộn "còn sống" với "dùng được", bỏ sót kho ảnh | `/healthz` cho tiến trình, `/readyz` cho Postgres, NATS và kho ảnh |
| Mất kết nối giữa một truy vấn | Danh sách bị cắt cụt vẫn trả về như đủ | Báo lỗi |
| Dừng khi có người mở giao diện | Luồng sự kiện giữ tiến trình tới hết thời hạn 10 giây | Dừng ngay |

## 2. Những gì đã đổi

- **Log:** control plane và worker ghi mỗi dòng một đối tượng JSON, cùng tên trường. Log của worker luôn kèm `jobId` và `runId`. Không ghi tham số trên URL, token hay địa chỉ webhook.
- **Số đo:** `/metrics` cho Prometheus gồm yêu cầu HTTP, job, thời gian chờ và chạy, hàng đợi, worker, webhook, số lần đăng nhập bị chặn. Địa chỉ này chạy trên cổng riêng (`METRICS_ADDR`), mặc định tắt.
- **Lỗi bị bỏ qua:** linter chỉ ra 7 truy vấn không kiểm tra lỗi khi đọc dữ liệu. Đáng kể nhất là "chạy lại shard hỏng": mất kết nối giữa chừng thì chỉ chạy lại một phần mà không báo.
- **CI:** thêm `golangci-lint`, bật cache cho Go và npm, nâng các action khỏi Node 20.

## 3. Bằng chứng kiểm chứng

| Kiểm tra | Kết quả |
|---|---|
| Go: unit | ĐẠT, 27 test (thêm 3) |
| Go: integration | ĐẠT, 34 test (thêm 4); chạy lại với `-race` không thấy tranh chấp dữ liệu |
| Worker: unit / integration | ĐẠT, 71 và 6 |
| Web | ĐẠT, 14 test |
| E2E toàn hệ thống | ĐẠT |
| `golangci-lint` | 0 vấn đề, chạy cả với Go 1.23 như trên CI |
| `promtool` | Chấp nhận định dạng số đo và 6 biểu thức cảnh báo |
| Tắt MinIO, rồi tắt NATS khi đang chạy | `/readyz` 503, `/healthz` 200; bật lại thì tự phục hồi |
| Dừng khi có luồng sự kiện mở | 54 ms |
| Docker Compose đầy đủ | Các dịch vụ lên, số đo đọc được trong mạng Compose, không đọc được từ máy chủ |
| Nâng cấp từ bản trên `main` | Dữ liệu giữ nguyên, phiên đăng nhập cũ vẫn dùng được |

Lượt đọc mã độc lập nêu 8 điểm, không có lỗi nặng; cả 8 đã sửa. Đáng kể nhất: thời gian chờ từng tính cả lúc job đang chạy ở worker trước, và lỗi bị mất dấu khi phía gọi bỏ đi giữa chừng.

## 4. Khác biệt so với lộ trình, có chủ đích

- Số đo được ghi bằng khoảng 130 dòng mã riêng thay vì thư viện Prometheus, theo hướng ít phụ thuộc của dự án.
- Worker không có cổng số đo. Hoạt động của worker thấy được qua control plane.
- Một số chỗ vẫn bỏ qua lỗi khi mã hoá JSON từ kiểu dữ liệu nội bộ, vì phép này không thể thất bại với các kiểu đó.

## 5. Chưa làm

- **Tách tầng (DEBT-03):** SQL và nghiệp vụ vẫn nằm chung trong gói `api`. Việc này không đổi gì với người dùng, nên để tới khi có tính năng cần tới.
- Chưa có bảng Grafana, tệp cấu hình Prometheus mẫu hay truy vết phân tán (OpenTelemetry).
- Log của giao diện web vẫn theo định dạng mặc định của Next.js.

## 6. Cần biết khi cập nhật

1. Log đổi sang JSON và ghi ra stdout; công cụ nào đang đọc định dạng cũ phải sửa theo.
2. Muốn lấy số đo thì đặt `METRICS_ADDR`. Cổng này không có đăng nhập, đừng mở ra ngoài.
3. `/health` giữ nguyên. Nên chuyển bộ cân bằng tải sang `/readyz`.
