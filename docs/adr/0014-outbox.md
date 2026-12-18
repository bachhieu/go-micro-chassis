# 0014. Outbox: ghi DB và gửi message cùng thành công hoặc cùng không

- Status: Accepted
- Date: 2026-12-18

## Context

Service tạo đơn hàng trong DB rồi gửi message `orders.created`. Hai việc này không
chung một transaction: process chết ở giữa thì có đơn mà không có message, hoặc gửi
trước thì có message mà không có đơn. Không adapter nào trong `brokers` che được
khoảng hở này.

## Options considered

1. **Để service tự lo.** Mỗi service viết lại một lần, và hay sai ở chỗ nhiều
   replica hoặc message lỗi.
2. **Đọc log của DB (Debezium, CDC).** Không cần bảng riêng, nhưng thêm một hệ
   thống phải vận hành.
3. **Bảng outbox và một module gửi nền.** Message được ghi vào bảng trong cùng
   transaction với dữ liệu; module đọc bảng rồi gửi.

Với option 3, chọn cách chia việc giữa các replica:

- `SELECT ... FOR UPDATE SKIP LOCKED`: các replica gửi song song, nhưng mất thứ tự.
- Một replica gửi, khóa bằng advisory lock của chính DB: giữ được thứ tự, không cần
  Redis, và một replica là đủ nhanh.

## Decision

**Option 3, mỗi lúc một replica gửi** (`brokers/outbox`, Go module riêng).

- `Add(ctx, tx, msg)` nhận `*sql.Tx`, không nhận `*sql.DB`: gọi ngoài transaction thì
  mất hết ý nghĩa.
- Gửi xong thì **xóa dòng**, để bảng không phình. Cần lịch sử thì broker hoặc
  consumer giữ. Sửa ngày 2026-12-19: `keep` > 0 thì chỉ đặt `sent_at`, và xóa sau
  `keep` (mỗi phút, theo lô 1000 dòng), để tra lỗi ngay trong DB. Cột `sent_at` chỉ
  cần khi bật `keep`.
- Khóa và batch nằm trong cùng một transaction `READ COMMITTED`. PostgreSQL dùng
  `pg_try_advisory_xact_lock`, nên chạy được qua PgBouncer ở chế độ transaction. MySQL
  dùng `GET_LOCK`.
- `SELECT` không khóa dòng. Trên MySQL, khóa dòng sẽ chặn transaction đang ghi đơn
  hàng.
- **Message gửi lỗi không chặn message khác**: nó được hẹn lại sau 1s, 2s, 4s, tối đa
  1 phút. Riêng message cùng topic và cùng `Key` phía sau phải chờ, để giữ thứ tự.
- 5 lỗi liên tiếp thì coi như broker chết và nghỉ tới lượt sau.
- Message chỉ bị gác lại (`failed_at`) khi đã quá `give_up_after` (24h), không theo số
  lần thử. Broker chết một giờ cũng làm mọi message lỗi nhiều lần, và gác chúng lại lúc
  đó là mất message vì lỗi không phải của chúng.
- Trace đi theo message: `Add` ghi trace context vào header, lúc gửi thì nối tiếp.
- Bảng do service tạo bằng migration của mình (`schema/*.sql`). `Init` báo lỗi nếu thiếu
  bảng.

## Consequences

Dễ hơn:
- Không mất message khi process chết giữa chừng, hay khi broker chết.
- Đổi broker chỉ đổi `Publisher`.

Khó hơn / phải chấp nhận:
- Message có thể đến **hai lần**: process chết sau khi gửi mà chưa kịp xóa dòng. Handler
  phải chịu được, dựa vào `Message.ID`: `brokers/inbox` (ADR 0015) làm việc này.
- Message đến trễ tối đa một `poll_interval` (1s).
- Hai transaction cùng ghi một `Key` một lúc thì message đi theo thứ tự ghi vào bảng, không
  theo thứ tự commit. Khóa dòng dữ liệu (đơn hàng) trước khi gọi `Add` thì hết.
- Không có `Key` thì thứ tự không được bảo đảm khi có lỗi.
- Message bị gác lại phải có người xem. Có metric và log `error` cho việc này.
- Một replica gửi tuần tự: khoảng vài trăm tới vài nghìn message mỗi giây, tùy broker.
