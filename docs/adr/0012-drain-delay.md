# 0012. Drain delay: vẫn phục vụ một lúc sau khi nhận tín hiệu dừng

- Status: Accepted
- Date: 2026-12-17
- Settles: B5 (mục 1.2 của architecture plan)

## Context

Khi xóa một pod, Kubernetes gửi SIGTERM và gỡ pod khỏi danh sách endpoint **cùng
lúc**, không chờ nhau. kube-proxy, ingress và service mesh cần thêm vài giây mới
biết. Nếu server đóng cổng ngay khi nhận SIGTERM, request gửi tới trong vài giây
đó bị từ chối, và chuyện này lặp lại ở mỗi lần deploy.

Trước ADR này, app chuyển readiness sang false rồi dừng transport ngay. Thêm nữa,
`shutdown_timeout` mặc định 30s, bằng đúng `terminationGracePeriodSeconds` mặc
định của Kubernetes, nên không còn chỗ cho khoảng chờ nào.

## Options considered

1. **`preStop: sleep` trong manifest** — không cần code. Nhưng service nào quên
   thì rớt request mà không ai biết, và readiness vẫn true trong lúc chờ.
2. **Khoảng chờ trong từng HTTP/gRPC server** — phải làm ở mọi transport, và các
   transport chờ nối tiếp nhau.
3. **Khoảng chờ trong app, trước khi dừng module đầu tiên** — một chỗ, áp dụng
   cho mọi transport.

Mặc định: 0 (service tự bật) hoặc 5s.

## Decision

**Option 3, khóa `app.lifecycle.drain_delay`, mặc định 5s.**

- Nhận yêu cầu dừng: state chuyển sang stopping, `/readyz` trả 503, `/healthz`
  vẫn 200. Mọi module chạy tiếp, server vẫn nhận và trả lời request. Hết
  `drain_delay` mới dừng module theo thứ tự ngược như cũ.
- Khoảng chờ **nằm trong** `shutdown_timeout`: các module chia nhau phần còn lại.
  `shutdown_timeout` mặc định giảm từ 30s xuống 25s để cả quá trình xong trước
  hạn 30s của Kubernetes.
- `drain_delay` phải nhỏ hơn `shutdown_timeout`; sai thì app không khởi động.
- Không chờ khi khởi động thất bại, hoặc khi app dừng vì một module bắt buộc
  hỏng: không nên giữ một instance hỏng phục vụ tiếp.
- Đặt 0 để tắt, dùng khi dev và trong test.

## Consequences

Dễ hơn:
- Deploy không làm rớt request, service không phải cấu hình gì.

Khó hơn / phải chấp nhận:
- Mọi lần dừng bình thường lâu thêm 5s. Chạy local với config mặc định thì Ctrl+C
  cũng chờ; file config cho dev nên đặt `drain_delay: 0s`.
- Trong lúc chờ, Ctrl+C lần hai không rút ngắn được.
- Service đặt `shutdown_timeout` từ 5s trở xuống phải đặt thêm `drain_delay`.
- Service cần chờ lâu hơn phải tăng cả `shutdown_timeout` và
  `terminationGracePeriodSeconds`.
