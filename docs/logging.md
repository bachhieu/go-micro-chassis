# Quy chuẩn log

Áp dụng cho chassis và mọi service viết trên nó. Cách cấu hình (`log.*`,
`servers.<name>.access_log`, `slow_threshold`) nằm trong
[`config.yaml`](../config.yaml), trang này chỉ nói **log cái gì, level nào,
field tên gì**.

## Cách gọi

```go
logger.Info(ctx, "order created", "order_id", o.ID)
logger.Error(ctx, "charge failed", "order_id", o.ID, "err", err)
```

- Luôn truyền `ctx` của request: `request_id`, `trace_id` và `span_id` lấy từ đó.
- Message là câu cố định, viết thường, tiếng Anh. Giá trị thay đổi nằm ở field,
  không ghép vào message: lọc và đếm log dựa vào message.
- Trả lỗi lên trên **hoặc** log, không làm cả hai. Mỗi sự kiện chỉ một dòng log.
- Field dùng cho nhiều dòng: `ctx = logger.WithAttrs(ctx, "order_id", id)`.

## Level

| Level | Khi nào | Ví dụ |
|---|---|---|
| `error` | Một việc đã hỏng hẳn, cần người xem | Request trả 5xx, message bị bỏ hoặc vào dead letter, module bắt buộc lỗi, panic |
| `warn` | Có vấn đề nhưng service vẫn chạy hoặc sẽ tự thử lại | Request hoặc câu SQL chậm, message đang thử lại, mất kết nối, module tùy chọn lỗi |
| `info` | Mốc bình thường của service và của nghiệp vụ | Server mở cổng, module sẵn sàng, đơn hàng được tạo |
| `debug` | Chi tiết để tìm lỗi, tắt ở production | Giá trị trung gian, nhánh đã đi qua |

Lỗi do client (4xx) **không** phải `error`: access log của nó ở `info`.

## Field chuẩn

Chassis tự thêm, không log giá trị khác dưới các tên này:

| Field | Ý nghĩa |
|---|---|
| `service`, `version`, `env`, `instance` | Process nào |
| `chassis` | Phiên bản chassis, khi binary có |
| `request_id` | Request nào |
| `trace_id`, `span_id` | Trace nào, khi có span |

Tự log, và chỉ dùng đúng tên này:

| Field | Ý nghĩa |
|---|---|
| `err` | Lỗi, truyền nguyên `error`, không gọi `err.Error()` |
| `duration` | Việc đó mất bao lâu, kiểu `time.Duration` |
| `module` | Tên module: server, consumer, pool, sink |

- Tên field viết `snake_case`. ID ghi rõ là ID của gì: `order_id`, không phải `id`.
- `duration` được ghi dạng `525µs`, `1.2s` ở mọi format. Trên Loki lọc được bằng
  `| json | duration > 1s`.
- `err` của module là một nhóm: `err.module`, `err.phase`, `err.code`, `err.cause`.
- `format: console` ẩn field lấy từ `ctx` (các field tự thêm ở trên và field của
  `logger.WithAttrs`), trừ `request_id`. Muốn hiện thêm thì khai trong
  `log.context.extend`. `json`, `text`, file và sinks luôn có đủ.

## Chassis đã log sẵn

Service không log lại những việc này.

| Sự kiện | Level | Message | Field riêng |
|---|---|---|---|
| Request http, fiber | `info`; `warn` khi chậm; `error` khi 5xx; client ngắt kết nối (http) là 499, không phải lỗi | `http request` | `method`, `path`, `status`, `bytes`, `duration`, `slow` |
| Request grpc | như trên; `error` khi lỗi phía server | `grpc call` | `method`, `code`, `duration`, `slow` |
| Nguyên nhân của lỗi 5xx | `error` | `http request failed`, `grpc call failed` | `err` |
| Panic trong handler | `error` | `http handler panic`, `grpc handler panic` | `panic`, `stack` |
| Client SQL, Redis sẵn sàng | `info` | `sql clients ready`, `redis clients ready` | `module`, `clients` |
| Migration đã chạy | `info` | `migration applied` | `migration_version`, `name`, `duration` |
| Câu SQL chậm | `warn` | `slow query` | `client`, `operation`, `query`, `duration` |
| Idempotency key không kiểm tra được (route `optional`), không giải phóng được | `warn` | `idempotency key not checked`, `idempotency key not released, ...` | `err` |
| Kênh noti sẵn sàng | `info` | `notification clients ready` | `module`, `clients` |
| Client S3, đăng nhập, HTTP, gRPC sẵn sàng | `info` | `clients ready` | `module`, `clients` |
| Bộ kiểm token sẵn sàng | `info` | `token verifier ready` | `module`, `issuer`, `audience` |
| Request bị từ chối vì token (401) | `debug` | `request not authenticated` | `err` |
| Idempotency bật, lúc server khởi động | `info` | `idempotency enabled` | `module`, `store`, `required`, `optional` |
| Response idempotent không lưu được | `error` | `idempotent response not stored, ...` | `err` |
| Server mở cổng, đang tắt | `info` | `... server listening`, `... server draining` | `module`, `addr` (khi mở cổng) |
| Vòng đời app | `info` | `app running`, `app stopping`, `app draining: ...`, `app stopped` | `duration` (`app running`), `drain_delay` (`app draining`) |
| Vòng đời module | `info` | `module initialized`, `module ready`, `module stopped` | `module`, `duration` |
| Module lỗi | `error`; `warn` nếu tùy chọn | `module failed`, `optional module failed, app degraded` | `err` |
| Module tùy chọn thử lại `Init` | `warn` khi lỗi; `info` khi được | `optional module init retry failed`, `optional module recovered` | `module`, `attempt`, `next_in`, `err` |
| Health check lỗi | `warn` | `health check failed` | `module`, `optional`, `err` |
| Kết nối broker | `info`; `warn` khi mất kết nối | `... connected`, `... reconnected`, `... connection lost, reconnecting` | `module`, `err` |
| Consumer bắt đầu nhận | `info` | `consumer started` | `module`, và `group`, `stream`... tùy broker |
| Không đọc được từ broker | `warn` | `consumer read failed`, `consumer poll failed` | `module`, `err` |
| Message thử lại | `warn` | `message handler failed, retrying` | `topic`, `message_id`, `attempt`, `wait`, `err` |
| Message bị bỏ hoặc vào dead letter | `error` | `message handler gave up, ...` | `topic`, `message_id`, `attempts`, `err` |
| Message giao quá `max_deliveries` lần | `error` | `message delivered too often, not handled` | `module`, `message_id`, `outcome`, `err` |
| Không gửi được vào dead letter | `error` | `dead letter publish failed, ...` | `module`, `topic`, `err` |
| Job, task lỗi | `error` | `scheduled job failed`, `worker task failed` | `module`, `job` (scheduler), `err` |
| Job bị bỏ qua vì lần trước chưa xong | `warn` | `scheduled job skipped: ...` | `module`, `job` |
| Replica nhận việc chạy job (`single_replica`) | `info` | `scheduler runs the jobs of all replicas` | `module` |
| Mất khóa, hoặc không lấy được khóa của scheduler | `warn` | `scheduler lost its lock, ...`, `scheduler cannot get its lock, ...` | `module`, `err` |
| Không trả được khóa Redis | `warn` | `lock not released, it expires by itself` | `key`, `ttl`, `err` |
| Gọi service khác | như request; mặc định chỉ log khi chậm | `http call`, `grpc client call`, `grpc client stream opened` | `client`, `method`, `path` và `status` (http), `code` (grpc), `duration` |
| Outbox chưa gửi được message, sẽ thử lại | `warn` | `outbox message not sent, it is tried again` | `module`, `message_id`, `topic`, `err` |
| Outbox gác lại message quá hạn | `error` | `outbox message set aside` | `module`, `id`, `message_id`, `topic`, `attempts`, `err` |
| Outbox không chạy được (DB hoặc broker chết) | `error` | `outbox cannot send` | `module`, `err` |
| Inbox nhận lại message đã xử lý, bỏ qua | `info` | `inbox message already handled` | `module`, `message_id`, `topic` |
| Inbox không xóa được message cũ, sẽ thử lại | `warn` | `inbox cannot forget old messages, it tries again` | `module`, `err` |
| Sink log lỗi, mất log, chạy lại | `warn`; `info` khi chạy lại | `log sink failed`, `log records not delivered`, `log sink recovered` | `module`, `dropped`, `err` |
| Telemetry cuối không gửi được lúc tắt | `warn` | `last telemetry not exported` | `module`, `err` |
| Circuit breaker đổi trạng thái | `warn` | `circuit breaker state changed` | `breaker`, `from`, `to` |

- Access log tắt bằng `access_log: false`; request chậm vẫn được log.

## Service nên log

- Việc nghiệp vụ đã xong và đáng nhớ: tạo đơn, hủy đơn, đổi quyền (`info`).
- Nhánh dự phòng: cache lỗi nên đọc thẳng database (`warn`).
- Lỗi mà không ai ở trên nhận được, như trong goroutine chạy nền (`error`).

Không log: bước vào và ra khỏi từng func (dùng span), từng phần tử trong vòng
lặp (log một dòng tổng kết), số liệu để đếm (dùng metric, xem
[`metrics.md`](metrics.md)).

## Không bao giờ log

Mật khẩu, token, API key, `Authorization`, `Cookie`, DSN, dữ liệu cá nhân, body
của request và response.

Logger thay bằng `[REDACTED]` giá trị của field có **tên** chứa `password`,
`passwd`, `secret`, `token`, `authorization`, `cookie`, `api_key`, `apikey`,
`private_key`, `credential` hoặc `dsn`. Thêm từ khác bằng `log.redact_keys`. Nó
không đọc nội dung: mật khẩu nằm trong message hoặc trong `err` vẫn lộ.
