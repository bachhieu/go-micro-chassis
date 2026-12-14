# 0003. Client manager theo package và thứ tự module theo thứ tự register

- Status: Accepted
- Date: 2026-12-15
- Settles: B4 (mục 1.2 của architecture plan)

## Context

Tài nguyên hạ tầng (pool PostgreSQL, client Redis…) chỉ dùng được sau khi
module của nó chạy `Init` (connect, ping). Plan ban đầu đề xuất constructor
injection kèm dependency graph khai báo bằng `DependsOn() []string`, topological
sort và cycle detection, nhưng chưa trả lời được câu hỏi: module/repository khác
lấy tài nguyên đó bằng cách nào khi nó chỉ sẵn sàng sau `Init` (B4).

Một service thường có nhiều client cùng loại (ví dụ `master_1`, `replica_1`
cho SQL), và code nghiệp vụ cần lấy đúng client theo tên ở bất kỳ đâu mà không
phải truyền tham số qua nhiều tầng.

## Options considered

1. **Handle tạo trong constructor** — constructor tạo pool chưa connect, `Init`
   chỉ ping; repository nhận handle qua constructor. Thuần Go, explicit, nhưng
   phải truyền handle qua mọi tầng.
2. **Lazy provider trên instance** — module expose method trả tài nguyên sau
   `Init`; consumer giữ tham chiếu module.
3. **Wiring hai pha / typed registry chung** (`chassis.Get[T]`) — giống Uber
   Fx nhưng không reflection. Mạnh nhất nhưng phức tạp, là service locator
   chung cho mọi kiểu.
4. **Client manager global theo package** — mỗi adapter có một manager mặc
   định ở mức package, quản lý nhiều client đặt tên; lấy client bằng
   `GetClient(name)`.
5. Về thứ tự lifecycle: **dependency graph** (`DependsOn`, topo sort, cycle
   detection) so với **thứ tự register**.

## Decision

**Client manager global theo package (option 4), thứ tự lifecycle theo thứ tự
register, không có typed registry chung, Init/Start tuần tự.**

### Client manager

- Mỗi adapter package (`sqlclient`, `redisclient`, …) có một manager mặc định
  ở mức package, quản lý nhiều client đặt tên theo config.
- `InstallClientManager(cfg)` cài manager mặc định và trả về `chassis.Module`
  để đăng ký vào app. Client được tạo và connect trong `Init` của module đó,
  đóng trong `Stop`.
- `GetClient(name)` trả `(client, error)`, không panic:
  - `ErrClientNotFound` — tên không có trong config.
  - `ErrClientNotReady` — module chưa `Init` xong hoặc đã `Stop`.
  - `ErrManagerNotInstalled` — chưa gọi `InstallClientManager`.
- Gọi `InstallClientManager` lần thứ hai trả lỗi `ErrManagerAlreadyInstalled`.
- API global là lớp mỏng bọc một **kiểu `Manager` có export**. Test và trường
  hợp đặc biệt có thể tạo `Manager` riêng (`NewManager(cfg)`) thay vì dùng
  manager mặc định — cùng pattern với `slog.Default()` /
  `http.DefaultServeMux`.

```go
// main.go — thứ tự register là thứ tự Init/Start; Stop chạy ngược lại
app.Register(
    redisclient.InstallClientManager(cfg.Redis),
    sqlclient.InstallClientManager(cfg.SQL),
    httpserver.New("http-main", cfg.HTTP, router),
)

// ở bất kỳ đâu, sau khi app đã start
db, err := sqlclient.GetClient("master_1")
if err != nil {
    return fmt.Errorf("get sql client: %w", err)
}
```

### Thứ tự module

- `Init` và `Start` chạy **tuần tự theo đúng thứ tự `Register`**; `Stop` chạy
  theo thứ tự ngược lại. App không tự sắp xếp lại.
- Bỏ `DependencyProvider` / `DependsOn`, topological sort, cycle detection và
  các sentinel `ErrMissingDependency`, `ErrDependencyCycle` khỏi Phase 1.
- Module cùng "level" không chạy song song.

### Không có typed registry chung

Không có `chassis.Get[T]` hay registry dùng chung cho mọi kiểu. Global state
chỉ được phép ở dạng client manager của adapter như mô tả trên.

## Consequences

Dễ hơn:
- `main()` đọc từ trên xuống là biết thứ tự khởi động và tắt.
- Code nghiệp vụ lấy client theo tên ở bất kỳ đâu, không phải truyền qua nhiều
  tầng; hỗ trợ nhiều client cùng loại một cách tự nhiên.
- Phase 1 nhỏ hơn đáng kể: không cần graph, topo sort, cycle detection.

Khó hơn / phải chấp nhận:
- **Dependency ẩn**: nhìn constructor không biết repository cần client nào;
  phải đọc code hoặc tài liệu.
- **Sai thứ tự register** (ví dụ HTTP server đứng trước SQL manager) không bị
  phát hiện lúc validate; lỗi chỉ xuất hiện khi `GetClient` trả
  `ErrClientNotReady` lúc runtime. Template service và docs phải hướng dẫn thứ
  tự chuẩn: hạ tầng trước, transport sau cùng.
- **Test**: test dùng manager mặc định không chạy `t.Parallel()` được và phải
  reset state. `chassistest` cung cấp helper cài/gỡ manager mặc định cho một
  test (`t.Cleanup`); test cần song song thì dùng `NewManager` riêng.
- Đi ngược hai quy tắc ban đầu ("no global service locator", "no
  package-level mutable state"): `AGENTS.md`, `docs/CONVENTIONS.md` và
  architecture plan được sửa để ghi đây là **ngoại lệ duy nhất** được phép.

Việc cần làm tiếp:
- Xóa `DependencyProvider` khỏi `module.go`.
- Cập nhật architecture plan: 1.1, 1.2 (bỏ B4), 3.1, 3.3, Phase 1 mục 2, sentinel
  errors, guardrails, MVP.
- Chi tiết API manager (generic hay mỗi adapter tự định nghĩa, health check
  theo từng client) chốt ở Phase 4 khi viết adapter đầu tiên.
