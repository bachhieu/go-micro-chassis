# Kế hoạch triển khai

Các việc sẽ làm trong quá trình phát triển. Đánh dấu `[x]` khi xong và ghi
commit tương ứng.

## Developer experience

- [x] Làm banner khởi động đẹp hơn (`app/internal/banner`, `90064eb`).
- [x] Hot reload: `make dev` (`.air.toml`).

## Config

- [ ] Nguồn config cắm thêm: `config.WithSource(name, func(ctx) (map[string]any, error))`
      cho Vault, Consul, etcd, AWS AppConfig. Thứ tự ưu tiên:
      struct → defaults → file → source → env → overrides; tham chiếu `${...}`
      vẫn được giải sau khi gộp. Mặc định vẫn giữ file làm manifest, chỉ dùng
      khi tổ chức bắt buộc config tập trung (cân nhắc: mất review qua git,
      Vault thành điểm chết khi khởi động).
- [ ] `app.WithConfigOptions(...)`: truyền `WithSecretProvider`/`WithSource`
      vào bootstrap của `app.Instance` mà vẫn giữ `--config` và tự tìm `config.yaml`.
- [ ] Hook xoay vòng secret (rotation): module nhận secret mới khi Vault đổi.

## Observability

- [x] Chạy và sửa test của module `observability`
      (`observability/observability_test.go`, đã bỏ `t.Skip`): kiểm tra
      `/metrics` có `chassis_module_up`, `chassis_worker_tasks_total`,
      `target_info{service_name=...}`, metrics Go runtime/process. Lần chạy
      đầu chậm vì phải biên dịch OTel SDK + Prometheus với `-race`.

- [x] Version chassis (`chassis`) trong mọi dòng log, không chỉ log của
      `app`: gắn ở handler gốc của `logger` thay vì `a.log.With`.
- [x] Metric pool DB theo semconv mới `db.client.connection.*`: otelsql dùng
      `db.sql.connection.*`, redisotel dùng `db.client.connections.*` (cũ).
      Cần collector riêng đọc `sql.DBStats` / `redis.PoolStats`.
- [x] Log gửi qua OTLP (`observability.logs`): chưa mang attr của context
      (`request_id`, ...), không áp dụng `log.sampling`, và chỉ đọc
      `redact_keys` của section `log`.
- [ ] Nạp thử `observability/monitoring` vào Grafana/Prometheus thật và chạy
      `promtool check rules`.

## Logging

- [x] Quy chuẩn log: log những gì, level nào, field nào (`docs/logging.md`, `4d46db9`).

## Bảo mật

- [ ] Mã hoá body ở tầng ứng dụng cho `transport/http` và `transport/fiber`,
      để proxy, ingress, log sau điểm kết thúc TLS không đọc được. Không thay
      TLS. Viết ADR 0016 trước.
      - HPKE (RFC 9180) theo mô hình Oblivious HTTP (RFC 9458), dùng
        `crypto/hpke` của stdlib: core không thêm dependency. Bộ cố định
        DHKEM(X25519, HKDF-SHA256), HKDF-SHA256, AES-256-GCM, không có option.
      - Server giữ cặp khoá trong section `crypto` (`${env:…}`/`${file:…}`),
        có `key-id` để thay khoá. Client mã hoá request bằng public key của
        server, gửi `Chassis-Encryption: v1.<key-id>.<enc>`; response mã hoá
        bằng khoá dẫn xuất từ phiên HPKE (`Export`), nên kẻ đứng giữa không
        thay được khoá của response.
      - `crypto/hpke.go`: phía server và phía client (cho Go client, test).
        `transport/encrypt` (như `transport/cors`): config, khớp route,
        envelope. Route chia `required`/`optional` trong
        `servers.<name>.encryption.routes`.
      - Chuỗi: … → Recover → encrypt → idempotent → handler, để idempotency
        lưu plain và mỗi lần retry được mã hoá bằng `enc` mới. Lỗi của chính
        tầng mã hoá trả 400 plain, thông báo chung. Không streaming/SSE trên
        route mã hoá; giới hạn kích thước.
      - Test: round trip, sửa byte, sai key-id, thay khoá, required/optional,
        idempotency replay, http và fiber giống nhau, test vector cho client
        JS/mobile.
      - Còn phải chốt: mã hoá cả request (mặc định có) hay chỉ response; gRPC
        (mặc định không, dùng `grpc.Creds`); phát public key ngoài luồng
        (mặc định) hay endpoint `GET /encryption-keys`; client bắt buộc JWE thì
        đổi thiết kế và core cần go-jose.

## Còn lại của Phase 6 và 7

- [ ] Service template: lệnh `chassis new` hoặc một repo mẫu.
- [ ] Bản phát hành đầu tiên: bỏ `replace` trong `go.mod` của các
      adapter, gắn tag. Chi tiết ở [releasing](guide/releasing.md#before-the-first-release).

## Sau phase cuối (Phase 7)

- [ ] Thông số Go runtime đặt được trong config: phần trăm memory limit (hiện
      cố định 80% trong `app/internal/bootstrap/memory.go`), `GOGC`,
      `GOMAXPROCS`. Env (`GOMEMLIMIT`, `GOGC`, `GOMAXPROCS`) vẫn thắng config.
      Mặc định giữ như hiện tại: service không phải đặt gì, chỉ cần memory
      limit của pod. Chỉ làm khi có service cần khác mặc định, vì env đã đủ
      cho phần lớn trường hợp.
