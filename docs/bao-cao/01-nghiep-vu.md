# SpecWatch — Báo cáo nghiệp vụ

> **Cập nhật 2026-12-26 — đã thực hiện Đợt 1 và một phần Đợt 2.** Nội dung dưới đây mô tả mã tại commit `c967799`. Những phần đã thay đổi sau đó (chặn SSRF, secret bắt buộc, URL ảnh có chữ ký, máy trạng thái job có lease, reaper, proxy egress ở worker, so ảnh đóng khi lỗi, bootstrap baseline ở control plane, Docker/CI) được ghi trong [05-ket-qua-nang-cap-dot-1.md](05-ket-qua-nang-cap-dot-1.md). Đợt 1 đã gộp vào `main` (pull request số 1). Baseline bất biến, migration có phiên bản, vòng duyệt và cổng CI được ghi trong [06-ket-qua-nang-cap-dot-2.md](06-ket-qua-nang-cap-dot-2.md).

Phân tích tại commit `c967799`, ngày 2026-12-26. Mọi dẫn chứng là đường dẫn tương đối từ gốc dự án. Để gọn, tiền tố `cp/` thay cho `apps/control-plane/internal/`, `wk/` thay cho `apps/worker/src/`, `web/` thay cho `apps/web/src/`.

## 1. Bối cảnh và bài toán

### 1.1 Bài toán thực tế

Một thay đổi CSS hoặc component dùng chung có thể làm vỡ bố cục ở những trang mà người sửa không mở ra xem. Kiểm thử chức năng E2E (bấm nút, kiểm tra chữ) không bắt được lỗi kiểu "nút lệch 28 px" hay "banner đẩy nội dung xuống". Ngành giải bài toán này bằng *visual regression testing*: chụp ảnh trang ở trạng thái đã biết là đúng (baseline), mỗi lần build chụp lại rồi so từng điểm ảnh; nếu lệch quá ngưỡng thì cần một người xem và quyết định "đây là lỗi" hay "đây là thay đổi có chủ đích, lấy ảnh mới làm baseline". Các sản phẩm thương mại cùng nhóm là Percy, Chromatic, Applitools; nhóm tự host có BackstopJS, Lost Pixel, Playwright `toHaveScreenshot`.

SpecWatch nhắm tới phiên bản tự host của bài toán đó, cộng thêm ba ý:

1. **Theo dữ liệu:** cùng một kịch bản chạy lặp cho nhiều dòng dữ liệu (gói cước, mã giảm giá...) và nhiều kích thước màn hình.
2. **Phân tán:** mỗi tổ hợp là một job độc lập trên hàng đợi, nhiều worker chạy song song.
3. **Có vòng duyệt:** ảnh lệch phải được người có quyền duyệt mới thành baseline, có lịch sử phiên bản và hoàn tác.

### 1.2 Người dùng mục tiêu

| Nhóm | Nhu cầu | Mã phục vụ |
|---|---|---|
| Kỹ sư QA / frontend viết suite | Khai báo bước, dữ liệu, viewport, vùng che | `web/components/SuiteBuilderModal.tsx`, `cp/api/suites_runs.go:113-360` |
| Người duyệt (QA lead, designer) | Xem ảnh lệch, duyệt hoặc hoàn tác baseline | `web/components/VisualDiffViewer.tsx`, `web/components/BaselinesView.tsx` |
| Pipeline CI | Kích hoạt run khi có commit, lấy báo cáo JUnit | `cp/api/ops_webhooks.go:217-272`, `cp/junit/junit.go` |
| Người vận hành | Theo dõi worker, webhook, nhật ký kiểm toán | `web/components/FleetWebhooksView.tsx` |

Hệ thống là **đơn tổ chức** (single-tenant): không có khái niệm tổ chức, dự án hay quyền theo suite. Mọi người dùng đã đăng nhập thấy mọi suite.

## 2. Vai trò và ma trận quyền

### 2.1 Các actor

| Actor | Cách xác thực | Nguồn |
|---|---|---|
| `viewer`, `reviewer`, `admin`, `owner` | JWT HS256 loại `access`, vai trò nằm trong claim `role` | `cp/auth/auth.go:22-43`, `:170-203` |
| Worker | Header `X-Worker-Token` (một token tĩnh dùng chung) | `cp/auth/auth.go:205-220` |
| Pipeline CI | Chữ ký HMAC-SHA256 toàn thân request, header `X-SpecWatch-Signature-256`, một secret toàn cục | `cp/api/ops_webhooks.go:224-228` |
| Khách ẩn danh | Không | — |
| Scheduler | Goroutine nội bộ, không qua HTTP | `cp/api/handlers.go:392-434` |

Thứ bậc: `viewer(1) < reviewer(2) < admin(3) < owner(4)`; `HasRole(actual, min)` đúng khi trọng số `actual ≥ min` (`cp/auth/auth.go:29-43`).

Hai điểm cần biết về cách cấp vai trò:

- Tự đăng ký qua `POST /v1/auth/register` luôn nhận vai trò **`reviewer`** (`cp/api/handlers.go:224`). Nghĩa là bất kỳ ai tới được API đều có quyền chạy suite, duyệt và hoàn tác baseline.
- Vai trò `admin` tồn tại trong thứ bậc nhưng **không có đường nào trong API hay seed để gán** (seed chỉ tạo `owner`, `reviewer`, `viewer` — `cp/demo/target.go:209-211`); cũng không có API quản lý người dùng hay đổi vai trò.

### 2.2 Ma trận quyền theo đúng router (`cp/api/handlers.go:30-104`)

Ký hiệu: ● được phép, ○ bị từ chối (401/403).

| Hành động | Endpoint | Ẩn danh | viewer | reviewer | admin | owner | Worker | CI (HMAC) |
|---|---|:-:|:-:|:-:|:-:|:-:|:-:|:-:|
| Kiểm tra sức khoẻ | `GET /health` | ● | ● | ● | ● | ● | ● | ● |
| Trang demo | `GET /demo-target` | ● | ● | ● | ● | ● | ● | ● |
| Đăng ký / đăng nhập / làm mới token | `POST /v1/auth/{register,login,refresh}` | ● | ● | ● | ● | ● | — | — |
| **Tải ảnh bất kỳ trong bucket** | `GET /v1/artifacts/*` | ● | ● | ● | ● | ● | ● | ● |
| Xem thông tin bản thân | `GET /v1/auth/me` | ○ | ● | ● | ● | ● | ○ | ○ |
| Luồng sự kiện SSE | `GET /v1/events/stream` | ○ | ● | ● | ● | ● | ○ | ○ |
| Xem suite, baseline, analytics, lịch sử webhook | `GET /v1/suites...` | ○ | ● | ● | ● | ● | ○ | ○ |
| Xem run, chi tiết run, JUnit XML | `GET /v1/runs...` | ○ | ● | ● | ● | ● | ○ | ○ |
| Xem đội worker | `GET /v1/workers` | ○ | ● | ● | ● | ● | ○ | ○ |
| Xem nhật ký kiểm toán | `GET /v1/audit-logs` | ○ | ● | ● | ● | ● | ○ | ○ |
| Kích hoạt run (kèm `targetOverrideUrl`, `varOverrides`) | `POST /v1/suites/{id}/runs` | ○ | ○ | ● | ● | ● | ○ | — |
| Huỷ run | `POST /v1/runs/{id}/cancel` | ○ | ○ | ● | ● | ● | ○ | ○ |
| Chạy lại shard hỏng | `POST /v1/runs/{id}/retry-failed` | ○ | ○ | ● | ● | ● | ○ | ○ |
| Duyệt một baseline | `POST /v1/jobs/{id}/approve-baseline` | ○ | ○ | ● | ● | ● | ○ | ○ |
| Duyệt toàn bộ ảnh lệch của run | `POST /v1/runs/{id}/approve-all-diffs` | ○ | ○ | ● | ● | ● | ○ | ○ |
| Hoàn tác baseline | `POST /v1/suites/{id}/baselines/{shardKey}/rollback` | ○ | ○ | ● | ● | ● | ○ | ○ |
| Tạo / sửa suite | `POST /v1/suites`, `PATCH /v1/suites/{id}` | ○ | ○ | ○ | ● | ● | ○ | ○ |
| Gửi webhook thử | `POST /v1/suites/{id}/webhooks/test` | ○ | ○ | ○ | ● | ● | ○ | ○ |
| Xem `webhookSecret` trong phản hồi suite | (trường trong `GET /v1/suites`) | ○ | ○ | ○ | ● | ● | ○ | ○ |
| Xoá suite | `DELETE /v1/suites/{id}` | ○ | ○ | ○ | ○ | ● | ○ | ○ |
| Kích hoạt run từ CI | `POST /v1/webhooks/ci` | ○ | — | — | — | — | ○ | ● |
| Báo bắt đầu / hoàn tất job, heartbeat | `POST /v1/internal/...` | ○ | ○ | ○ | ○ | ○ | ● | ○ |

Khác biệt so với README: README ghi `GET /v1/audit-logs` cần `Admin+`, mã cho `viewer` trở lên (`handlers.go:74`); README gộp `DELETE` vào `Admin`, mã yêu cầu `owner` (`handlers.go:96-99`).

Phía giao diện, nút bấm bị ẩn/khoá theo `canRole` (`web/lib/api.ts:226-236`), nhưng đó chỉ là tiện ích hiển thị; quyền thật do middleware Go quyết định.

## 3. Mô hình miền

### 3.1 Thuật ngữ

| Thuật ngữ | Nghĩa trong dự án | Nơi định nghĩa |
|---|---|---|
| Suite | Một bộ kiểm thử: URL gốc, các bước, dataset, viewport, vùng che, ngưỡng lệch, số lần thử lại, chu kỳ lịch, webhook | bảng `suites`, `cp/db/db.go:39-58` |
| Step | Một bước DSL: `action`, `target`, `value`, `expected`, `attribute`; 15 action được phép | `cp/matrix/expander.go:12-36` |
| Dataset row | Một dòng dữ liệu có `name` và `vars` (khoá → chuỗi) | `expander.go:38-41` |
| Viewport | `name`, `width`, `height`; mỗi chiều tối thiểu 200 | `expander.go:43-47`, `:152` |
| Shard | Một tổ hợp `dòng × viewport` sau khi mở rộng, đã nội suy biến | `expander.go:49-56` |
| Shard key | `slug(tên dòng) + "__" + slug(tên viewport)`; là khoá của baseline | `expander.go:184` |
| Run | Một lần chạy suite, gồm nhiều job | bảng `runs` |
| Job (job execution) | Bản ghi thực thi một shard trong một run | bảng `job_executions` |
| Attempt | Một lần thử trong cùng một job (tối đa `1 + maxRetries`) | `wk/executor.ts:485-515` |
| Flaky | Job thất bại ở lần thử đầu nhưng `passed` ở lần thử sau | `wk/executor.ts:496-501` |
| Baseline (canonical) | Ảnh gốc hiện hành của một shard key, khoá S3 `baselines/{suiteId}/{shardKey}.png` | `cp/api/jobs_baselines.go:309` |
| Baseline version | Bản lưu trữ đánh số `baselines/{suiteId}/{shardKey}/v{N}.png` | `jobs_baselines.go:310` |
| Bootstrap | Run đầu tiên chưa có baseline nên ảnh chụp tự trở thành `v1` | `wk/executor.ts:425-429`, `jobs_baselines.go:220-241` |
| Mask selector | CSS selector của vùng động cần loại khỏi phép so | `suites.mask_selectors_json` |
| Mask box | Hình chữ nhật thực tế của vùng che lúc chụp | `wk/visual.ts:4-10` |
| Diff threshold | Ngưỡng phần trăm điểm ảnh lệch cho phép của suite, mặc định 0,5 | `suites.diff_threshold_pct` |
| Promote / Approve | Lấy ảnh `actual` của một job làm baseline mới | `jobs_baselines.go:279-352` |
| Rollback | Chép một phiên bản cũ đè lên baseline hiện hành | `jobs_baselines.go:535-593` |

### 3.2 Sơ đồ thực thể

```mermaid
erDiagram
    USERS {
        uuid id PK
        text email UK
        text role
        text password_hash
    }
    SUITES {
        uuid id PK
        text slug UK
        text target_base_url
        jsonb steps_json
        jsonb dataset_json
        jsonb viewports_json
        jsonb mask_selectors_json
        real diff_threshold_pct
        int max_retries
        int schedule_interval_min
        text webhook_url
        text webhook_secret
    }
    RUNS {
        uuid id PK
        uuid suite_id FK
        uuid parent_run_id FK
        text trigger_source
        text status
        int total_jobs
        int passed_jobs
        int failed_jobs
        int visual_diffs_count
        int flaky_jobs
    }
    JOB_EXECUTIONS {
        uuid id PK
        uuid run_id FK
        uuid suite_id FK
        text shard_key
        text status
        int attempt_count
        bool is_flaky
        text baseline_s3_key
        text actual_s3_key
        text diff_s3_key
        real diff_ratio_pct
    }
    VISUAL_BASELINES {
        uuid id PK
        uuid suite_id FK
        text shard_key
        text s3_key
        int current_version
    }
    BASELINE_VERSIONS {
        uuid id PK
        uuid suite_id FK
        text shard_key
        int version_num
        text s3_key
        text approved_by
    }
    WEBHOOK_DELIVERIES {
        uuid id PK
        uuid suite_id FK
        uuid run_id FK
        text status
        int http_status
    }
    WORKER_HEARTBEATS {
        text worker_id PK
        int in_flight
        timestamptz last_seen_at
    }
    AUDIT_LOGS {
        uuid id PK
        text actor_email
        text action
        text target_id
    }
    SUITES ||--o{ RUNS : "có"
    RUNS ||--o{ JOB_EXECUTIONS : "gồm"
    RUNS ||--o{ RUNS : "chạy lại từ"
    SUITES ||--o{ JOB_EXECUTIONS : "thuộc"
    SUITES ||--o{ VISUAL_BASELINES : "sở hữu"
    SUITES ||--o{ BASELINE_VERSIONS : "lưu trữ"
    SUITES ||--o{ WEBHOOK_DELIVERIES : "gửi"
    RUNS ||--o{ WEBHOOK_DELIVERIES : "kích hoạt"
```

Ghi chú về quan hệ:

- `visual_baselines` và `baseline_versions` liên kết với nhau chỉ bằng cặp `(suite_id, shard_key)` theo quy ước, không có khoá ngoại giữa hai bảng.
- `job_executions` tham chiếu baseline bằng **chuỗi khoá S3** (`baseline_s3_key`), không bằng mã phiên bản. Sau khi duyệt, cột này trỏ tới khoá canonical có nội dung thay đổi theo thời gian, nên một job cũ không còn biết mình đã được so với phiên bản nào.
- `users` không liên kết với bảng nào: người duyệt và người thao tác được ghi bằng email dạng chuỗi (`baseline_versions.approved_by`, `audit_logs.actor_email`).
- `runs` không lưu `varOverrides` và không lưu ảnh chụp định nghĩa suite tại thời điểm chạy.

## 4. Quy trình nghiệp vụ

### 4.1 Định nghĩa suite

1. `admin`/`owner` gửi `POST /v1/suites` với tên, URL gốc, bước, dataset, viewport, vùng che, ngưỡng, số lần thử lại, chu kỳ lịch, webhook.
2. Control plane chuẩn hoá: ngưỡng `≤ 0` thành 0,5; `maxRetries` kẹp trong `[0, 3]`; chu kỳ âm thành 0; định dạng webhook lạ thành `generic` (`suites_runs.go:123-137`).
3. Chạy thử `ExpandMatrix` để bắt lỗi: không có bước, action lạ, viewport nhỏ hơn 200, thiếu biến (`suites_runs.go:138-141`).
4. Làm sạch selector: bỏ rỗng, bỏ chuỗi dài hơn 200 ký tự, bỏ trùng (`expander.go:73-85`).
5. Sinh slug `slug(tên)-<6 ký tự uuid>` và secret webhook `whsec_<32 hex>` (`suites_runs.go:144-145`).
6. Ghi `audit_logs` hành động `suite.created`.

Sửa suite (`PATCH`) đọc bản hiện tại, áp các trường có mặt, chạy lại `ExpandMatrix`, ghi đè. Đổi tên dòng hoặc tên viewport làm đổi shard key, baseline cũ trở thành mồ côi và shard mới sẽ bootstrap lại; hệ thống không cảnh báo.

### 4.2 Kích hoạt và thực thi run

```mermaid
sequenceDiagram
    autonumber
    actor R as Reviewer / CI / Scheduler
    participant CP as Control plane (Go)
    participant PG as PostgreSQL
    participant JS as NATS JetStream
    participant W as Worker (Chromium)
    participant S3 as MinIO
    R->>CP: POST /v1/suites/{id}/runs
    CP->>PG: Đọc suite và visual_baselines
    CP->>CP: ExpandMatrix (dòng × viewport), nội suy biến
    CP->>PG: BEGIN, INSERT runs(queued), INSERT job_executions(queued) x N, COMMIT
    loop Mỗi shard
        CP->>JS: Publish specwatch.jobs.execute (Msg-Id = jobId)
    end
    CP-->>R: 202 runId, totalJobs
    JS->>W: Giao message (pull consumer)
    W->>CP: POST /internal/jobs/{id}/start
    CP->>PG: job = running, run = running
    CP-->>W: cancelled = false
    loop Tối đa 1 + maxRetries lần thử
        W->>W: Mở context mới, chạy các bước, chụp ảnh toàn trang
        W->>S3: PUT runs/{runId}/{shardKey}/actual.png
        alt Chưa có baseline
            W->>S3: PUT baselines/{suiteId}/{shardKey}.png
        else Đã có baseline
            W->>S3: GET baseline
            W->>W: pixelmatch sau khi căn kích thước và che vùng động
            W->>S3: PUT runs/{runId}/{shardKey}/diff.png
        end
    end
    W->>CP: POST /internal/jobs/{id}/complete (báo cáo)
    CP->>PG: BEGIN, UPDATE job, (bootstrap v1), FOR UPDATE run, đếm lại, COMMIT
    CP-->>W: 200
    W->>JS: ack
    opt Run vừa kết thúc với trạng thái failed
        CP->>R: Webhook specwatch.run_failed (bất đồng bộ)
    end
```

Các nguồn kích hoạt và giá trị `trigger_source` tương ứng:

| Nguồn | `trigger_source` | Ghi chú |
|---|---|---|
| Nút trên giao diện | `manual` (do client gửi) | Giao diện luôn gửi kèm `varOverrides: {variant: stable|regression}` và mã commit giả `a81c04d` / `e4f91b2` (`web/app/page.tsx:200-205`) |
| `POST /v1/webhooks/ci` | `github_actions` | Tìm suite theo `suiteSlug` |
| Scheduler | `scheduler`, nhánh `scheduled` | Mỗi 30 giây quét suite tới hạn (`handlers.go:410-434`) |
| Chạy lại shard hỏng | `retry_failed`, có `parent_run_id` | Chỉ các shard `failed`, `visual_diff`, `cancelled` |

Trường `triggerSource` trong `POST /v1/suites/{id}/runs` do client tự khai, server không kiểm tra, nên một `reviewer` có thể ghi `scheduler` hay `github_actions` (`suites_runs.go:467-470`).

### 4.3 Thực thi một lần thử trong worker (`wk/executor.ts:71-479`)

1. Mở `browser.newContext` với viewport của shard, `deviceScaleFactor = 1`.
2. Gắn bộ nghe: `console.error`, `pageerror`, phản hồi HTTP có mã `≥ 400`.
3. Chạy tuần tự **tất cả** các bước. Một bước lỗi không dừng kịch bản: lỗi được ghi lại, cờ `functionalFailed` bật, các bước sau vẫn chạy.
4. Tới bước `screenshot`: thu toạ độ các vùng che rồi chụp toàn trang. Nếu kịch bản không có bước `screenshot`, worker tự chụp ở cuối.
5. Thu số đo Navigation Timing của lần điều hướng cuối.
6. Đóng context, tải `actual.png` lên S3.
7. Nếu message không mang `baselineS3Key`: ghi ảnh thành baseline canonical, đánh dấu `baselineBootstrapped`. Ngược lại: tải baseline, so ảnh, tải `diff.png`.
8. Kết luận: `failed` nếu có bước lỗi; nếu không thì `visual_diff` khi tỉ lệ lệch lớn hơn ngưỡng; còn lại `passed`.

### 4.4 Vòng duyệt baseline

```mermaid
sequenceDiagram
    autonumber
    actor Rev as Reviewer
    participant UI as Dashboard
    participant CP as Control plane
    participant PG as PostgreSQL
    participant S3 as MinIO
    Rev->>UI: Mở shard có ảnh lệch, xem 4 chế độ so sánh
    Rev->>UI: Bấm Approve as New Baseline
    UI->>CP: POST /v1/jobs/{id}/approve-baseline
    CP->>PG: BEGIN, đọc job (actual_s3_key)
    CP->>PG: pg_advisory_xact_lock(hashtext(suiteId:shardKey))
    CP->>PG: N = MAX(version_num) + 1
    CP->>S3: Copy actual sang baselines/{suite}/{shard}.png
    CP->>S3: Copy actual sang baselines/{suite}/{shard}/vN.png
    CP->>PG: UPSERT visual_baselines(current_version = N)
    CP->>PG: INSERT baseline_versions(vN, approved_by)
    CP->>PG: UPDATE job từ visual_diff thành passed, diff_ratio_pct = 0
    CP->>PG: FOR UPDATE run, đếm lại, COMMIT
    CP->>PG: INSERT audit_logs(baseline.approved)
    CP-->>UI: 200 version = N
    Note over Rev,S3: Hoàn tác
    Rev->>UI: Bấm Rollback trên phiên bản vK
    UI->>CP: POST /v1/suites/{id}/baselines/{shardKey}/rollback {versionNum: K}
    CP->>PG: Đọc baseline_versions(vK)
    CP->>S3: Copy vK sang baselines/{suite}/{shard}.png
    CP->>PG: UPDATE visual_baselines(current_version = K)
    CP->>PG: INSERT audit_logs(baseline.rollback)
```

Đặc điểm nghiệp vụ của vòng duyệt hiện tại:

- Chỉ có hành động **duyệt**; không có "từ chối", không có ghi chú lý do bắt buộc, không có trạng thái "chờ duyệt" riêng — ảnh lệch chính là trạng thái `visual_diff` của job.
- Duyệt làm job chuyển `visual_diff → passed` và run được tính lại, nên một run `failed` có thể thành `passed` sau khi duyệt.
- Duyệt hàng loạt gom mọi job `visual_diff` của run vào một transaction (`jobs_baselines.go:404-469`).
- Hoàn tác không tạo phiên bản mới; chỉ đổi con trỏ `current_version` và chép đè ảnh canonical. Lần duyệt kế tiếp vẫn lấy số `MAX + 1`.
- Baseline là **một dòng duy nhất cho mỗi suite và shard key**, không phân theo nhánh git.

### 4.5 Huỷ và chạy lại

- **Huỷ:** chỉ run đang `queued`/`running` mới huỷ được; run và các job chưa xong chuyển `cancelled` (`suites_runs.go:757-775`). Worker chỉ biết run bị huỷ khi gọi `/start`; job đang chạy dở không bị ngắt.
- **Chạy lại shard hỏng:** tạo run mới có `parent_run_id`, chỉ gồm các shard key hỏng của run cũ, dùng **định nghĩa suite hiện tại** và giữ `git_sha`, `git_branch`, `target_override_url` của run cũ (`suites_runs.go:788-850`). `varOverrides` của run cũ không được lưu nên không được áp lại. Run cha không đổi trạng thái khi run con đạt.

### 4.6 Lịch chạy định kỳ

Mỗi `SCHEDULER_TICK_SEC` (mặc định 30 giây) control plane chọn các suite có `schedule_interval_min > 0` và `last_scheduled_at` rỗng hoặc đã quá chu kỳ, ghi `last_scheduled_at = NOW()` rồi kích hoạt run (`handlers.go:410-434`). Đây là chu kỳ cố định tính bằng phút, không phải biểu thức cron như README gọi tên.

### 4.7 Thông báo

Khi một run **vừa chuyển** từ `queued`/`running` sang `failed`, control plane gửi webhook `specwatch.run_failed` tới `webhook_url` của suite theo một trong ba định dạng (generic JSON, Slack Block Kit, Discord embed), ký HMAC bằng secret của suite, ghi kết quả vào `webhook_deliveries` (`jobs_baselines.go:262-272`, `:595-631`). Không gửi khi run đạt, khi run hồi phục sau duyệt, hay khi bị huỷ. Không thử lại khi gửi lỗi.

## 5. Máy trạng thái

### 5.1 Run

```mermaid
stateDiagram-v2
    [*] --> queued: tạo run
    queued --> running: job đầu tiên gọi /start
    queued --> cancelled: huỷ
    running --> cancelled: huỷ
    running --> passed: mọi job xong, không job hỏng
    running --> failed: mọi job xong, có job failed hoặc visual_diff
    queued --> passed: mọi job xong mà chưa từng /start
    queued --> failed: mọi job xong mà chưa từng /start
    failed --> passed: duyệt hết ảnh lệch
    passed --> failed: /complete đến muộn ghi đè kết quả
    cancelled --> [*]
```

`cancelled` là trạng thái hút: hàm tổng hợp thoát sớm khi thấy `cancelled` (`jobs_baselines.go:99-101`). Hai cạnh `failed → passed` (do duyệt) và `passed → failed` (do `/complete` trùng tới muộn) đều có thật vì hàm tổng hợp luôn ghi lại trạng thái từ số đếm hiện tại (`jobs_baselines.go:118-140`).

### 5.2 Job

```mermaid
stateDiagram-v2
    [*] --> queued: tạo job
    queued --> running: /start
    queued --> cancelled: huỷ run
    running --> cancelled: huỷ run
    running --> passed: /complete
    running --> failed: /complete
    running --> visual_diff: /complete
    visual_diff --> passed: duyệt baseline
    passed --> running: /start lặp lại (redelivery)
    failed --> running: /start lặp lại (redelivery)
    visual_diff --> running: /start lặp lại (redelivery)
    cancelled --> passed: /complete đến sau khi huỷ
    cancelled --> failed: /complete đến sau khi huỷ
```

Mã không có ràng buộc chuyển trạng thái: `/start` ghi `running` vô điều kiện cho job (`jobs_baselines.go:44-47`), `/complete` ghi trạng thái do worker gửi mà không kiểm tra trạng thái hiện tại hay giá trị hợp lệ (`jobs_baselines.go:186-213`). Các cạnh ở nửa dưới sơ đồ vì thế là hành vi có thể xảy ra, không phải thiết kế mong muốn.

### 5.3 Baseline của một shard key

```mermaid
stateDiagram-v2
    state "Chưa có baseline" as ChuaCo
    state "v1" as V1
    state "vN (mới nhất)" as VN
    state "vK (đã hoàn tác)" as VK
    [*] --> ChuaCo
    ChuaCo --> V1: run đầu tiên bootstrap (tự động, không qua duyệt)
    V1 --> VN: duyệt, N = MAX + 1
    VN --> VN: duyệt tiếp, N + 1
    VN --> VK: hoàn tác về K (K nhỏ hơn N)
    VK --> VN: duyệt tiếp, MAX + 1
```

## 6. Quy tắc nghiệp vụ và bất biến

Cột "Test" ghi test nào trong repo phủ quy tắc. "Không" nghĩa là không tìm thấy test nào khẳng định quy tắc đó.

| Mã | Quy tắc | Giá trị cụ thể | Nơi hiện thực | Test |
|---|---|---|---|---|
| BR-01 | Số shard của một run bằng số dòng × số viewport; dataset rỗng coi như một dòng `default`; viewport rỗng coi như `desktop 1440×900` | — | `cp/matrix/expander.go:128-137` | `expander_test.go:5-38` (trường hợp 2×2); hai giá trị mặc định khi rỗng không có khẳng định nào |
| BR-02 | Suite phải có ít nhất một bước; action phải thuộc 15 action được phép | 15 action | `expander.go:119-126`, `:20-36` | `expander_test.go:66-69` |
| BR-03 | Mỗi chiều viewport tối thiểu 200 px | 200 | `expander.go:152-154` | Không |
| BR-04 | Biến `{{tên}}` thiếu giá trị làm hỏng cả phép mở rộng; `baseUrl` luôn có sẵn và bị ghi đè nếu dòng dữ liệu cũng khai `baseUrl` | mẫu `[a-zA-Z0-9_.-]+` | `expander.go:59`, `:87-109`, `:145-149` | `expander_test.go:40-48` |
| BR-05 | Shard key = `slug(tên dòng)__slug(tên viewport)`; slug chỉ giữ `a-z0-9`, còn lại thành `-`; rỗng thành `default` | — | `expander.go:63-71`, `:184` | `expander_test.go:28`, `:35` |
| BR-06 | Ngưỡng lệch mặc định 0,5 %; giá trị `≤ 0` bị thay bằng 0,5 khi tạo, bị bỏ qua khi sửa | 0,5 | `cp/api/suites_runs.go:123-125`, `:312-314` | Không |
| BR-07 | Số lần thử lại nằm trong `[0, 3]`; worker kẹp lại lần nữa | 0..3 | `suites_runs.go:126-131`, `wk/executor.ts:491` | Không |
| BR-08 | Selector che: bỏ rỗng, bỏ dài hơn 200 ký tự, bỏ trùng; mỗi selector lấy tối đa 10 phần tử đầu | 200; 10 | `expander.go:73-85`, `wk/executor.ts:119` | `expander_test.go:70-73` (không phủ giới hạn 200 và 10) |
| BR-09 | Kết luận job: `failed` nếu có bước lỗi; nếu không, `visual_diff` khi `diffRatioPct > diffThresholdPct`; còn lại `passed` | so sánh lớn hơn chặt | `wk/executor.ts:443-445`, `:452-457` | `chromium.int.test.ts:132-152` (cần MinIO) |
| BR-10 | Điểm ảnh được coi là khác khi khoảng cách màu YIQ vượt ngưỡng 0,12 của `pixelmatch`; điểm ảnh khử răng cưa bị bỏ qua | 0,12; `includeAA: false` | `wk/executor.ts:433`, `wk/visual.ts:95-100` | `visual.test.ts` (4 test) |
| BR-11 | Hai ảnh khác kích thước được đặt lên khung `max(rộng) × max(cao)`, phần thiếu là điểm ảnh trong suốt | — | `wk/visual.ts:26-36`, `:75-79` | `visual.test.ts:57-66` |
| BR-12 | Vùng che được tô cùng một màu `(30, 41, 59, 255)` lên cả baseline lẫn ảnh mới trước khi so | — | `wk/visual.ts:43-64`, `:81-85` | `visual.test.ts:68-100` |
| BR-13 | `diffRatioPct = round(diffPixels / (rộng × cao) × 10000) / 100` | 2 chữ số thập phân | `wk/visual.ts:103-104` | `visual.test.ts:50-51`, `:65` |
| BR-14 | Job là flaky khi lần thử thứ `k > 1` đạt; job hỏng ở mọi lần thử thì `isFlaky = false`, `attemptCount = 1 + maxRetries` | — | `wk/executor.ts:494-514` | `chromium.int.test.ts:155-173` (cần MinIO) |
| BR-15 | Mọi kết quả khác `passed` đều được thử lại, kể cả `visual_diff` | — | `wk/executor.ts:496` | Không |
| BR-16 | Điều hướng `goto` hỏng khi mã HTTP `≥ 500`; mã 4xx vẫn tính là qua | 500 | `wk/executor.ts:151-154` | `chromium.int.test.ts:164` (nhánh 500) |
| BR-17 | `assertText`, `assertUrl`, `assertAttribute` so theo **chứa chuỗi con**; `assertCount` so bằng; `assertAttribute` mặc định thuộc tính `data-state` | — | `wk/executor.ts:268`, `:289`, `:307-310`, `:330` | `chromium.int.test.ts:92-93` |
| BR-18 | Run kết thúc khi số job ở `passed`/`failed`/`visual_diff` đạt `total_jobs`; `failed` nếu có ít nhất một job `failed` hoặc `visual_diff`, ngược lại `passed` | — | `cp/api/jobs_baselines.go:103-132` | `integration_test.go:584-599` (build tag `integration`) |
| BR-19 | `failed_jobs` của run **gồm cả** `visual_diff`; `visual_diffs_count` đếm riêng `visual_diff` | — | `jobs_baselines.go:106-108` | `integration_test.go:597` |
| BR-20 | Run đã `cancelled` không bao giờ được tổng hợp lại | — | `jobs_baselines.go:99-101` | Không |
| BR-21 | Chỉ run `queued`/`running` mới huỷ được; ngược lại trả 409 | — | `suites_runs.go:757-766` | `integration_test.go:462-465` (nhánh thành công) |
| BR-22 | Baseline là duy nhất theo `(suite_id, shard_key)` | ràng buộc UNIQUE | `cp/db/db.go:140` | Gián tiếp |
| BR-23 | Phiên bản baseline tăng đơn điệu: `N = MAX(version_num) + 1` dưới advisory lock; `(suite_id, shard_key, version_num)` duy nhất | — | `jobs_baselines.go:298-307`, `db.go:157` | `integration_test.go:601-639` |
| BR-24 | Run đầu tiên của một shard key tự tạo baseline `v1`, người duyệt ghi là `auto-bootstrap` | — | `wk/executor.ts:425-429`, `jobs_baselines.go:220-241` | `integration_test.go:328-350` |
| BR-25 | Duyệt đổi job `visual_diff → passed` và đặt `diff_ratio_pct = 0`; job ở trạng thái khác giữ nguyên trạng thái | — | `jobs_baselines.go:339-349` | `integration_test.go:422-433` |
| BR-26 | Hoàn tác chỉ tới phiên bản đã tồn tại và `versionNum > 0` | — | `jobs_baselines.go:545-561` | `integration_test.go:435-445` |
| BR-27 | Chạy lại chỉ gồm shard `failed`, `visual_diff`, `cancelled` của run gốc; không có thì trả 400 | — | `suites_runs.go:808-827` | `integration_test.go:447-459` |
| BR-28 | Webhook chỉ gửi khi run vừa chuyển sang `failed` | — | `jobs_baselines.go:129-131`, `:262-272` | `integration_test.go:403-420` |
| BR-29 | Worker "online" khi heartbeat cuối trong 35 giây; worker gửi heartbeat mỗi 10 giây | 35 s; 10 s | `cp/api/ops_webhooks.go:61`, `handlers.go:154`, `apps/worker/src/index.ts:92` | `integration_test.go:287-302` (chỉ sự tồn tại) |
| BR-30 | Suite tới hạn lịch khi `last_scheduled_at` rỗng hoặc `≤ NOW() − chu kỳ`; quét mỗi 30 giây | 30 s | `handlers.go:410-434`, `cp/config/config.go:43` | Không |
| BR-31 | Mật khẩu tối thiểu 8 ký tự, tên tối thiểu 2 ký tự, email phải chứa `@`; người tự đăng ký là `reviewer` | 8; 2 | `handlers.go:209`, `:224` | Không |
| BR-32 | Access token sống 86.400 giây, refresh token 604.800 giây | 24 giờ; 7 ngày | `config.go:40-41` | `auth_test.go:33-63` (logic hết hạn) |
| BR-33 | Chỉ `admin` trở lên thấy `webhookSecret` | — | `suites_runs.go:50-51`, `:90-92` | Không |
| BR-34 | Mỗi lần so chỉ có **một** ảnh cho mỗi job: bước `screenshot` sau ghi đè bước trước | — | `wk/executor.ts:347-349`, `:422` | Không |
| BR-35 | Tỉ lệ đạt và tỉ lệ flaky trong analytics được **cắt** (không làm tròn) tới 1 chữ số thập phân | — | `suites_runs.go:936`, `:975` | Không |

## 7. Công thức và thuật toán, có ví dụ số

### 7.1 Mở rộng ma trận

Suite mẫu "Checkout & Pricing Data Matrix" (`cp/demo/target.go:246-281`) có 2 dòng và 2 viewport:

| Dòng | `plan` | `coupon` | `expectedPrice` |
|---|---|---|---|
| `Pro + SAVE20` | `pro` | `SAVE20` | `$39.20/mo` |
| `Starter Standard` | `starter` | `NONE` | `$19.00/mo` |

Cả hai dòng còn có biến `variant = stable` (`target.go:259`, `:268`). Viewport: `desktop 1280×800`, `mobile 390×844`. Kết quả: `2 × 2 = 4` shard với khoá

- `slug("Pro + SAVE20") = "pro-save20"` → `pro-save20__desktop`, `pro-save20__mobile`
- `slug("Starter Standard") = "starter-standard"` → `starter-standard__desktop`, `starter-standard__mobile`

Bước đầu `{{baseUrl}}/demo-target?variant={{variant}}&plan={{plan}}&coupon={{coupon}}` với `baseUrl = http://control-plane:8080` và dòng 1 thành `http://control-plane:8080/demo-target?variant=stable&plan=pro&coupon=SAVE20`. Giá trị biến được chèn nguyên văn, không mã hoá URL.

Phép tính giá của trang demo để đối chiếu assertion: gói `pro` 49,00; mã `SAVE20` nhân 0,8 → `49,00 × 0,8 = 39,20` (`target.go:53-72`). Ở `variant=regression` mã giảm giá bị bỏ qua nên trang hiển thị `$49.00/mo` và `assertText` hỏng.

### 7.2 Tỉ lệ lệch và ngưỡng

`diffRatioPct = round(diffPixels / totalPixels × 10000) / 100`, với `totalPixels = max(rộng) × max(cao)` của hai ảnh sau khi căn khung; vùng che vẫn nằm trong mẫu số.

**Ví dụ 1 (từ unit test `visual.test.ts:41-55`):** ảnh 100×100, một khối 20×20 dời từ `x=10` sang `x=40` và đổi màu. Vị trí cũ 400 điểm ảnh khác, vị trí mới 400 điểm ảnh khác: `diffPixels = 800`, `totalPixels = 10.000`, tỉ lệ `800 / 10.000 = 8,00 %`. Với ngưỡng 0,5 % job là `visual_diff`.

**Ví dụ 2 (dung sai tuyệt đối theo kích thước ảnh):** ngưỡng 0,5 % tương ứng số điểm ảnh được phép lệch:

| Ảnh | Tổng điểm ảnh | Được phép lệch (0,5 %) | Tương đương một khối vuông |
|---|---|---|---|
| Desktop 1280×800 | 1.024.000 | 5.120 | khoảng 71×71 |
| Mobile 390×844 | 329.160 | 1.645 | khoảng 40×40 |
| Trang dài 1280×3000 | 3.840.000 | 19.200 | khoảng 138×138 |

Đã chạy thử: ảnh 1280×800, một khối 70×70 đổi từ xanh sang đỏ cho `diffPixels = 4.900`, tỉ lệ `0,48 %`, **không vượt ngưỡng** — tức một nút bấm đổi màu hoàn toàn vẫn được coi là đạt. Trang càng dài, vùng lệch bị bỏ qua càng lớn.

**Ví dụ 3 (làm tròn trước khi so):** 5.160 điểm ảnh lệch trên 1.024.000 là 0,5039 %, làm tròn thành 0,50; `0,50 > 0,5` sai nên job đạt dù tỉ lệ thật đã vượt ngưỡng.

**Ví dụ 4 (ngưỡng màu):** đã chạy thử ảnh 200×200 đổi toàn bộ từ `#10b981` sang `#10c181` (kênh G lệch 8 đơn vị) cho `diffPixels = 0`. Lệch màu nhẹ trên diện rộng nằm dưới ngưỡng 0,12 của `pixelmatch` và không được phát hiện; ngưỡng này cố định trong mã, suite không chỉnh được.

### 7.3 Căn khung khi khác kích thước

Ảnh nhỏ hơn được đặt ở góc trên trái của khung lớn, phần còn lại là `(0, 0, 0, 0)`. `pixelmatch` trộn điểm ảnh trong suốt với nền trắng trước khi so, nên phần đệm tương đương màu trắng.

- Trang nền tối `(15, 23, 42)`: baseline 80×60, ảnh mới 80×90 → 30 hàng × 80 = 2.400 điểm ảnh lệch trên 7.200 = 33,33 % (`visual.test.ts:57-66`, đã chạy lại).
- Trang nền **trắng** cùng kích thước: đã chạy thử, `diffPixels = 0`. Trang dài thêm 50 % mà phần thêm là nền trắng sẽ không bị phát hiện.

### 7.4 Vùng che

Trước khi chụp, với mỗi selector worker gọi `locator.boundingBox()` cho tối đa 10 phần tử, làm tròn toạ độ, lưu thành mask box. Khi so, cả hai ảnh bị tô đè màu `(30, 41, 59)` trong các hình chữ nhật đó.

**Ví dụ (từ `visual.test.ts:68-100`):** ảnh 100×100, vùng đồng hồ 40×15 tại `(5, 5)` đổi màu giữa hai lần chụp: không che cho 600 điểm ảnh lệch (6 %); che đúng vùng đó cho 0 điểm ảnh lệch và `maskedPixels = 600`; thêm một khối 20×10 đổi màu ở ngoài vùng che cho 200 điểm ảnh lệch (2 %).

Giới hạn quan trọng: toạ độ từ `boundingBox()` tính theo **khung nhìn**, còn ảnh chụp là **toàn trang**. Hai hệ toạ độ chỉ trùng nhau khi trang chưa cuộn. Đã chạy thử trên Chromium thật: phần tử ở `y = 1500` của trang, sau một bước `click` làm trang cuộn, mask box nhận `y = −351`, vùng che trượt ra ngoài ảnh, kết quả `visual_diff` 0,58 % dù chỉ vùng động thay đổi; không có bước cuộn thì mask box đúng `y = 1500` và lệch 0.

### 7.5 Tổng hợp run

Sau mỗi `/complete` và mỗi lần duyệt, trong cùng transaction:

```
passed      = số job status = 'passed'
failed      = số job status ∈ {'failed', 'visual_diff'}
visualDiffs = số job status = 'visual_diff'
flaky       = số job is_flaky = TRUE
done        = số job status ∈ {'passed', 'failed', 'visual_diff'}
nếu done ≥ total_jobs và total_jobs > 0:
    status = 'failed' nếu failed > 0, ngược lại 'passed'
ngược lại: status = 'running'
```

**Ví dụ (từ stress test `integration_test.go:544-599`):** 24 shard, 20 `passed` (4 trong đó flaky), 4 `visual_diff` → `passed_jobs = 20`, `failed_jobs = 4`, `visual_diffs_count = 4`, `flaky_jobs = 4`, `status = failed`. Sau khi duyệt cả 4 ảnh lệch: `passed_jobs = 24`, `failed_jobs = 0`, `status = passed`.

### 7.6 Analytics

- Tỉ lệ đạt của run: `floor(passed / total × 1000) / 10`. Ví dụ `20 / 24 = 83,33…` → 83,3; `2 / 3 = 66,66…` → 66,6 (không phải 66,7).
- Tỉ lệ flaky của shard: `floor(flaky_runs / total_runs × 1000) / 10` trên **toàn bộ lịch sử** của shard key, không giới hạn cửa sổ thời gian.
- p95 thời lượng: `PERCENTILE_CONT(0.95)` trên `duration_ms` theo `(shard_key, viewport_name)`. Ví dụ 5 lần chạy 300, 310, 320, 330, 900 ms: vị trí `0,95 × 4 = 3,8` → `330 + 0,8 × (900 − 330) = 786` ms.
- `duration_ms` là thời lượng của **lần thử cuối**, không phải tổng các lần thử. Đã chạy thử: job 2 lần thử tốn 81,5 giây nhưng báo 40,7 giây. Shard flaky vì thế trông nhanh hơn thực tế.

### 7.7 Thời lượng tối đa của một job so với hạn ack

Mỗi bước có thời hạn riêng: `goto` 20 giây; `fill`, `click`, `selectOption`, `hover`, `press`, `waitForSelector`, `assertText` 10 giây; `assertAttribute` không đặt thời hạn nên dùng mặc định của Playwright; `waitForTimeout` tối đa 5 giây. Vì bước lỗi không dừng kịch bản, thời lượng xấu nhất của một lần thử là tổng thời hạn các bước, nhân với `1 + maxRetries`.

Ví dụ đã chạy thử: 1 bước `goto` thành công và 4 bước trỏ tới selector không tồn tại, `maxRetries = 1` → mỗi lần thử 40,7 giây, cả job 81,5 giây. Hạn ack của JetStream là 90 giây (`cp/queue/nats.go:83`). Thêm một bước lỗi nữa hoặc `maxRetries = 2` (khoảng 122 giây) là vượt hạn và message bị giao lại trong khi job đầu vẫn đang chạy.

## 8. Nghiệp vụ còn thiếu hoặc chưa đúng so với thực tế ngành

| # | Thiếu / sai | Vì sao quan trọng | Dẫn chứng |
|---|---|---|---|
| 1 | Baseline đầu tiên tự sinh, kể cả khi job đó thất bại chức năng | Baseline là "sự thật đã được người xác nhận". Đã chạy thử: lần chạy đầu trả HTTP 500 và hỏng assertion vẫn tạo baseline từ trang lỗi. Suite mẫu thứ hai (`enterprise-responsive-check`) luôn chạy `variant=regression` nên baseline `v1` của nó là trang lỗi | `wk/executor.ts:425-429` |
| 2 | Không có baseline theo nhánh | Nhánh tính năng duyệt ảnh mới sẽ đổi baseline của mọi nhánh khác, kể cả `main`; mọi công cụ cùng loại đều tách baseline theo nhánh hoặc theo build cha | `cp/db/db.go:130-141` (không có cột nhánh) |
| 3 | Không có "từ chối", không có trạng thái chờ duyệt, không ghi lý do | Không phân biệt được "ảnh lệch chưa ai xem" với "đã xem và xác nhận là lỗi" | `jobs_baselines.go:354-402` |
| 4 | Duyệt không kiểm tra trạng thái và độ mới | Có thể duyệt job `failed`, job `passed`, job của run cũ đè lên baseline mới hơn; bấm hai lần tạo hai phiên bản giống nhau | `jobs_baselines.go:286-351`; test `integration_test.go:601-639` duyệt 10 lần cùng một job `passed` |
| 5 | CI không lấy được kết quả | Webhook CI trả `statusUrl`, `junitUrl` nhưng hai URL đó cần JWT; pipeline chỉ có secret HMAC. Đoạn mẫu trong giao diện chỉ kích hoạt rồi kết thúc, không chờ, không chặn merge | `ops_webhooks.go:265-271`, `handlers.go:71-72`, `web/components/CiSnippetModal.tsx:17-28` |
| 6 | JUnit coi job chưa chạy là đạt | Job `queued`, `running`, `cancelled` xuất thành `<testcase>` không có `<failure>` hay `<skipped>`; run bị huỷ cho báo cáo toàn đạt | `cp/junit/junit.go:78-98` |
| 7 | Một job chỉ có một ảnh | Kịch bản nhiều màn hình (giỏ hàng → thanh toán → xác nhận) cần nhiều điểm chụp có tên; tên trong `target` của bước `screenshot` bị bỏ qua | `wk/executor.ts:347-349` (đã chạy thử: 2 bước chụp chỉ lưu 1 ảnh) |
| 8 | Ngưỡng chỉ theo phần trăm toàn trang | Không có ngưỡng số điểm ảnh tuyệt đối, không có ngưỡng theo vùng, không chỉnh được độ nhạy màu; xem ví dụ 2 và 4 mục 7.2 | `wk/executor.ts:433`, `:443` |
| 9 | Thay đổi kích thước trang không phải tín hiệu riêng | Trang cao thêm trên nền trắng không bị phát hiện (mục 7.3) | `wk/visual.ts:32-34` |
| 10 | Không ổn định ảnh trước khi chụp | Không tắt animation/transition, không ẩn con trỏ nhập, không chờ font; `waitUntil: 'networkidle'` hết hạn với trang có kết nối dài (SSE, polling) — chính dashboard của SpecWatch cũng không tự kiểm được | `wk/executor.ts:151`, `:349` |
| 11 | Lỗi console và HTTP 4xx chỉ được thu, không ảnh hưởng kết luận | Trang 404 vẫn qua bước `goto`; không có tuỳ chọn "coi lỗi console là hỏng" | `wk/executor.ts:99-111`, `:151-154` |
| 12 | Chạy lại mất `varOverrides` | Run "Inject Regression" trên giao diện dùng `varOverrides: {variant: regression}`; bấm "Retry Failed" sẽ chạy bản `stable` và báo đạt | `suites_runs.go:829-836`; `runs` không có cột lưu override |
| 13 | Run không lưu ảnh chụp định nghĩa suite | Sửa suite rồi chạy lại hay xem lịch sử sẽ dùng định nghĩa mới; không tái lập được run cũ | `cp/db/db.go:68-86` |
| 14 | Shard key có thể trùng | `"Pro Plan"` và `"pro-plan"` cho cùng khoá; tên tiếng Việt mất dấu thành gạch nối (`"Gói Pro"` và `"Gọi Pro"` cùng thành `g-i-pro`); tên toàn ký tự ngoài ASCII thành `default`. Hai job trùng khoá dùng chung baseline và ghi đè ảnh của nhau | `expander.go:63-71`, `:184`; không có ràng buộc duy nhất `(run_id, shard_key)` |
| 15 | Không quản lý người dùng | Không đổi vai trò, không khoá tài khoản, không thu hồi token; vai trò `admin` không gán được | `handlers.go:197-338` |
| 16 | Không đa trình duyệt, không giả lập thiết bị | Chỉ Chromium, `deviceScaleFactor` cố định 1, không có user agent/touch của thiết bị di động | `wk/executor.ts:90-96`, `apps/worker/src/index.ts:71` |
| 17 | Không có chính sách lưu giữ | Ảnh của mọi run tồn tại vĩnh viễn; xoá suite không xoá đối tượng S3 và ảnh vẫn tải được công khai | `suites_runs.go:362-380` |
| 18 | Thông báo một chiều | Chỉ báo khi hỏng; không báo hồi phục, không có liên kết tới run trong nội dung, không thử lại | `jobs_baselines.go:269-271`, `cp/webhook/webhook.go:38-103` |
| 19 | "Web Vitals" thực chất là Navigation Timing | TTFB, DOMContentLoaded, Load không phải Core Web Vitals (LCP, CLS, INP); `slowRequestsCount` được thu nhưng giao diện không hiển thị | `wk/executor.ts:379-396`, `web/components/VisualDiffViewer.tsx:173-184` |
| 20 | Lịch chạy không chống chồng lấn | Run định kỳ trước chưa xong vẫn tạo run mới; nhiều bản control plane sẽ cùng kích hoạt | `handlers.go:410-434` |
