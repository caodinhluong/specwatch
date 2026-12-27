# SpecWatch — Kết quả nâng cấp: tài khoản và phiên đăng nhập

- **Ngày thực hiện:** 2026-12-27
- **Nhánh:** `feat/accounts-and-sessions`, tách từ `main` tại `1b36345` (sau khi gộp pull request số 2)
- **Phạm vi:** hạng mục R2-08 của lộ trình (SEC-06, SEC-07)

## 1. Trước và sau

| Tình huống | Trước | Sau |
|---|---|---|
| Đổi quyền hoặc cho nghỉ một người | Token cũ còn dùng được tới 24 giờ | Có hiệu lực ngay ở yêu cầu kế tiếp |
| Đăng xuất | Chỉ xoá token ở trình duyệt | Phiên bị huỷ trên máy chủ |
| Refresh token bị sao chép | Dùng được 7 ngày, không ai biết | Mỗi token dùng một lần; dùng lại token cũ thì phiên bị huỷ và ghi nhật ký |
| Thêm người, đổi vai trò | Sửa thẳng trong cơ sở dữ liệu | Tab **Team** cho owner |
| Quên mật khẩu | Không có cách xử lý | Owner tạo đường dẫn dùng một lần |
| Dò mật khẩu | Không giới hạn | 10 lần mỗi phút mỗi địa chỉ, 30 lần mỗi phút mỗi tài khoản |
| Token trên URL của luồng sự kiện | Có | Không còn |

## 2. Những gì đã đổi

- **Phiên:** mỗi lần đăng nhập là một dòng trong bảng `sessions`. Access token sống 15 phút và chỉ chứa mã phiên; vai trò luôn đọc từ cơ sở dữ liệu.
- **Tài khoản:** owner mời người dùng, đổi vai trò, khoá và mở lại. Người dùng tự chọn mật khẩu qua đường dẫn dùng một lần, sống 72 giờ, nên không ai khác biết mật khẩu đó. Luôn phải còn ít nhất một owner hoạt động.
- **Mật khẩu:** tối thiểu 12 ký tự. Đổi mật khẩu sẽ đăng xuất các trình duyệt khác.
- **Giới hạn tần suất:** áp dụng cho đăng nhập, đăng ký, đặt và đổi mật khẩu. Thời gian trả lời như nhau dù email có tồn tại hay không.
- **Giao diện:** tự làm mới token, kể cả khi mở nhiều tab. Máy chủ khởi động lại không còn làm người dùng bị đăng xuất. Luồng sự kiện tự nối lại và đóng khi phiên bị huỷ.

## 3. Bằng chứng kiểm chứng

### 3.1 Các bộ test, lần chạy cuối trên hạ tầng trống

| Bộ test | Kết quả |
|---|---|
| Go: unit | ĐẠT, 24 test |
| Go: integration với Postgres, NATS, MinIO thật | ĐẠT, 30 test (thêm 8); chạy lại với `-race` không thấy tranh chấp dữ liệu |
| Worker: unit / integration | ĐẠT, 71 và 6 |
| Web: test, kiểm kiểu, build | ĐẠT, 14 test (thêm 7) |
| E2E toàn hệ thống | ĐẠT: mời người dùng, đặt mật khẩu, tự làm mới token hết hạn, đổi tài khoản giữa hai tab, bị khoá thì văng ra ngay |

Hai lớp chống tranh chấp (đặt lại mật khẩu trong lúc đăng nhập, mất quyền owner giữa chừng) đã được thử bỏ ra trên một bản sao: test tương ứng báo đỏ.

### 3.2 Thử nâng cấp từ bản Đợt 1

Chạy file control plane của Đợt 1 để tạo dữ liệu, rồi khởi động bản này trên cùng cơ sở dữ liệu. Cả 6 migration chạy xong, 4 baseline giữ nguyên ảnh, 2 ảnh chờ duyệt vẫn duyệt được, token cũ bị từ chối.

### 3.3 Đánh giá độc lập

Lượt đọc mã độc lập nêu 10 điểm. Chín điểm đã sửa, đáng kể nhất:

- Tài khoản demo vẫn sống sau khi tắt chế độ demo. Nay chúng bị khoá và đăng xuất khi khởi động.
- Tab khác âm thầm chạy dưới tên người vừa đăng nhập. Nay các tab đổi theo nhau.
- Đường dẫn mời đã dùng dẫn vào ngõ cụt. Nay có lối về trang đăng nhập.
- Yêu cầu của một owner vừa mất quyền vẫn được ghi. Nay bị từ chối.

Điểm còn lại là đánh đổi được giữ nguyên, ghi ở mục 5.

## 4. Khác biệt so với lộ trình, có chủ đích

- Không làm "vé SSE dùng một lần". Giao diện đọc luồng sự kiện bằng `fetch` với tiêu đề `Authorization`, nên không cần vé và không còn token nào trên URL.
- Refresh token không lưu băm trong cơ sở dữ liệu. Token có chữ ký và mang số thế hệ của phiên; máy chủ so số này với bảng `sessions`. Hiệu quả tương đương, ít dữ liệu nhạy cảm hơn.
- Đổi vai trò có hiệu lực ngay, tốt hơn mục tiêu 15 phút.

## 5. Chưa làm

- Bộ đếm giới hạn nằm trong bộ nhớ từng tiến trình. Chạy nhiều bản control plane thì giới hạn nhân theo số bản.
- Ai điều khiển được vài địa chỉ mạng có thể dùng hết 30 lượt mỗi phút của một tài khoản và tạm chặn người đó đăng nhập. Phiên đang mở không bị ảnh hưởng. Bỏ giới hạn này thì lại mở đường dò mật khẩu từ nhiều địa chỉ.
- Chưa có xác thực hai lớp, đăng nhập một lần (SSO) hay gửi email mời.
- Token vẫn nằm trong `localStorage`. Phiên ngắn và thu hồi được giảm thiệt hại khi có lỗi XSS, nhưng không loại bỏ hẳn.
- Worker chưa được cách ly ở mức hệ điều hành (SEC-10), và chưa có số đo, log có cấu trúc (R2-07). Nên làm hai việc này trước khi mở cho người ngoài tổ chức.

## 6. Cần biết khi cập nhật

1. Mọi người phải đăng nhập lại một lần. Khi `AUTO_SEED=false`, ba tài khoản demo bị khoá; hãy có sẵn owner riêng (`BOOTSTRAP_OWNER_EMAIL`).
2. Nếu có reverse proxy, đặt `TRUSTED_PROXY_HOPS` bằng số proxy phía trước. Nếu không, mọi người dùng chung một giới hạn đăng nhập.
3. Ai gọi `GET /v1/events/stream?token=` phải chuyển sang tiêu đề `Authorization`.
4. Bản đặt sẵn `JWT_EXPIRES_IN_SEC` giữ giá trị cũ; nên bỏ đi để dùng mặc định 15 phút.
