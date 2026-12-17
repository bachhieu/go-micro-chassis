# Config reference

<!-- Written by "chassis config docs". Do not edit. -->

## `services.<name>`

`example.com/service.Config`: Config is the section of a service.

| Key | Type | Rules | Description |
| --- | --- | --- | --- |
| `mode` | `string` | `oneof=a b` | Mode is a\|b, on two lines. |
| `timeout` | `duration` |  | how long a \<name> waits |
| `clients.<name>.addrs` | `[]string` |  |  |
| `limits.max` | `int` | `gte=1` |  |
| `<name>.addrs` | `[]string` |  |  |
| `retries` | `int` |  |  |
