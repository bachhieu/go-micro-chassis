# 0015. Inbox: xử lý mỗi message một lần

- Status: Accepted
- Date: 2026-12-19

## Context

Broker giao message ít nhất một lần, `brokers/outbox` (ADR 0014) cũng vậy: process chết
sau khi gửi mà chưa xóa dòng thì message đi lần nữa, cùng `Message.ID`. Handler nào
cũng phải chịu được việc này. Mỗi service tự viết bảng "message đã xử lý" thì viết lại
một lần mỗi service, và hay quên hai chỗ: ghi bảng đó cùng transaction với thay đổi, và
dọn bảng.

## Options considered

1. **Để handler tự làm cho idempotent** (UPSERT, kiểm tra trạng thái). Không cần bảng,
   nhưng không phải thay đổi nào cũng làm được như vậy (cộng tồn kho, gửi thông báo).
2. **Ghi ID vào Redis với TTL.** Nhanh, nhưng không chung transaction với DB: chết giữa
   hai việc thì mất thay đổi hoặc xử lý lại.
3. **Bảng inbox trong DB của service**, ghi ID cùng transaction với thay đổi.

## Decision

**Option 3** (`brokers/inbox`, Go module riêng, đi cặp với `brokers/outbox`).

- `Claim(ctx, tx, msg)` nhận `*sql.Tx` của caller, như `outbox.Add`: service nào cần
  transaction riêng (đặt tenant cho RLS trước chẳng hạn) vẫn dùng được.
- `Handler(fn)` cho trường hợp thường: inbox tự mở transaction, `Claim`, gọi `fn`,
  commit. `fn` lỗi thì rollback, message được giao lại và xử lý lại.
- Khóa của bảng là `(consumer, message_id)`, `consumer` là tên inbox: nhiều inbox dùng
  chung một bảng, và hai consumer khác nhau cùng nhận một message thì mỗi bên xử lý
  một lần.
- Hai replica nhận cùng message một lúc: `INSERT` thứ hai chờ transaction đầu. Đầu
  commit thì thứ hai bỏ qua, đầu rollback thì thứ hai xử lý.
- Message không có ID là lỗi vĩnh viễn (`retry.Permanent`): thử lại cũng không có ID,
  nên đưa vào dead letter.
- Module xóa dòng cũ hơn `keep` (mặc định 7 ngày), mỗi `purge_interval`, theo lô 1000
  dòng để không giữ khóa lâu.
- MySQL dùng `ON DUPLICATE KEY UPDATE`, không dùng `INSERT IGNORE`: `IGNORE` biến cả lỗi
  khác (ID quá dài) thành cảnh báo.

## Consequences

Dễ hơn:
- Outbox + inbox: một thay đổi ở service A dẫn tới đúng một thay đổi ở service B, dù
  process hay broker chết ở bất kỳ bước nào.

Khó hơn / phải chấp nhận:
- Thêm một `INSERT` mỗi message, và một bảng mỗi DB.
- Bản sao đến sau `keep` được xử lý lại. `keep` phải dài hơn thời gian broker còn có
  thể giao lại (retention hoặc dedup window của stream).
- Chỉ đúng khi thay đổi của handler nằm trong DB đó. Gọi API bên ngoài trong `fn` vẫn có
  thể chạy hai lần (`fn` gọi xong rồi commit lỗi).
- Trên MySQL, DSN đặt `clientFoundRows=true` làm bản sao bị coi là message mới.
