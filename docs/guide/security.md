# Security

Report vulnerabilities as [SECURITY.md](../../SECURITY.md) says.

## Audit

Checked against the code on 2026-12-18. **Gap** means that the service must do
it, or that a proxy in front must.

| Topic | State | Detail |
| --- | --- | --- |
| Secrets in config | Pass | References, `${env:NAME}` and `${file:/path}`. `config.Secret` prints as `[REDACTED]`. Errors name the key, never the value. |
| Secrets in logs | Pass | Attributes whose key contains a word of `logger.DefaultRedactKeys` are redacted, on every output. Add words with `log.redact_keys`. |
| Secrets inside a message | Gap | Only attributes are redacted. Never format a secret into a message, an error or a URL. |
| Secret rotation | Gap | Secrets are read once, at startup. Restart after a rotation. |
| Access log | Pass | Method, path, status, size and duration. No header, query or body. |
| Error answers | Pass | Callers get the code and the message of the `contract` error. The cause and the stack of a panic go to the log only. |
| Timeouts | Pass | The HTTP and Fiber servers have read, write and idle timeouts by default. |
| Body size, `transport/fiber` | Pass | 4 MiB by default. |
| Body size, `transport/http` | Gap | No limit. Use `http.MaxBytesReader` in the handler, as the examples do. |
| Header size, `transport/http` | Pass | The limit of `net/http`, 1 MiB. It cannot be configured. |
| Message size, `transport/grpc` | Pass | The limit of grpc-go, 4 MiB for a received message. |
| TLS of HTTP and Fiber servers | Gap | They serve plain text. End TLS at the ingress or the mesh. |
| TLS of the gRPC server | Manual | Pass `grpc.Creds` with `grpcserver.WithServerOptions`. |
| TLS of clients | Manual | `sqldb`: in the DSN (`sslmode=verify-full`). `mqtt` and `nats`: a `tls://` URL. `rabbitmq`: an `amqps://` URL. `kafka`: `tls: true`. `client/grpc`: on, unless `insecure: true`. `client/http`, OTLP and `storage/s3`: an `https://` endpoint. |
| TLS of `noti` | Pass | `noti/mail` uses TLS by default. With `tls: starttls` a server that does not offer it is an error. `tls: none` with a login is refused, except to this machine. |
| TLS of `redb` | Gap | There is no key for it. |
| Admin server | Pass | Listens on loopback by default. `pprof` is off by default and logs a warning when on. |
| Authentication of the admin server | Gap | None. If it listens on another address, protect it with a NetworkPolicy. |
| CORS | Pass | Off until `allow_origins` is set. |
| Authentication, roles | Manual | `auth/oidc` with `Authenticate` and `RequireRole` of `transport/http` or `transport/fiber`: a route without them is open. With `WithAuth` of `transport/grpc` every method needs a token, unless `WithPublic` names it. |
| Revoked tokens | Gap | A token works until it expires: the provider is not asked. Keep access tokens short-lived. |
| Encryption of stored data, passwords, signatures | Manual | Package `crypto`. |
| Stored responses of `idempotency` | Manual | Sent before the service authenticates, to a caller with the same key and `caller_headers` (`Authorization` and `Cookie` by default). Add the header of your API keys. The bodies are stored as they are, not encrypted. |
| Rate limit per user | Gap | Not part of the chassis: add middleware. |
| gRPC reflection | Pass | Off by default. |
| Container | Pass | The example runs as a user other than root, with a read-only file system and no capabilities. |
| Dependencies | Pass | `govulncheck` in CI, licenses checked, weekly Dependabot updates. |
| Release | Partial | An SBOM per module. Tags and artifacts are not signed. |

## For the author of a service

- Give secrets to the config file only as references.
- Limit the body of every request that has one, and validate it.
- Declare the errors that callers may see with `contract`. Any other error
  becomes a 500 without detail.
- Turn `pprof` on only while you debug, and only on loopback
  (`kubectl port-forward`).
