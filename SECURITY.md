# Security policy

## Supported versions

The project is pre-1.0. Only the latest release receives security fixes.

## Reporting a vulnerability

Do not open a public issue. Report privately through
[GitHub private vulnerability reporting](https://github.com/bachhieu/go-micro-chassis/security/advisories/new).

Include the affected version, a description of the issue and, if possible, a
minimal reproduction. You will get an acknowledgement as soon as possible.

## Scope

The chassis is shared infrastructure. Issues of particular interest:

- Secrets, tokens or credentials appearing in logs, errors, traces or debug
  endpoints
- Admin, metrics or pprof endpoints reachable without the documented binding
  and auth policy
- Unbounded input (body, header, URL size) or missing timeouts in transport
  defaults
- TLS configuration weaker than the documented baseline
