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
      vào bootstrap của `app.New` mà vẫn giữ `--config` và tự tìm `config.yaml`.
- [ ] Hook xoay vòng secret (rotation): module nhận secret mới khi Vault đổi.

## Observability

- [x] Chạy và sửa test của module `observability`
      (`observability/observability_test.go`, đã bỏ `t.Skip`): kiểm tra
      `/metrics` có `chassis_module_up`, `chassis_worker_tasks_total`,
      `target_info{service_name=...}`, metrics Go runtime/process. Lần chạy
      đầu chậm vì phải biên dịch OTel SDK + Prometheus với `-race`.

## Logging

- [ ] Quy chuẩn log: xác định log những metric nào.
