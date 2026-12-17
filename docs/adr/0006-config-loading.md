# 0006. Config global: koanf, YAML/JSON, env `__`, UnmarshalKey theo section và Get kiểu Viper

- Status: Accepted
- Date: 2026-12-15

## Context

Mọi service cần đọc config từ default, file và biến môi trường, với thứ tự ưu
tiên rõ ràng, parse được kiểu (duration, số, bool) và validate trước khi dùng.
Plan (mục 2.1) đã chọn koanf và thứ tự `defaults → file → env → overrides`.

Mỗi module (HTTP server, client manager SQL/Redis…) chỉ cần **section của
mình**. Theo cùng hướng với ADR 0003, module tự lấy config khi được tạo thay vì
`main` phải đọc toàn bộ struct rồi truyền từng phần xuống.

## Options considered

- Format: chỉ YAML / YAML + JSON / YAML + JSON + TOML.
- Env: `PREFIX_A__B` (dấu `__` phân cấp) / `PREFIX_A_B`.
- Validation: method `Validate()` / struct tag (go-playground/validator) / cả hai.
- Cách truy cập:
  1. `Load(defaults)` trả cả struct, `main` truyền xuống module (không global).
  2. Config global: `Init` một lần, module gọi `UnmarshalKey(section, &cfg)`.
  3. Như (2) và thêm `GetString`, `GetInt`… theo key kiểu Viper.
- Dùng thẳng thư viện Viper: loại, vì kéo quá nhiều dependency (vượt budget
  của core), gộp key không phân biệt hoa thường, và env dùng `_` gây nhập nhằng.
- Secret reference `${secret:name}`: làm cùng config / để sau.

## Decision

**Config global, đọc file/env một lần; module lấy section bằng `UnmarshalKey`;
có thêm `Get*` kiểu Viper. Bỏ API `Load` không global — chỉ một cách dùng.**

```go
// main.go không gọi gì: lần đọc đầu tiên nạp file của --config, hoặc config.yaml

// trong module: giá trị hiện có của struct là default
cfg := HTTPConfig{Addr: ":8080", ReadTimeout: 5 * time.Second}
if err := config.UnmarshalKey("http", &cfg); err != nil {
    return err
}

// ở bất kỳ đâu: giá trị lẻ
level := config.GetString("log.level")
```

- **Thư viện:** koanf v2. Không tự viết parser.
- **Format:** YAML (`.yaml`, `.yml`) và JSON (`.json`), chọn theo đuôi file.
  Đuôi khác hoặc file không tồn tại thì trả lỗi.
- **Thứ tự ưu tiên cố định**, không phụ thuộc thứ tự truyền option:
  `giá trị struct → WithDefaults → file(s) → env → overrides`. Giá trị struct
  chỉ áp dụng cho `UnmarshalKey`; `Get*` bắt đầu từ `WithDefaults`. Nhiều file
  thì file sau ghi đè file trước.
- **Env:** `PREFIX_` + key, `__` phân cấp, `_` đơn giữ nguyên, không phân biệt
  hoa thường. `APP_SQL__MASTER_1__DSN` → `sql.master_1.dsn`.
  Config của process luôn đọc env với prefix `APP`, nhưng chỉ nhận biến có `__`:
  một biến như `APP_LOG`, hay `APP_PORT` mà Kubernetes tự đặt cho Service tên
  `app`, không được đè lên cả section. Key có dấu `-` không ghi đè được bằng env.
  Chuỗi từ env được chuyển sang kiểu của field; `GetStringSlice` tách chuỗi
  theo dấu phẩy.
- **`UnmarshalKey(key, &out)`:**
  - `out` phải là con trỏ tới struct; key rỗng là toàn bộ config.
  - Field đã có giá trị trong `*out` là default.
  - **Key thừa:** config của process bỏ qua key không khớp field nào. Config
    tạo bằng `New` thì báo lỗi (tắt bằng `WithAllowUnknownKeys()`). Key của section khác không bị kiểm.
  - Validate xong mới ghi vào `*out`; lỗi thì `*out` giữ nguyên. Map/slice của
    giá trị default không bị sửa.
- **Validation: cả hai**, theo thứ tự: tag `validate:"..."`
  (go-playground/validator), rồi method `Validate() error` nếu struct có.
  Lỗi chỉ ghi đường dẫn field và rule (`app.lifecycle.startup_timeout: gt=0`),
  không ghi giá trị.
- **`Get*`:** `GetString`, `GetInt`, `GetInt64`, `GetFloat64`, `GetBool`,
  `GetDuration`, `GetStringSlice`, `GetStringMap`, `Exists`. Key không có (kể
  cả gõ nhầm) thì trả zero value, không báo lỗi; các hàm kiểu đơn nhận thêm giá
  trị mặc định: `GetInt("pool.size", 10)`.
- **Global state:** lần đọc đầu tiên tự nạp config: file của `--config`, nếu
  không có thì `config.yaml`, nếu không có file thì config rỗng; rồi tới env
  `APP_...` ghi đè. Không còn `Init`. File hỏng: `UnmarshalKey` trả lỗi, `Get*` panic.
  API global bọc kiểu `*config.Config` có export (`config.New`), cùng pattern
  với ADR 0003. Test dùng `config.New` hoặc `t.Cleanup(config.ReplaceCfg(c))`.
- **Secret reference:** `${env:NAME}` và `${file:/path}`, giải một lần khi nạp;
  nguồn khác thêm bằng `WithSecretProvider` (chỉ với `New`). Không giải được thì
  service không khởi động.
- **Không hot reload.**

## Consequences

Dễ hơn:
- File và env chỉ đọc một lần, không cần gọi gì trước; module tự lấy section của nó, `main` gọn.
- Section có kiểu, có default trong code module, được validate và strict.
- Ai quen Viper dùng được `GetString`… ngay.

Khó hơn / phải chấp nhận:
- Config là global state — thêm ngoại lệ thứ hai bên cạnh client manager của
  ADR 0003. Test dùng config global không chạy `t.Parallel()` với nhau.
- Env mà `main` đặt phải có trước lần đọc đầu tiên.
- Strict chỉ trong từng section: key gõ nhầm ở cấp section (`htpp:`) không bị
  phát hiện vì không module nào đọc nó. `Get*` gõ nhầm key cũng không báo lỗi —
  ưu tiên `UnmarshalKey` cho config của module.
- Mọi field phải có tag `koanf` viết thường, vì key từ env được chuyển về chữ
  thường.
- Core thêm 2 dependency family: koanf (kèm mapstructure, fatih/structs) và
  go-playground/validator. Cộng OpenTelemetry API và goleak dự kiến là 4 family,
  sát giới hạn < 5.
