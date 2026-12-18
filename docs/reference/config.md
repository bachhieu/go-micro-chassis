# Config reference

<!-- Written by "chassis config docs". Do not edit. -->

## `inbox.Config`

`github.com/bachhieu/go-micro-chassis/brokers/inbox.Config`: Config is the section of an inbox.

| Key | Type | Rules | Description |
| --- | --- | --- | --- |
| `sql_client` | `string` |  | SQLClient is the sqldb client of the database that has the table, such as "master". It is required. |
| `table` | `string` |  | Table is the name of the table. Several inboxes may share it: each row carries the name of its inbox. |
| `keep` | `duration` |  | Keep is how long a handled message is remembered. A copy that arrives later is handled again: keep it longer than the broker may deliver a message again, such as the retention or the dedup window of the stream. |
| `purge_interval` | `duration` |  | PurgeInterval is how often the messages older than keep are forgotten. |

## `outbox.Config`

`github.com/bachhieu/go-micro-chassis/brokers/outbox.Config`: Config is the section of an outbox.

| Key | Type | Rules | Description |
| --- | --- | --- | --- |
| `sql_client` | `string` |  | SQLClient is the sqldb client of the database that has the table, such as "master". It is required. |
| `table` | `string` |  | Table is the name of the table. |
| `poll_interval` | `duration` |  | PollInterval is how long to wait before looking for new messages, once all are sent. |
| `batch_size` | `int` |  | BatchSize is how many messages are sent in one transaction. That many may arrive twice after a crash. |
| `publish_timeout` | `duration` |  | PublishTimeout bounds the sending of one message. |
| `give_up_after` | `duration` |  | GiveUpAfter sets a message aside that could not be sent for this long: it stays in the table with failed_at set. |
| `keep` | `duration` |  | Keep is how long a sent message stays in the table, with sent_at set, to look into a problem. 0 deletes it once it is sent; more needs the column sent_at. |

## `fluentd.Config`

`github.com/bachhieu/go-micro-chassis/logger/fluentd.Config`: Config is the config section of the module, log.sinks.fluentd.

| Key | Type | Rules | Description |
| --- | --- | --- | --- |
| `addr` | `string` |  | Addr is the host:port of the forward input. |
| `tag` | `string` |  | Tag routes the records in Fluentd. Empty means the service name (app.name), then "app". |
| `tls` | `bool` |  | TLS connects with TLS and verifies the certificate of the server. |
| `timeout` | `duration` |  | Timeout bounds the connection and each write. |
| `queue_size` | `int` |  | QueueSize is how many records wait to be sent. A record logged while the queue is full is dropped: logging never blocks the service. |
| `batch_size` | `int` |  | BatchSize is the most records sent at once. |
| `flush_interval` | `duration` |  | FlushInterval is how long a record waits for others to fill its batch. |

## `loki.Config`

`github.com/bachhieu/go-micro-chassis/logger/loki.Config`: Config is the config section of the module, log.sinks.loki.

| Key | Type | Rules | Description |
| --- | --- | --- | --- |
| `url` | `string` |  | URL is the address of Loki, such as http://loki:3100. Required. |
| `labels` | `map[string]string` |  | Labels are added to those of every stream: service, env and level. Keep to values that rarely change, never an ID: each set of values is a stream of its own in Loki. |
| `tenant_id` | `string` |  | TenantID is the X-Scope-OrgID header of a multi-tenant Loki. |
| `username` | `string` |  | Username and Password turn on basic authentication. |
| `password` | `secret` |  |  |
| `timeout` | `duration` |  | Timeout bounds one push. |
| `queue_size` | `int` |  | QueueSize is how many records wait to be sent. A record logged while the queue is full is dropped: logging never blocks the service. |
| `batch_size` | `int` |  | BatchSize is the most records sent at once. |
| `flush_interval` | `duration` |  | FlushInterval is how long a record waits for others to fill its batch. |

## `discord.ClientConfig`

`github.com/bachhieu/go-micro-chassis/noti/discord.ClientConfig`: ClientConfig is the config of one client, noti.discord.\<name>.

| Key | Type | Rules | Description |
| --- | --- | --- | --- |
| `token` | `secret` |  | Token is the bot token of the Discord developer portal, without the "Bot " prefix. Required. |
| `channel_id` | `string` |  | ChannelID is the channel of the messages that set none. The bot needs the permission to send messages there. |
| `timeout` | `duration` |  | Timeout bounds sending one message. |
| `api_url` | `string` |  | APIURL is the address of the Discord API with its version, for a proxy. |

## `firebase.ClientConfig`

`github.com/bachhieu/go-micro-chassis/noti/firebase.ClientConfig`: ClientConfig is the config of one client, noti.firebase.\<name>.

| Key | Type | Rules | Description |
| --- | --- | --- | --- |
| `credentials` | `secret` |  | Credentials is the content of the service account key file (JSON) of the Firebase project, usually ${file:/run/secrets/firebase.json}. Required. |
| `timeout` | `duration` |  | Timeout bounds one call, the retries of the SDK included. |

## `mail.ClientConfig`

`github.com/bachhieu/go-micro-chassis/noti/mail.ClientConfig`: ClientConfig is the config of one client, noti.mail.\<name>.

| Key | Type | Rules | Description |
| --- | --- | --- | --- |
| `host` | `string` |  | Host is the SMTP server, such as email-smtp.eu-west-1.amazonaws.com. Required. |
| `port` | `int` |  |  |
| `tls` | `string` |  | TLS is TLSImplicit, TLSStartTLS or TLSNone. |
| `username` | `string` |  | Username and Password log in; without a username there is no login. The server must offer AUTH PLAIN. With TLSNone they are only for this machine. |
| `password` | `secret` |  |  |
| `from` | `string` |  | From is the sender of the messages that set none, such as "Orders \<no-reply@example.com>". |
| `timeout` | `duration` |  | Timeout bounds sending one message. |

## `telegram.ClientConfig`

`github.com/bachhieu/go-micro-chassis/noti/telegram.ClientConfig`: ClientConfig is the config of one client, noti.telegram.\<name>.

| Key | Type | Rules | Description |
| --- | --- | --- | --- |
| `token` | `secret` |  | Token is the bot token given by @BotFather. Required. |
| `chat_id` | `string` |  | ChatID is the chat of the messages that set none: an ID, or @name for a public channel. |
| `timeout` | `duration` |  | Timeout bounds sending one message. |
| `api_url` | `string` |  | APIURL is the address of the Bot API, for a proxy or a self-hosted server. |

## `app`

`github.com/bachhieu/go-micro-chassis/app.Config`: Config is the "app" config section: who this service instance is, where it runs and, in Lifecycle, how it runs its modules.

| Key | Type | Rules | Description |
| --- | --- | --- | --- |
| `name` | `string` |  | Name is the service name, e.g. "notification-service". |
| `version` | `string` |  | Version is the service version, e.g. "1.4.2" or a commit hash. |
| `environment` | `string` |  | Environment is the deployment environment, e.g. "dev", "staging", "production". |
| `datacenter` | `string` |  | Datacenter is the datacenter, region or zone the instance runs in. |
| `node` | `string` |  | Node is the machine or Kubernetes node the instance runs on. |
| `hostname` | `string` |  | Hostname is the host name of the process (the pod name in Kubernetes). |
| `pod_name` | `string` |  | PodName is the Kubernetes pod name. |
| `pod_ip` | `string` |  | PodIP is the Kubernetes pod IP. |
| `addr` | `string` |  | Addr is the main address the service listens on, e.g. ":8080". |
| `instance_id` | `string` |  | InstanceID identifies this process among the instances of the service. It is never empty once resolved by the app. |
| `lifecycle.startup_timeout` | `duration` | `gt=0` | StartupTimeout is the time each module gets for Validate, for Init and for Start to call ready. |
| `lifecycle.total_startup_timeout` | `duration` | `gte=0` | TotalStartupTimeout limits the whole startup; 0 means no limit. |
| `lifecycle.shutdown_timeout` | `duration` | `gt=0` | ShutdownTimeout is the total time of a shutdown: DrainDelay, then all modules stopping. |
| `lifecycle.drain_delay` | `duration` | `gte=0` | DrainDelay is how long the app still serves, not ready, once asked to stop: load balancers need that time to stop sending requests (ADR 0012). It must be shorter than ShutdownTimeout; 0 stops at once. |
| `lifecycle.health_timeout` | `duration` | `gt=0` | HealthTimeout is the time each module health check may take. |
| `lifecycle.health_cache_ttl` | `duration` | `gte=0` | HealthCacheTTL is how long health results are reused; 0 disables the cache. |
| `lifecycle.optional_retry.enabled` | `bool` |  |  |
| `lifecycle.optional_retry.initial` | `duration` | `gt=0` | Initial is the first wait, doubled after each failure up to Max. |
| `lifecycle.optional_retry.max` | `duration` | `gt=0` |  |

## `auth.login`

`github.com/bachhieu/go-micro-chassis/auth/login.ClientConfig`: ClientConfig is the config of one client, auth.login.\<name>.

| Key | Type | Rules | Description |
| --- | --- | --- | --- |
| `provider` | `string` |  | Provider is keycloak, google, facebook, github or oidc. Required. |
| `issuer` | `string` |  | Issuer is the URL of the provider, for keycloak and oidc only. For Keycloak: https://\<host>/realms/\<realm>. |
| `client_id` | `string` |  | ClientID and ClientSecret are those that the provider gave to the service. Required. |
| `client_secret` | `secret` |  |  |
| `redirect_url` | `string` |  | RedirectURL is the URL of the callback route of the service, exactly as it is registered at the provider. It must be https, except on this machine. Required. |
| `scopes` | `[]string` |  | Scopes replace the default ones, which ask for the name and the email. |
| `timeout` | `duration` |  | Timeout bounds one request to the provider. |

## `auth.oidc`

`github.com/bachhieu/go-micro-chassis/auth/oidc.Config`: Config is the config section auth.oidc.

| Key | Type | Rules | Description |
| --- | --- | --- | --- |
| `issuer` | `string` |  | Issuer is the URL of the provider, exactly as in the claim iss of its tokens. For Keycloak: https://\<host>/realms/\<realm>. Required. |
| `audience` | `string` |  | Audience is this service in the claim aud, usually its client ID. Required: without it, a token made for another service would work here. In Keycloak, a token has it when the client that asked for the token has an audience mapper, or when the user has a role of this client. |
| `timeout` | `duration` |  | Timeout bounds one request to the provider. |

## `clients.grpc`

`github.com/bachhieu/go-micro-chassis/client/grpc.ClientConfig`: ClientConfig is the config of one client.

| Key | Type | Rules | Description |
| --- | --- | --- | --- |
| `target` | `string` |  | Target is the address, such as orders:50051. It is required. With several replicas on Kubernetes, use a headless Service: the calls are spread over the addresses that its DNS name returns. |
| `insecure` | `bool` |  | Insecure connects without TLS, for a network that is trusted. By default the server needs a certificate that the system trusts. |
| `timeout` | `duration` |  | Timeout bounds a unary call, its retries included. A stream has no timeout: it lives as long as its context. |
| `keepalive_time` | `duration` |  | KeepaliveTime is how long a connection with calls may be silent before it is checked, so that the loss of a server is noticed. A gRPC server closes connections that are checked more often than it allows, every 5m by default. |
| `access_log` | `bool` |  | AccessLog logs every call. It is off by default. |
| `slow_threshold` | `duration` |  | SlowThreshold logs a unary call that took this long or longer at warn level, also when AccessLog is false; 0 turns it off. |
| `retry.methods` | `[]string` |  | Methods are the methods that are safe to repeat, such as "/shop.Orders/Get", or "/shop.Orders/" for all of a service. There are none by default. |
| `retry.max_attempts` | `int` |  | MaxAttempts counts every try, the first one included: 2 to 5. |
| `retry.initial_interval` | `duration` |  | InitialInterval is the longest wait before the second try. |
| `retry.max_interval` | `duration` |  | MaxInterval caps one wait. |
| `retry.multiplier` | `float64` |  | Multiplier grows the wait after each try. |
| `breaker` | `circuitbreaker.Config` |  | Breaker stops calling a server that keeps failing: Unavailable, DeadlineExceeded, Internal, Unknown or DataLoss. It covers unary calls and is off by default: failure_threshold is 0. |

## `clients.http`

`github.com/bachhieu/go-micro-chassis/client/http.ClientConfig`: ClientConfig is the config of one client.

| Key | Type | Rules | Description |
| --- | --- | --- | --- |
| `base_url` | `string` |  | BaseURL starts the URL of every request, such as http://payment:8080. It is required. |
| `format` | `Format` |  | Format is contract or json. |
| `timeout` | `duration` |  | Timeout bounds one try, until the last byte of the answer. |
| `max_idle_conns_per_host` | `int` |  | MaxIdleConnsPerHost is how many unused connections are kept for the next requests. |
| `max_response_bytes` | `int64` |  | MaxResponseBytes bounds the answer that Get, Post, ... read. |
| `access_log` | `bool` |  | AccessLog logs every request. It is off by default. |
| `slow_threshold` | `duration` |  | SlowThreshold logs a request that took this long or longer at warn level, also when AccessLog is false; 0 turns it off. |
| `retry.max_attempts` | `int` |  | MaxAttempts counts every call, the first one included; 1 disables retries. |
| `retry.initial_interval` | `duration` |  | InitialInterval is the wait before the second attempt. |
| `retry.max_interval` | `duration` |  | MaxInterval caps one wait. |
| `retry.multiplier` | `float64` |  | Multiplier grows the wait after each attempt (>= 1). |
| `retry.jitter` | `float64` |  | Jitter randomizes each wait by +/- this fraction (0 to 1), so that clients failing together do not retry together. |
| `retry.max_elapsed` | `duration` |  | MaxElapsed bounds the total time spent, waits included; 0 leaves only the deadline of the context. |
| `breaker` | `circuitbreaker.Config` |  | Breaker stops calling a service that keeps failing: no answer, or a 5xx. It is off by default: failure_threshold is 0. |

## `consumers.<name>`

`github.com/bachhieu/go-micro-chassis/brokers/redisstream.Config`: Config is the section of a consumer.

| Key | Type | Rules | Description |
| --- | --- | --- | --- |
| `client` | `string` |  | Client is the name of the redb client to read the stream with. |
| `stream` | `string` |  | Stream is the stream to consume. |
| `group` | `string` |  | Group is the consumer group; the replicas of a service share one, so that each entry goes to one of them. |
| `consumer` | `string` |  | Consumer is this replica's name in the group; it defaults to the host name, which is unique per pod. |
| `start_id` | `string` |  | StartID is where a new group starts reading: "$" for the entries added after it is created, "0" for the whole stream. |
| `batch` | `int64` |  | Batch is the number of entries read, and claimed, at once. |
| `block` | `duration` |  | Block is how long one read waits for new entries. Stop waits for the read in progress, so it is also the longest a stop waits for it. |
| `claim_idle` | `duration` |  | ClaimIdle is how long an entry stays pending, delivered but not acknowledged, before this consumer claims it from a replica that crashed or stopped. It must be longer than a handler can take with its retries. 0 disables claiming. |
| `max_deliveries` | `int64` |  | MaxDeliveries dead-letters a claimed entry, without running the handler, once it was delivered this many times: a message that keeps crashing its consumer must not crash them all. |
| `concurrency` | `int` |  | Concurrency is the number of messages handled at once. Above 1, messages are not handled in order. |
| `handler_timeout` | `duration` |  | HandlerTimeout bounds one call of the handler; 0 means no timeout. |
| `retry.max_attempts` | `int` |  | MaxAttempts counts every call, the first one included; 1 disables retries. |
| `retry.initial_interval` | `duration` |  | InitialInterval is the wait before the second attempt. |
| `retry.max_interval` | `duration` |  | MaxInterval caps one wait. |
| `retry.multiplier` | `float64` |  | Multiplier grows the wait after each attempt (>= 1). |
| `retry.jitter` | `float64` |  | Jitter randomizes each wait by +/- this fraction (0 to 1), so that clients failing together do not retry together. |
| `retry.max_elapsed` | `duration` |  | MaxElapsed bounds the total time spent, waits included; 0 leaves only the deadline of the context. |
| `dead_letter` | `string` |  | DeadLetter is the stream or topic that gets the messages the handler gave up on. Empty drops them, with an error log: set it in production. |

## `crypto`

`github.com/bachhieu/go-micro-chassis/crypto.Config`: Config is the config section crypto. There is no default key: a service that has none does not start.

| Key | Type | Rules | Description |
| --- | --- | --- | --- |
| `active_key` | `string` |  | ActiveKey is the name of the key that encrypts. Required. |
| `keys` | `map[string]config.Secret` |  | Keys are the keys by name, each 32 random bytes in base64, as "openssl rand -base64 32" prints them. A key that no longer encrypts stays here as long as something encrypted with it is left. |

## `idempotency`

`github.com/bachhieu/go-micro-chassis/idempotency.Config`: Config is the config section idempotency. Durations are strings such as "24h" in the file.

| Key | Type | Rules | Description |
| --- | --- | --- | --- |
| `enabled` | `bool` |  | Enabled puts the check into the HTTP and Fiber servers. It is off by default. |
| `redis_client` | `string` |  | RedisClient is the name of the redb client that keeps the keys. Empty keeps them in the memory of the process: only for a service with one replica, and a restart loses them. |
| `memory_max_bytes` | `int` |  | MemoryMaxBytes bounds the keys and responses kept in memory. Past it, new keys are refused as when Redis is down. |
| `caller_headers` | `[]string` |  | CallerHeaders are the request headers that tell who calls. A retry must send the same ones, so that nobody gets the response of another caller: the stored response is sent before the service authenticates the request. |
| `routes.required` | `[]string` |  | Required routes refuse a request without a key (400), and every request while the store fails (503). |
| `routes.optional` | `[]string` |  | Optional routes run the handler without the check when the request has no key, or while the store fails, which is logged. |
| `ttl` | `duration` |  | TTL is how long a response is kept, so how late a client may retry, for the routes that do not set their own. |
| `lock_ttl` | `duration` |  | LockTTL is how long a key stays taken when the process dies while the handler runs. It must be longer than the slowest handler: past it, a retry runs the handler a second time. |
| `key_prefix` | `string` |  | KeyPrefix starts every key in the store. Services that share a store need different ones. |

## `kafka.<name>`

`github.com/bachhieu/go-micro-chassis/brokers/kafka.Config`: Config is the section of a client.

| Key | Type | Rules | Description |
| --- | --- | --- | --- |
| `brokers` | `[]string` |  | Brokers are the host:port addresses to find the cluster with. |
| `tls` | `bool` |  | TLS connects with TLS and verifies the certificates of the brokers. |
| `sasl` | `string` |  | SASL is the authentication mechanism: plain, scram-sha-256 or scram-sha-512. Empty means no authentication. |
| `username` | `string` |  | Username and Password are the SASL credentials; give the password as a reference such as ${env:KAFKA_PASSWORD}. |
| `password` | `secret` |  |  |
| `connect_timeout` | `duration` |  | ConnectTimeout bounds the first connection and the check of the topics, in Init. |
| `publish_timeout` | `duration` |  | PublishTimeout bounds one Publish, whatever its context allows. |
| `group` | `string` |  | Group is the consumer group; the replicas of a service share one, so that each message goes to one of them. Required with a subscription. |
| `start` | `string` |  | Start is where a group without committed offsets starts reading: earliest for the whole topic, latest for the messages added after it joined. |
| `declare` | `bool` |  | Declare creates the topics of the subscriptions and the dead letter topic when they are missing. Without it, a missing topic fails Init. |
| `partitions` | `int32` |  | Partitions and Replicas are those of the topics Declare creates; -1 means the default of the cluster. |
| `replicas` | `int16` |  |  |
| `concurrency` | `int` |  | Concurrency is the number of messages handled at once. Above 1, messages are not handled in order. |
| `handler_timeout` | `duration` |  | HandlerTimeout bounds one call of the handler; 0 means no timeout. |
| `retry.max_attempts` | `int` |  | MaxAttempts counts every call, the first one included; 1 disables retries. |
| `retry.initial_interval` | `duration` |  | InitialInterval is the wait before the second attempt. |
| `retry.max_interval` | `duration` |  | MaxInterval caps one wait. |
| `retry.multiplier` | `float64` |  | Multiplier grows the wait after each attempt (>= 1). |
| `retry.jitter` | `float64` |  | Jitter randomizes each wait by +/- this fraction (0 to 1), so that clients failing together do not retry together. |
| `retry.max_elapsed` | `duration` |  | MaxElapsed bounds the total time spent, waits included; 0 leaves only the deadline of the context. |
| `dead_letter` | `string` |  | DeadLetter is the stream or topic that gets the messages the handler gave up on. Empty drops them, with an error log: set it in production. |

## `log`

`github.com/bachhieu/go-micro-chassis/logger.Config`: Config is the logger's config section (by convention "log").

| Key | Type | Rules | Description |
| --- | --- | --- | --- |
| `level` | `string` | `oneof=debug info warn error` | Level is the minimum level: debug, info, warn or error. |
| `format` | `string` | `oneof=json text console` | Format is json (production), text, or console (local development: short time, colored level when stdout is a terminal). |
| `add_source` | `bool` |  | AddSource adds the source file and line to every record. |
| `redact_keys` | `[]string` |  | RedactKeys adds keys to the built-in sensitive key list. A key is redacted when its name contains any listed word, case-insensitively. |
| `file.enabled` | `bool` |  |  |
| `file.path` | `string` |  |  |
| `file.level` | `string` | `oneof=debug info warn error` | Level is the minimum level written to the file, independent of the stdout level: debug, info, warn or error. |
| `file.format` | `string` | `oneof=json text` | Format is json or text, independent of the stdout format. |
| `file.max_size_mb` | `int` | `gte=1` |  |
| `file.max_backups` | `int` | `gte=0` |  |
| `file.max_age_days` | `int` | `gte=0` |  |
| `file.compress` | `bool` |  |  |
| `sampling.messages` | `[]string` |  | Messages are the record messages to sample, e.g. "http request". |
| `sampling.every` | `int` | `gte=0` | Every keeps one record in Every; 0 or 1 keeps all. |
| `context.enable` | `bool` |  | Enable shows all of them. |
| `context.extend` | `[]string` |  | Extend lists those shown when Enable is false, such as [request_id, trace_id]. |
| `sinks` | `map[string]any` |  | Sinks holds one section per module that also sends the logs to a log server, such as logger/fluentd. Each reads its own; the logger only accepts the key. It may hold passwords: do not log it. |

## `mqtt.<name>`

`github.com/bachhieu/go-micro-chassis/brokers/mqtt.Config`: Config is the section of a client.

| Key | Type | Rules | Description |
| --- | --- | --- | --- |
| `urls` | `[]string` |  | URLs are the broker addresses, tried in turn: mqtt://host:1883, tls://host:8883, ws://host:8083/mqtt or wss://... |
| `client_id` | `string` |  | ClientID identifies the session on the broker; it must be unique per replica and stable across restarts to resume a session. It defaults to \<host name>-\<client name>. |
| `username` | `string` |  | Username and Password authenticate the client; give the password as a reference such as ${env:MQTT_PASSWORD}. |
| `password` | `secret` |  |  |
| `keep_alive` | `duration` |  | KeepAlive is the ping interval the broker uses to detect a dead client. |
| `connect_timeout` | `duration` |  | ConnectTimeout bounds the first connection, in Init. |
| `session_expiry` | `duration` |  | SessionExpiry keeps the session, its subscriptions and the QoS 1 messages not acknowledged yet, on the broker for this long after a disconnect, so that a restarted replica gets them. 0 ends the session with the connection: unacknowledged messages are then lost, except on a shared subscription, where the broker sends them to another member. |
| `qos` | `byte` |  | QoS is the quality of service of the subscriptions and of Publish: 0 at most once, 1 at least once. |
| `shared_group` | `string` |  | SharedGroup, when set, subscribes as $share/\<group>/\<filter>: the replicas that share it split the messages instead of each getting all of them. |
| `concurrency` | `int` |  | Concurrency is the number of messages handled at once. Above 1, messages are not handled in order. |
| `handler_timeout` | `duration` |  | HandlerTimeout bounds one call of the handler; 0 means no timeout. |
| `retry.max_attempts` | `int` |  | MaxAttempts counts every call, the first one included; 1 disables retries. |
| `retry.initial_interval` | `duration` |  | InitialInterval is the wait before the second attempt. |
| `retry.max_interval` | `duration` |  | MaxInterval caps one wait. |
| `retry.multiplier` | `float64` |  | Multiplier grows the wait after each attempt (>= 1). |
| `retry.jitter` | `float64` |  | Jitter randomizes each wait by +/- this fraction (0 to 1), so that clients failing together do not retry together. |
| `retry.max_elapsed` | `duration` |  | MaxElapsed bounds the total time spent, waits included; 0 leaves only the deadline of the context. |
| `dead_letter` | `string` |  | DeadLetter is the stream or topic that gets the messages the handler gave up on. Empty drops them, with an error log: set it in production. |

## `nats.<name>`

`github.com/bachhieu/go-micro-chassis/brokers/nats.Config`: Config is the section of a client.

| Key | Type | Rules | Description |
| --- | --- | --- | --- |
| `urls` | `[]string` |  | URLs are the server addresses, tried in turn: nats://host:4222, tls://host:4222, ws://host or wss://host. |
| `username` | `string` |  | Username and Password, or Token, authenticate the client; give the secrets as references such as ${env:NATS_PASSWORD}. |
| `password` | `secret` |  |  |
| `token` | `secret` |  |  |
| `credentials_file` | `string` |  | CredentialsFile is the path of a .creds file (JWT and NKey), instead of a username or a token. |
| `connect_timeout` | `duration` |  | ConnectTimeout bounds the first connection, for each URL, and the check of the stream, in Init. |
| `publish_timeout` | `duration` |  | PublishTimeout bounds one Publish, whatever its context allows. |
| `jetstream` | `bool` |  | JetStream stores the messages and delivers them at least once. false uses core NATS: faster, but a message without a listener, or whose handler did not finish, is lost. |
| `group` | `string` |  | Group names the service: its replicas split the messages. Required with a JetStream subscription, where it starts the name of the durable consumers; on core NATS it is the queue group, and without it every replica gets every message. |
| `stream` | `string` |  | Stream holds the messages of the subscriptions; JetStream only, as are the settings below. Required with a subscription. |
| `declare` | `bool` |  | Declare creates the stream, for the subjects of the subscriptions and the dead letter subject, when it is missing. Without it, a missing stream fails Init. A stream that exists is never changed. |
| `start` | `string` |  | Start is where a new durable consumer starts reading: earliest for the whole stream, latest for the messages added after it is created. |
| `ack_wait` | `duration` |  | AckWait is how long the server waits for a message before it delivers it again, when its replica crashed. A running handler extends it. |
| `max_deliveries` | `int` |  | MaxDeliveries dead-letters a message, without running the handler, once it was delivered this many times: a message that keeps crashing its consumer must not crash them all. |
| `concurrency` | `int` |  | Concurrency is the number of messages handled at once. Above 1, messages are not handled in order. |
| `handler_timeout` | `duration` |  | HandlerTimeout bounds one call of the handler; 0 means no timeout. |
| `retry.max_attempts` | `int` |  | MaxAttempts counts every call, the first one included; 1 disables retries. |
| `retry.initial_interval` | `duration` |  | InitialInterval is the wait before the second attempt. |
| `retry.max_interval` | `duration` |  | MaxInterval caps one wait. |
| `retry.multiplier` | `float64` |  | Multiplier grows the wait after each attempt (>= 1). |
| `retry.jitter` | `float64` |  | Jitter randomizes each wait by +/- this fraction (0 to 1), so that clients failing together do not retry together. |
| `retry.max_elapsed` | `duration` |  | MaxElapsed bounds the total time spent, waits included; 0 leaves only the deadline of the context. |
| `dead_letter` | `string` |  | DeadLetter is the stream or topic that gets the messages the handler gave up on. Empty drops them, with an error log: set it in production. |

## `observability`

`github.com/bachhieu/go-micro-chassis/observability.Config`: Config is the section observability.

| Key | Type | Rules | Description |
| --- | --- | --- | --- |
| `tracing.enabled` | `bool` |  | Enabled exports spans over OTLP. When false, no span is recorded, but the incoming trace context is still read and passed on, so the logs keep the caller's trace ID. |
| `tracing.protocol` | `string` | `oneof=grpc http` | Protocol is grpc (port 4317) or http (port 4318). |
| `tracing.endpoint` | `string` |  | Endpoint is the collector URL; http:// means no TLS. Empty means the OTEL_EXPORTER_OTLP_ENDPOINT environment variable, then the exporter's localhost default. |
| `tracing.sampling_ratio` | `float64` | `gte=0,lte=1` | SamplingRatio is the share of new traces recorded, 0 to 1. A request that comes with a trace keeps the caller's decision. |
| `metrics.enabled` | `bool` |  | Enabled pushes the metrics over OTLP every Interval. |
| `metrics.protocol` | `string` | `oneof=grpc http` | Protocol is grpc (port 4317) or http (port 4318). |
| `metrics.endpoint` | `string` |  | Endpoint is the collector URL; http:// means no TLS. Empty means the OTEL_EXPORTER_OTLP_ENDPOINT environment variable, then the exporter's localhost default. |
| `metrics.interval` | `duration` | `gt=0` | Interval is the time between two pushes. |
| `metrics.cardinality_limit` | `int` | `gte=0` | CardinalityLimit caps the attribute sets (series) of each metric, on /metrics and in the push alike. Past it, new attribute sets are added to one series with otel_metric_overflow="true", so totals stay right but the detail is lost: that series means a label has unbounded values. 0 means no limit. |
| `logs.enabled` | `bool` |  | Enabled exports the log records over OTLP, after the redaction of the logger. |
| `logs.protocol` | `string` | `oneof=grpc http` | Protocol is grpc (port 4317) or http (port 4318). |
| `logs.endpoint` | `string` |  | Endpoint is the collector URL; http:// means no TLS. Empty means the OTEL_EXPORTER_OTLP_ENDPOINT environment variable, then the exporter's localhost default. |

## `rabbitmq.<name>`

`github.com/bachhieu/go-micro-chassis/brokers/rabbitmq.Config`: Config is the section of a client.

| Key | Type | Rules | Description |
| --- | --- | --- | --- |
| `urls` | `[]string` |  | URLs are the addresses of the nodes, tried in turn: amqp://host:5672 or amqps://host:5671. |
| `username` | `string` |  | Username and Password authenticate the client; give the password as a reference such as ${env:RABBITMQ_PASSWORD}. |
| `password` | `secret` |  |  |
| `vhost` | `string` |  | VHost is the virtual host. |
| `connect_timeout` | `duration` |  | ConnectTimeout bounds one connection attempt, and the check of the queues in Init. |
| `publish_timeout` | `duration` |  | PublishTimeout bounds one Publish, whatever its context allows. |
| `heartbeat` | `duration` |  | Heartbeat is how often the two sides show that they are alive; a dead connection is noticed after about two of them. |
| `exchange` | `string` |  | Exchange is where Publish sends messages, with the topic as routing key. Empty means the default exchange: the topic is a queue name. |
| `mandatory` | `bool` |  | Mandatory makes Publish fail when no queue gets the message. Set it to false for events that may have no listener. |
| `declare` | `bool` |  | Declare creates the exchange, the queues of the subscriptions with their bindings, and the dead letter queue, when they are missing. Without it, a missing one fails Init. An exchange or a queue that exists is never changed, but its missing bindings are added. |
| `exchange_type` | `string` |  | ExchangeType is the type of the exchange Declare creates: topic, direct, fanout or headers. |
| `queue_type` | `string` |  | QueueType is the type of the queues Declare creates: quorum (replicated) or classic. |
| `max_deliveries` | `int` |  | MaxDeliveries dead-letters a message, without running the handler, once it was delivered this many times: a message that keeps crashing its consumer must not crash them all. Only quorum queues count the deliveries. Keep it below the delivery-limit of the queue (20 by default), past which the broker drops the message. |
| `concurrency` | `int` |  | Concurrency is the number of messages handled at once. Above 1, messages are not handled in order. |
| `handler_timeout` | `duration` |  | HandlerTimeout bounds one call of the handler; 0 means no timeout. |
| `retry.max_attempts` | `int` |  | MaxAttempts counts every call, the first one included; 1 disables retries. |
| `retry.initial_interval` | `duration` |  | InitialInterval is the wait before the second attempt. |
| `retry.max_interval` | `duration` |  | MaxInterval caps one wait. |
| `retry.multiplier` | `float64` |  | Multiplier grows the wait after each attempt (>= 1). |
| `retry.jitter` | `float64` |  | Jitter randomizes each wait by +/- this fraction (0 to 1), so that clients failing together do not retry together. |
| `retry.max_elapsed` | `duration` |  | MaxElapsed bounds the total time spent, waits included; 0 leaves only the deadline of the context. |
| `dead_letter` | `string` |  | DeadLetter is the stream or topic that gets the messages the handler gave up on. Empty drops them, with an error log: set it in production. |

## `redis`

`github.com/bachhieu/go-micro-chassis/database/redb.Config`: Config is the config section of a manager.

| Key | Type | Rules | Description |
| --- | --- | --- | --- |
| `<name>.addrs` | `[]string` |  | Addrs are host:port addresses of the node, the cluster nodes or the sentinels. |
| `<name>.cluster` | `bool` |  | Cluster uses a cluster client even with a single address. |
| `<name>.master_name` | `string` |  | MasterName is the Sentinel master name; set it to use Sentinel. |
| `<name>.username` | `string` |  | Username is the ACL user; empty means "default". |
| `<name>.password` | `secret` |  | Password is the ACL or requirepass password; give it as a reference such as ${env:REDIS_PASSWORD}. |
| `<name>.db` | `int` |  | DB is the database number of a single node or Sentinel client. |
| `<name>.pool_size` | `int` |  | PoolSize is the maximum number of connections per node; 0 means go-redis' default, 10 per GOMAXPROCS. |
| `<name>.min_idle_conns` | `int` |  | MinIdleConns keeps this many idle connections open per node. |
| `<name>.dial_timeout` | `duration` |  | DialTimeout bounds opening a connection. |
| `<name>.read_timeout` | `duration` |  | ReadTimeout and WriteTimeout bound one socket read or write. |
| `<name>.write_timeout` | `duration` |  |  |
| `<name>.connect_timeout` | `duration` |  | ConnectTimeout bounds the first ping in Init. |

## `schedulers.<name>`

`github.com/bachhieu/go-micro-chassis/scheduler.Config`: Config is the section of a scheduler. Each entry of Jobs overrides the job added in code under the same name; naming a job that was not added is an error.

| Key | Type | Rules | Description |
| --- | --- | --- | --- |
| `location` | `string` |  | Location is the time zone of the schedules, e.g. "Asia/Ho_Chi_Minh". Empty means UTC. |
| `single_replica` | `bool` |  | SingleReplica makes one replica at a time run the jobs, the one that holds LockKey in Redis. By default every replica runs them. |
| `redis_client` | `string` |  | RedisClient is the redb client that holds the lock, such as "cache". |
| `lock_key` | `string` |  | LockKey is the key of the lock, such as "orders:scheduler:reports". Services that share a Redis need different ones. |
| `jobs.<name>.schedule` | `string` |  | Schedule is a cron expression with five fields (minute hour day-of-month month day-of-week) or a descriptor: @hourly, @daily, @every 30s, ... |
| `jobs.<name>.timeout` | `duration` | `gte=0` | Timeout bounds each run; 0 keeps the code value. |
| `jobs.<name>.overlap` | `Overlap` | `omitempty,oneof=allow skip replace` | Overlap is what happens when a run is due while the previous one still runs: allow, skip or replace. |
| `jobs.<name>.enabled` | `bool` |  | Enabled turns the job off when false. |

## `servers.<name>`

`github.com/bachhieu/go-micro-chassis/admin.Config`: Config is the section servers.\<name>.

| Key | Type | Rules | Description |
| --- | --- | --- | --- |
| `addr` | `string` |  | Addr is the listen address. Empty means DefaultAddr; it never falls back to app.addr. |
| `pprof` | `bool` |  | Pprof serves /debug/pprof/. It exposes memory and goroutine dumps, which may hold secrets: turn it on only to debug, never on a public address. |

## `servers.<name>`

`github.com/bachhieu/go-micro-chassis/transport/grpc.Config`: Config is the config section of a server.

| Key | Type | Rules | Description |
| --- | --- | --- | --- |
| `addr` | `string` |  | Addr is the listen address, such as ":50051". |
| `reflection` | `bool` |  | Reflection registers the reflection service (grpcurl, ...). Enable it only where clients may list the API, such as dev. |
| `access_log` | `bool` |  | AccessLog logs one line per call. It is on by default. |
| `slow_threshold` | `duration` |  | SlowThreshold logs a unary call that took this long or longer at warn level, also when AccessLog is false. The default is 1s; 0 turns it off. A stream is never slow: it lives as long as its client wants. |

## `servers.<name>`

`github.com/bachhieu/go-micro-chassis/transport/http.Config`: Config is the config section of a server. Durations are strings such as "5s" in the file.

| Key | Type | Rules | Description |
| --- | --- | --- | --- |
| `addr` | `string` |  | Addr is the listen address, such as ":3000". Empty means app.addr, then DefaultAddr. |
| `read_header_timeout` | `duration` |  | ReadHeaderTimeout bounds reading the request headers. |
| `read_timeout` | `duration` |  | ReadTimeout bounds reading the whole request, body included. |
| `write_timeout` | `duration` |  | WriteTimeout bounds writing the response. |
| `idle_timeout` | `duration` |  | IdleTimeout bounds how long a keep-alive connection waits for the next request. |
| `access_log` | `bool` |  | AccessLog logs one line per request. It is on by default. |
| `slow_threshold` | `duration` |  | SlowThreshold logs a request that took this long or longer at warn level, also when AccessLog is false. The default is 1s; 0 turns it off. |
| `cors.allow_origins` | `[]string` |  | AllowOrigins are the origins that may call the server, such as "https://admin.example.com", or "*" for all of them. |
| `cors.allow_methods` | `[]string` |  | AllowMethods are the methods they may use. |
| `cors.allow_headers` | `[]string` |  | AllowHeaders are the request headers they may send. |
| `cors.expose_headers` | `[]string` |  | ExposeHeaders are the response headers they may read. |
| `cors.allow_credentials` | `bool` |  | AllowCredentials lets them send cookies. It cannot go with "*". |
| `cors.max_age` | `duration` |  | MaxAge is how long a browser may remember the answer to a preflight. |

## `sql`

`github.com/bachhieu/go-micro-chassis/database/sqldb.Config`: Config is the config section of a manager.

| Key | Type | Rules | Description |
| --- | --- | --- | --- |
| `<name>.driver` | `string` |  | Driver is the database: DriverPostgres or DriverMySQL. |
| `<name>.dsn` | `secret` |  | DSN is the connection string in the driver's format: postgres://user:pass@host:5432/db (or key=value) for postgres, user:pass@tcp(host:3306)/db?parseTime=true for mysql. It holds the password, so it is a config.Secret; give it as a reference such as ${env:ORDERS_DB_DSN}. |
| `<name>.max_open_conns` | `int` |  | MaxOpenConns limits open connections; 0 means no limit. |
| `<name>.max_idle_conns` | `int` |  | MaxIdleConns limits idle connections kept in the pool; 0 keeps none. |
| `<name>.conn_max_lifetime` | `duration` |  | ConnMaxLifetime closes connections older than this; 0 means no limit. |
| `<name>.conn_max_idle_time` | `duration` |  | ConnMaxIdleTime closes connections idle longer than this; 0 means no limit. |
| `<name>.connect_timeout` | `duration` |  | ConnectTimeout bounds the first ping in Init. |
| `<name>.slow_threshold` | `duration` |  | SlowThreshold logs a statement that took this long or longer at warn level, with its text but not its arguments; 0 turns it off. |

## `storage.s3`

`github.com/bachhieu/go-micro-chassis/storage/s3.ClientConfig`: ClientConfig is the config of one client, storage.s3.\<name>. A client uses one bucket.

| Key | Type | Rules | Description |
| --- | --- | --- | --- |
| `bucket` | `string` |  | Bucket is the bucket of the client. It must exist. Required. |
| `region` | `string` |  | Region is the region of the bucket. |
| `endpoint` | `string` |  | Endpoint is the URL of a server other than AWS, such as http://minio:9000. A presigned URL starts with it, so whoever opens the URL must be able to reach it. |
| `path_style` | `bool` |  | PathStyle puts the bucket into the path, https://host/bucket/key, and not into the host name. MinIO needs it. |
| `access_key_id` | `string` |  | AccessKeyID and SecretAccessKey are the login. Without both, the SDK looks for one itself, such as the IAM role of the pod; not with an endpoint. |
| `secret_access_key` | `secret` |  |  |
| `response_timeout` | `duration` |  | ResponseTimeout is how long the server may take to answer once it has the request. The time to send or to read a body is only bounded by the context. |
| `presign_expiry` | `duration` |  | PresignExpiry is how long a presigned URL works, at most 7 days. |

## `workers.<name>`

`github.com/bachhieu/go-micro-chassis/worker.Config`: Config is the section of a pool.

| Key | Type | Rules | Description |
| --- | --- | --- | --- |
| `size` | `int` | `gte=1` | Size is the number of workers. |
| `queue_size` | `int` | `gte=0` | QueueSize is how many tasks wait for a free worker; Submit blocks when the queue is full. |
| `task_timeout` | `duration` | `gte=0` | TaskTimeout bounds each task; 0 means no timeout. |
| `drain` | `bool` |  | Drain runs the queued tasks on Stop, within the shutdown deadline. When false, Stop drops them and waits only for the running ones. |
