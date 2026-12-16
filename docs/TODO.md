# Kế hoạch triển khai

Các việc sẽ làm trong quá trình phát triển. Đánh dấu `[x]` khi xong và ghi
commit tương ứng.

## Developer experience

- [ ] Làm banner khởi động đẹp hơn (`app/banner.go`).
- [ ] Hot reload.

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

- [ ] Quy chuẩn log: xác định log những metric nào.
