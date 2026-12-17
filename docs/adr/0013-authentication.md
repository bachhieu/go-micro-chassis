# 0013. Xác thực: kiểm token và đăng nhập là hai phần tách rời

- Status: Accepted
- Date: 2026-12-17

## Context

Service cần hai việc khác nhau mà hay bị gộp làm một:

1. **Kiểm token**: mỗi request mang `Authorization: Bearer <JWT>` do Keycloak
   (hoặc một OIDC provider khác) cấp. Service phải biết ai gọi và có quyền gì.
2. **Đăng nhập**: người dùng bấm "Đăng nhập bằng Google", service dẫn họ qua
   provider rồi nhận về thông tin của họ.

Phần lớn service chỉ cần việc 1. Cả hai phải chạy được với `transport/http` và
`transport/fiber`.

## Options considered

1. **Một package làm hết**, gồm cả session và JWT của service. Tiện, nhưng
   chassis phải quyết định thay service: lưu session ở đâu, sống bao lâu, thu hồi
   thế nào. Service chỉ kiểm token cũng phải kéo theo tất cả.
2. **Core giữ contract, hai adapter độc lập.** Core có `auth.User` và interface
   `auth.Authenticator`; transport có middleware; `auth/oidc` kiểm token,
   `auth/login` đăng nhập, mỗi cái một Go module.

## Decision

**Option 2.**

- `auth.User` là cách biểu diễn duy nhất của một người dùng, cho cả hai phần.
  Khóa của một tài khoản là cặp `Issuer` + `ID`, không phải email.
- Middleware nằm ở transport (`httpserver.Authenticate`,
  `fiberserver.Authenticate`) và chỉ biết interface, giống `idempotency`.
- `auth/oidc` kiểm chữ ký theo JWKS, `iss`, `aud`, `exp`, `nbf`:
  - Chỉ nhận thuật toán khóa công khai (RS, PS, ES, EdDSA), không nhận HS hay
    `none`.
  - `audience` bắt buộc. Thiếu nó, token cấp cho service khác cũng dùng được.
  - Từ chối token không có `exp`, và ID token hay refresh token của Keycloak
    (claim `typ` khác `Bearer`).
  - Tự giữ bộ khóa, vì thư viện go-oidc tải lại JWKS mỗi khi gặp chữ ký sai: ai
    cũng có thể bắt service gọi Keycloak liên tục. Ở đây chỉ tải lại khi gặp
    `kid` lạ, và cách nhau ít nhất 10 giây.
- Role của Keycloak lấy từ `realm_access.roles` và
  `resource_access.<client>.roles`, gộp thành một danh sách.
- `auth/login` trả về `auth.User` và dừng ở đó. **Service tự tạo session hoặc JWT
  của mình**, và không giữ token của provider.
- Trạng thái của một lần đăng nhập (`state`, `nonce`, PKCE verifier) nằm trong một
  cookie `HttpOnly`, `SameSite=Lax`, sống 10 phút, tiền tố `__Host-` khi chạy
  https. Không cần Redis. Cookie bị xóa ở callback, và `code` chỉ đổi được một lần
  ở provider.
- PKCE luôn bật, trừ Facebook vì luồng web của họ không công bố hỗ trợ.

## Consequences

Dễ hơn:
- Service chỉ kiểm token thì không kéo theo phần đăng nhập.
- Đổi Keycloak sang provider khác chỉ là đổi config.
- Test của service dùng một `Authenticator` giả.

Khó hơn / phải chấp nhận:
- Token bị thu hồi vẫn dùng được tới khi hết hạn: service không hỏi Keycloak ở mỗi
  request. Đặt access token sống ngắn.
- Keycloak chỉ đưa service vào `aud` khi client có audience mapper, hoặc khi người
  dùng có role của client đó. Đây là lỗi cấu hình hay gặp nhất.
- `Init` đọc discovery document, nên Keycloak phải chạy lúc service khởi động. Sau
  đó Keycloak chết thì token cũ vẫn kiểm được.
- Hai tab cùng đăng nhập một lúc: tab mở sau thắng, tab trước phải bấm lại.
- gRPC: `grpcserver.WithAuth` chặn mọi method không khai là public (thêm 2026-12-18).
