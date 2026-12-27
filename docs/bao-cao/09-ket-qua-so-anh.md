# SpecWatch — Kết quả nâng cấp: độ chính xác khi so ảnh

- **Ngày thực hiện:** 2026-12-27
- **Nhánh:** `feat/visual-accuracy`, tách từ `feat/observability` (pull request số 4)
- **Phạm vi:** BUG-12, BUG-16, BUG-20, BUG-22 trong lộ trình, kèm ảnh chụp giao diện cho README

## 1. Trước và sau

| Tình huống | Trước | Sau |
|---|---|---|
| Trang nền trắng dài thêm 50 % | 0 điểm lệch, đạt | Báo: đổi kích thước trang |
| Khối 70×70 đổi màu hoàn toàn (1280×800) | 0,48 %, đạt | Báo: 4.900 điểm, suite cho phép 5 |
| Giá đổi một chữ số | Khoảng 50 điểm, 0,005 %, đạt | Báo |
| Dấu chấm thành dấu phẩy, chữ 12px | Đạt | Báo |
| Nền trắng ngả xám `#f9fafb` | 0 điểm lệch, đạt | Báo |
| Trang trả 404 hoặc 403 | Coi là mở thành công | Hỏng, trừ khi bước khai báo mã đó |
| Mong `9.00`, trang hiện `$19.00` | Đạt vì chứa chuỗi con | Có tuỳ chọn so khớp chính xác |
| Trang giữ kết nối mở | Bước mở trang hết hạn sau 20 giây | Chạy tiếp sau tối đa 10 giây chờ |
| Bước bấm nút hỏng | Các bước sau vẫn chạy, mỗi bước chờ hết hạn | Dừng ngay, ghi số bước bị bỏ qua |
| Giao diện không tải được dữ liệu | Hiện như không có gì | Hiện lỗi |

## 2. Vì sao dám đặt ngưỡng chặt

Đo trong đúng image của worker: 36 cặp ảnh chụp lại cùng một trang, từ hai trình duyệt khác nhau, giống nhau từng điểm ảnh. Vì không có nhiễu khi vẽ, dung sai rộng chỉ có tác dụng che lỗi thật.

Từ đó: tính cả điểm khử răng cưa, dung sai màu giảm từ 0,12 xuống 0,01, và suite mới cho phép tối đa 5 điểm lệch. Giới hạn phần trăm vẫn còn; vượt giới hạn nào trước thì báo theo giới hạn đó.

## 3. Những thay đổi khác

- Mỗi shard lệch ảnh nói rõ lý do, trên thẻ, trong màn hình so ảnh và trong JUnit.
- Vùng che đổi bề rộng tại chỗ (ví dụ ngày ngắn đi) không còn bị báo nhầm. Vùng che đã dời chỗ thì vẫn bị báo.
- Khẳng định (assertion) chờ tối đa 5 giây cho giá trị đúng, giảm kết quả chập chờn.
- Thời lượng job tính mọi lần thử, không chỉ lần cuối.
- Màn hình tạo suite có ô riêng cho từng loại bước. Trước đây một ô dùng chung cho hai trường và không có ô nhập tên thuộc tính.
- Bộ chọn vùng che nhập mỗi dòng một cái, nên bộ chọn có dấu phẩy không còn bị cắt.
- Nút "Inject Regression" chỉ hiện với suite demo. Trước đây suite thật cũng nhận tên nhánh và mã commit giả.
- Sự kiện thời gian thực được gộp nhịp 250 ms, run lớn không còn tạo hàng trăm yêu cầu.

## 4. Bằng chứng kiểm chứng

| Kiểm tra | Kết quả |
|---|---|
| Go: unit / integration | ĐẠT, 27 và 35 (thêm 1) |
| Worker: unit / integration | ĐẠT, 75 (thêm 4) và 9 (thêm 3); phần integration chạy trong image của worker |
| Web | ĐẠT, 19 (thêm 5) |
| `golangci-lint` | 0 vấn đề |
| E2E toàn hệ thống | ĐẠT; trang ổn định chụp lại không bị báo lệch dù đồng hồ vẫn chạy |
| Nâng cấp từ bản cũ | Dữ liệu và phiên đăng nhập giữ nguyên, suite cũ không có giới hạn điểm ảnh |

Bộ phát hiện tranh chấp dữ liệu (`-race`) và diễn tập nâng cấp chạy trước lượt sửa cuối. Lượt đó chỉ thêm một phép kiểm tra đầu vào phía Go và đổi giá trị mặc định của suite mới. CI chạy lại `-race`.

Lượt đọc mã độc lập nêu 8 điểm, cả 8 đã sửa. Hai điểm nặng: giới hạn 20 điểm ban đầu vẫn để lọt một số chữ số, và cách gộp vùng che ban đầu giấu mất thay đổi thật khi phần tử bị che dời chỗ.

## 5. Chưa làm

- Nhiều ảnh trong một kịch bản (BUG-15): chỉ ảnh cuối được so.
- `webhookSecret` chưa hiển thị trên giao diện, phải lấy qua API.
- So ảnh vẫn chạy trên luồng chính của worker: khoảng 0,3 giây với trang thường, 7 giây với trang cao 20.000 điểm ảnh. Trong lúc đó các job khác của worker phải chờ.
- Cách ly worker (SEC-10), baseline theo nhánh, tự dọn ảnh cũ.

## 6. Cần biết khi cập nhật

1. Các run đầu tiên có thể báo những khác biệt vốn đã có từ trước. Xem và duyệt một lần là đủ.
2. Suite nào cố ý chụp trang lỗi phải ghi mã trạng thái vào bước `goto`.
3. Suite cũ có giới hạn điểm ảnh bằng 0 (tắt). Nên đặt thành 5 cho suite có nội dung ổn định.
4. Cập nhật worker cùng lúc với control plane, vì worker cũ bỏ qua các tuỳ chọn mới.
5. Đổi image của worker (trình duyệt hoặc phông chữ mới) đồng nghĩa phải duyệt lại baseline.
