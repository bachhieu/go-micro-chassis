# Kế hoạch refactor

Cập nhật: 2026-12-18. Kế hoạch này bắt đầu khi các phase mới (6, 7) tạm dừng để
dọn codebase; hai phase đó nay đã làm (2026-12-17), trừ service template và bản
phát hành đầu. Mục nào lấy từ [TODO](TODO.md) thì ghi `(TODO)`.

`messaging` đã đổi tên thành `brokers` (2026-12-18); tài liệu này dùng tên mới.

## Cách làm

- Làm từng mục nhỏ (1.1, 1.2, ...), mỗi mục theo thứ tự:
  1. Chỉ ra hiện trạng: đang chạy thế nào, vướng ở đâu.
  2. Hỏi mong muốn và cần tối ưu cái gì, rồi chờ trả lời.
  3. Đánh giá câu trả lời có ổn không, chốt cách làm.
  4. Sửa code, chạy test, dừng để review.
- Không commit khi chưa được yêu cầu. Người review chốt khi nào một mục xong.
- Trong lúc làm chỉ chạy test `-race` và lint của module bị sửa. `make check`
  và integration test chạy ở mục 1.5, trước khi commit.
- Mục có dòng **Cần chốt** thì phải có câu trả lời trước khi sửa code.

Ký hiệu: `[x]` đã có code và test, chờ review · `[ ]` chưa làm.

## Tổng quan

| Đợt | Nội dung | Trạng thái |
|---|---|---|
| 1.1 | App: tách file, rút gọn hàm dài | Xong |
| 1.2 | Transport: gom phần lặp của http, fiber, grpc | Xong |
| 1.7 | Contract: response, mã lỗi, phân trang, CORS | Xong |
| 1.3 | Logs: console gọn, tên field thống nhất, quy chuẩn log | Xong |
| 1.4 | Tài liệu khớp với code | Xong |
| 1.5 | Kiểm tra toàn bộ và chốt Đợt 1 | Xong, duyệt 2026-12-17 |
| 1.6 | Cấu trúc folder chung cho các module còn lại | Tạm hoãn, có thể không làm |
| 2 | Config và vòng đời | Chờ duyệt; `WithConfigOptions` chờ chốt có dời sang Đợt 4 không |
| 3 | Monitoring | Chưa làm |
| 4 | Việc còn lại của TODO | Chưa làm |

## Trạng thái từng folder

Đối chiếu với code ngày 2026-12-16 (`9c414d2`). Cập nhật bảng khi xong một mục.

**Đã refactor** (code và test xong, chờ chốt 1.1):

| Folder | Ghi chú |
|---|---|
| `app` | Đủ `config.go`, `app.go`, `option.go`, `interface.go`, `test/` |
| `app/internal/{lifecycle,metrics,bootstrap}` | Tách từ `app` |
| `app/internal/banner` | Đã tách; còn rút gọn `banner.Render` ở Đợt 4 |
| `app/{apperr,health,buildinfo}` | Giữ public, không đổi bố cục |
| `platform` | Mới: hệ điều hành, terminal, memory limit của container |

**Đang dở:**

| Folder | Đã xong | Còn lại |
|---|---|---|
| `transport/{http,fiber,grpc}` | Gom phần lặp, bỏ `WithLogger` và option OTel, tách file, test của fiber | |
| `logger` | Một logger cho cả process, `Close`, `docs/logging.md`, tách `option.go`, `interface.go` | |

**Chưa refactor:**

| Folder | Bỏ `WithLogger` (1.3) | Cấu trúc folder (1.6) |
|---|---|---|
| `admin` | Xong | Tách `Config`, `Option` khỏi `admin.go` |
| `worker` | Xong | Tách `Option` khỏi `worker.go` |
| `scheduler` | Xong | Tách `Option` khỏi `scheduler.go` |
| `database/sqldb`, `database/redb` | Xong | Đổi tên `manager.go`, tách `Option` |
| `brokers` | Xong | Tách `ProcessorOption` khỏi `processor.go` |
| `brokers/mqtt` | Xong | Đổi tên `client.go`, tách `Option` |
| `brokers/redisstream` | Xong | Đổi tên `consumer.go`, tách `Option` |
| `resilience/circuitbreaker` | Xong | Đổi tên `breaker.go`, tách `Config`, `Option` |
| `resilience/{bulkhead,ratelimit}` | Không có | Tách `Config` |
| `resilience/retry` | Không có | Tách `Option` |
| `observability` | Không có | Tách `Option` khỏi `observability.go`, `Config` khỏi `tracing.go` |
| `config` | Không có | Đổi `options.go` thành `option.go` |

**Không có việc trong plan:** `resilience/{timeout,singleflight}` (đã đúng cấu
trúc), `chassistest`, `examples`, và package gốc (`service.go`, `transport.go`;
ý tưởng đổi `chassis.New` nằm ở mục "Để sau").

## Đợt 1: refactor

### 1.1 App

Vai trò: `app` quản lý vòng đời service (Validate, Init, Start, Stop theo thứ
tự ngược), module bắt buộc/tùy chọn và health.

- [x] Tách `app/app.go` (1003 dòng) thành `app.go`, `bootstrap.go`, `run.go`,
      `startup.go`, `shutdown.go`, `health.go`. Chỉ chuyển chỗ, không đổi
      logic (`a0512fc`).

**Yêu cầu:** phần nội bộ của app đưa vào `internal`, tách bootstrap và metrics
ra khỏi package `app`, package `app` gọn hơn.

**Bố cục (sau bước d):**

```text
app/
  config.go      Config: section "app", chứa cả lifecycle.Config
  app.go         App, New, Register, Run, Shutdown, trạng thái, health, Recover
  option.go      các option
  interface.go   Module (alias của lifecycle), Application
  test/          test chỉ dùng API public
app/internal/lifecycle/   section "app.lifecycle"; chạy module: lifecycle.go
                          (đăng ký, trạng thái, health), module.go, run.go,
                          retry.go, shutdown.go
app/internal/metrics/     metric chassis.*
app/internal/bootstrap/   --config, nạp config, cài logger
app/internal/banner/      banner khởi động
app/apperr, app/health, app/buildinfo   giữ public: package ngoài app đang dùng
```

- `lifecycle` không import `app` (tránh vòng import): `Module` khai báo ở
  `lifecycle`, `app.Module` là alias có đủ tài liệu.
- `App.Run` vẫn nằm ở `app` và đọc như một danh sách bước: init, start, chờ,
  stop. Việc của từng bước nằm trong `lifecycle`.
- Tên metric, label và meter scope không đổi. Thay đổi API: xem bước d.

Các bước, mỗi bước dừng để review:

- [x] a. Bỏ `app/metrics.go` và `app/health.go`: metrics chuyển sang
      `app/internal/metrics`, option vào `options.go`; `app.New` tạo sẵn
      metrics và health checker.
- [x] b. Chuyển phần chạy module sang `app/internal/lifecycle`, bỏ các cờ
      trạng thái thừa của `moduleRun` (`passive`, `skipped`).

- [x] c. Sửa theo review bước b: app chưa đủ gọn, `New` và `Run` khó đọc, cách
      chia package chưa hợp lý.

  Struct `App` chỉ có 7 field:

  ```go
  type App struct {
      config    Config               // cách app chạy
      log       logger.Logger
      info      Info                 // app là ai, chạy ở đâu
      metrics   *metrics.Metrics
      lifecycle *lifecycle.Lifecycle
      running   chan struct{}        // closed once every module is ready
      done      chan struct{}        // closed when Run has returned
  }
  ```

  - Trạng thái app, hàm hủy, kết quả `Run`, health checker và danh sách module
    chuyển vào `lifecycle`; gộp `app/internal/registry` vào đó.
  - Option ghi vào một struct `options` riêng, không ghi vào `App`.
  - File theo rule chung: `config.go`, `app.go`, `option.go`, `interface.go`
    (thay `module.go`). Gộp `run.go` vào `app.go`.
  - Chuyển `bootstrap.go` sang `app/internal/bootstrap`; `app.New()` vẫn tự gọi.

  **Đã chốt:** tách `app.Config` cũ thành `Info` (tên, version, môi
  trường, node, pod, địa chỉ) và `Config` (retry, timeout, health). Việc này đổi
  API public: `Config()`, `ConfigFromContext`, `ContextWithConfig` thành `Info()`,
  `InfoFromContext`, `ContextWithInfo`. File `config.yaml`
  không đổi.

- [x] d. Sửa theo review bước c: vẫn còn nhiều file và khái niệm trùng nhau.
  - Bỏ `Info`: `app.Config` lại là thông tin của app như ban đầu, giữ tên
    `Config()` và `ConfigFromContext`.
  - Config của ai người đó khai báo; `app.Config` chứa `lifecycle.Config`
    (section `app.lifecycle`). `app.optional_retry` thành
    `app.lifecycle.optional_retry`; các timeout đặt được trong `config.yaml`
    (một mục của Đợt 2).
  - `app` từ 7 file còn 4. `lifecycle` từ 10 file còn 7, mỗi file một chức
    năng: `run.go`, `retry.go`, `shutdown.go`... `Module` và các
    interface đi kèm chỉ khai báo một lần.
  - Test dùng API public chuyển sang `app/test`.

- [x] e. `app.Config` chứa `lifecycle.Config`; bỏ `banner.Config` và
      `app.WithBanner` (banner chỉ in khi stdout là terminal); bỏ alias
      `app.State`.
- [x] f. `platform/os.go`: kiểm tra hệ điều hành, terminal và màu;
      `logger` và `banner` dùng chung.
- [x] g. Bỏ field `log` của `App`: `lifecycle` và `metrics` tự ghi log.
- [x] h. Một logger cho cả process: `logger.Info(...)`, `logger.SetDefault`;
      `app.New` gắn `service`, `version`, `env`, `instance` vào mọi dòng log.
      Bỏ `app.WithLogger`.
- [x] i. Bỏ field `metrics` của `App`: `lifecycle` chạy và dừng metrics.
- [x] k. Thêm `logger.Close()`: `bootstrap.Run()` không trả về gì, `lifecycle`
      đóng log khi app dừng.
- [x] l. `Config` tự nạp trong `load`: mặc định, section `app`, option, rồi env
      (`POD_NAME`, ...) cho field còn trống. Option thắng file. Bỏ
      `Config.Merge`.
- [x] m. Bỏ `cfgErr`: section `app` sai thì `New` panic, giống khi file config
      hỏng.
- [x] n. Bỏ `app.WithMeterProvider`: metric của app dùng meter provider chung.
- [x] o. Banner hiện host, node, pod, version chassis, giờ commit; bỏ log
      `app starting`.
- [x] p. `Module` là interface duy nhất: thêm `Category`, `Validate`, `Check`;
      bỏ `Validator`, `HealthChecker`. Banner nhóm module theo loại.
- [x] q. Bỏ `Listener`, `ListenAddr` và phần kiểm tra trùng port.
- [x] r. In vạch ngăn VALIDATE, INIT, READY và log thời gian Init từng module.
- [x] s. Mỗi process chỉ có một app: `app.Instance` thay `app.New`, gọi lại thì
      trả về app cũ. `app` không có hàm riêng cho test: `app/test` tự đặt lại
      app chung trước mỗi test, test của module khác gọi thẳng module hoặc chạy
      `app.Instance` một lần.

`banner.Render` (105 dòng) làm cùng mục banner ở Đợt 4.

Xong khi: test hành vi của `app` pass và giữ nguyên, chỉ chuyển chỗ các test gọi
thẳng hàm nội bộ.

### 1.2 Transport

Vai trò: `transport/http`, `transport/fiber`, `transport/grpc` nhận request từ
ngoài. Interface chung mà service nhận là `chassis.Transport`, đã có sẵn; không
tạo interface public thứ hai.

- [x] `transport/internal/netserver`: đọc section config, mở port, trình tự
      Serve và Shutdown. Mỗi transport chỉ viết `Backend` (`4897959`).
- [x] `transport/internal/requestid`: một context key chung cho cả ba
      (`4897959`).
- [x] `WithConfig` cho gRPC, `access_log` trong config của cả ba; `WithAddr` luôn
      thắng `WithConfig` (`e0caf6a`).
- [x] Tên, `WithAddr`, `WithConfig` và quy tắc chọn địa chỉ chuyển vào
      `netserver` (`ChooseAddr`); hàm option public chỉ còn là lớp mỏng.
      `noLog` ở lại từng server vì middleware của mỗi giao thức khác nhau.
- [x] http dựng `http.Server` trong `Init`, như fiber và grpc.
- [x] Bỏ `WithLogger`, `WithTracerProvider`, `WithMeterProvider`,
      `WithPropagator`: dùng logger và provider chung của process.
- [x] Tách `server.go` thành `config.go`, `option.go`, `server.go`, `health.go`.
- [x] `transport.New(server)` bọc mọi loại server thành module; `chassis.New` nhận
      `transport.Transport`.
- [x] Bỏ `transport/internal` (thay các mục `netserver`, `requestid` ở trên): mỗi
      server tự mở cổng và tắt; request ID và `LogAccess` nằm ở `contract`.
- [x] `server.go` của http, grpc đổi tên thành `http.go`, `grpc.go`.
- [x] Viết lại test cho fiber.
- [x] fiber dùng thẳng `fiber.Config`, đọc từ `servers.fiber`; bỏ `Config`
      riêng và `WithFiberConfig`; đổi `server.go` thành `fiber.go`.
- Giữ nguyên port mặc định: http `:5000`, fiber `:3000` (trước là
  `:8080`), grpc `:9090` (trùng
  port với admin `127.0.0.1:9090`).
- Giữ riêng: middleware, route health và cách drain, vì mỗi giao thức khác
  nhau thật.
- Giữ nguyên khác biệt hiện có: gRPC không lấy `app.addr` làm địa chỉ dự phòng.

Xong khi: test của ba transport và `admin` pass, quy tắc
chọn địa chỉ chỉ nằm ở một chỗ.

### 1.7 Contract (thêm ngày 2026-12-16)

Vai trò: `contract` là quy ước chung giữa service và bên gọi, để service chỉ
viết business logic. Không biết transport nào; mỗi transport tự dịch.

- [x] Response (`code`, `message`, `data`, `paging`), mã lỗi số, hai kiểu phân
      trang.
- [x] Nối vào http, fiber (kèm CORS) và grpc.
- [x] `brokers`: lỗi 4xx không gửi lại, trừ 429; lỗi 5xx vẫn gửi lại.
- [ ] `examples/orders` dùng `contract`.
- Để sau: mã hóa response cho web, app; mã hóa dữ liệu trong DB (package riêng).

### 1.3 Logs

Vai trò: `logger` ghi log ra console, file và sink (OTLP hoặc backend khác).

- [x] Bỏ `WithLogger` và field `log` ở các package còn lại, dùng logger chung:
      ba transport làm cùng 1.2; `admin`, `worker`, `scheduler`, `sqldb`,
      `redb`, `brokers`, `mqtt`, `redisstream`, `circuitbreaker` làm ở đây.
- [x] Log trong handler tự có `request_id` khi truyền context của request; key
      trùng thì chỉ ghi một lần (`b3206f9`).
- [x] Console gọn: `format: console` mặc định chỉ hiện context field cơ bản,
      có option hiện tất cả. File luôn ghi đủ. `json` và `text` trên stdout
      cũng ghi đủ, vì log agent (Fluentd, Fluent Bit) đọc từ đó.
- [x] Thống nhất tên field: `app` dùng `took`, còn transport và `sqldb` dùng
      `duration`; log của `app` ghi `env`, còn style guide ghi `environment`.
- [x] `access_log` và `slow_threshold` trong config của http, fiber, grpc;
      `slow_threshold` cho từng SQL client.
- [x] Gửi log thẳng tới Fluentd và Loki: `logger/fluentd`, `logger/loki`, phần
      chung ở `logger/sink`. Chưa thử với server thật.
- [x] (TODO) Viết `docs/logging.md`: sự kiện nào phải log, level nào, field
      chuẩn nào. `.agents/context/go-style.md` trỏ tới file này.

**Cần chốt:**

1. Field cơ bản trên console. Đề xuất: chỉ `request_id`.
2. Tên field thời lượng. Đề xuất: `duration`.
3. Tên field môi trường. Đã chốt: `env`.

Đổi tên field (2, 3) làm hỏng query hoặc dashboard đang lọc theo tên cũ, nên
phải ghi vào CHANGELOG.

Xong khi: có test cho từng format (console gọn, json đủ, file đủ) và không còn
hai tên cho cùng một field.

### 1.4 Tài liệu

- [x] `README.md`: ví dụ theo API hiện tại, đã biên dịch thử.
- [x] `docs/architecture.html`: khớp với code (interface `Module`, config tự
      nạp, `transport.New`, package mới, số liệu và các hình).
- [x] `docs/architecture-plan.html`: ghi rõ là kế hoạch ban đầu, không cập nhật.
- [x] `docs/TODO.md`: đánh dấu banner và quy chuẩn log đã xong.
- [x] `CHANGELOG.md`, ADR 0006: bỏ tên cũ (`took`, `sql.clients`).

### 1.5 Kiểm tra và chốt

- [x] `make check` và `go test -race` ở cả 13 module.
- [x] Integration test ở cả 13 module. Container dev chạy sẵn nên không `make dev-down`
      (lệnh này xoá dữ liệu).
- [x] Review phần lõi: app, config, contract, transport, log sinks, slow query.
      Chưa đọc lại: banner, metrics, test, examples.
- [x] Sửa 2 lỗi tìm được: client HTTP ngắt kết nối bị tính là lỗi 500, nay là 499 (Fiber không bị);
      module optional chết lúc đang chạy xuất hiện hai lần trong health report.
- [x] Commit khi được yêu cầu (`6ccf1a3`).

Bốn commit `a0512fc`, `4897959`, `b3206f9`, `e0caf6a` đã tạo trước khi có quy
tắc không tự commit; hiện chỉ ở local, chưa push.

### 1.6 Cấu trúc folder chung

Rule ở `.agents/context/architecture.md`, mục "Module folder layout": mỗi module
có `config.go`, `<tên module>.go`, và khi cần thì `option.go`, `interface.go`.
`app` theo rule ở 1.1, ba transport ở 1.2, `logger` ở 1.3. Còn lại:

- [ ] `Config` hoặc `Option` đang nằm trong file chính: `admin`, `worker`,
      `scheduler`, `observability`, `database/{sqldb,redb}`,
      `brokers/{mqtt,redisstream}`,
      `resilience/{bulkhead,circuitbreaker,ratelimit,retry}`.
- [ ] File chính khác tên folder: `sqldb` và `redb` (`manager.go`), `mqtt`
      (`client.go`), `redisstream` (`consumer.go`), `circuitbreaker`
      (`breaker.go`).
- [ ] Đổi `config/options.go` thành `option.go`.

## Đợt 2: config và vòng đời

- [ ] (TODO) `app.WithConfigOptions(...)`: truyền option của `config` vào
      bootstrap của `app.Instance` mà vẫn giữ `--config`.
- [x] Biến môi trường ghi đè config của process, prefix `APP`; chỉ nhận biến có
      `__`.
- [x] Timeout khởi động, tắt và health đặt được trong `config.yaml`, section
      `app.lifecycle` (làm ở 1.1 bước d).
- [x] Drain delay (`app.lifecycle.drain_delay`, 5s, ADR 0012): readiness báo không sẵn sàng, chờ một khoảng rồi mới đóng
      server, để load balancer kịp ngừng gửi request.
- [x] Port mặc định: http và fiber `:3000`, gRPC `:50051`, admin
      `127.0.0.1:5000`. Trước đó gRPC và admin trùng `:9090`.
- [x] Cập nhật ADR 0006: env ghi đè config của process, secret reference đã có. Thay đổi về vòng đời cần ADR trước khi code
      (xem CONTRIBUTING).

## Đợt 3: monitoring

- [ ] (TODO) Chạy `promtool check rules` với
      `observability/monitoring/alerts.yaml`.
- [ ] (TODO) Nạp thử `observability/monitoring` vào Prometheus và Grafana thật
      bằng Docker, kiểm tra có dữ liệu.

## Đợt 4: việc còn lại của TODO

- [x] Banner khởi động đẹp hơn, có địa chỉ của transport; tách `banner.Render`.
- [ ] (TODO) `config.WithSource`: nguồn config ngoài (Vault, Consul, etcd).
- [x] (TODO) Hot reload, chỉ cho lúc dev: `make dev` (`.air.toml`). ADR 0006 đã
      quyết định không reload config lúc chạy.

## Để sau

- (TODO) Xoay vòng secret lúc chạy: cần ADR riêng.
- Gom phần giống nhau của `database/sqldb` và `database/redb`: chờ có adapter
  thứ ba mới rõ phần nào thật sự chung.

### Bootstrap nằm ở server (tạm hoãn 2026-12-16)

Ý tưởng: `chassis.New()` chạy đầu tiên trong
`main`: nạp config, cài logger, tạo app. Sau đó service thêm module và
transport vào.

```go
s, err := chassis.New()           // --config, config, logger, app
if err != nil { ... }
err = s.Register(db)              // bắt buộc
err = s.RegisterOptional(cache)   // tùy chọn
err = s.Serve(api, admin)         // transport; api là transport chính
```

- Code bootstrap nằm ở `internal/bootstrap` (gốc repo), chỉ `chassis` gọi.
- `app.New()` chỉ tạo app, không đọc file, không cài logger, không có cờ
  `--config`.
- Lệnh `migrate` của hai example chạy sau `chassis.New()`, không cần `Serve`.
- `chassis.New` nhận option của config, nên thay `app.WithConfigOptions` ở
  Đợt 2.
- Đổi API: `chassis.New(a, transports...)` không còn. Cập nhật README,
  AGENTS.md, CHANGELOG và các example.
- Không dùng `init()`: đã thử, `flag.Parse()` trong `init()` làm `go test` lỗi
  (`flag provided but not defined: -test.testlogfile`) và service có cờ riêng
  không chạy được.
