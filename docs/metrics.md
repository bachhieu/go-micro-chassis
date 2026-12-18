# Metrics and label cardinality

Every distinct set of label values is a separate time series. Each one
costs memory in the process (the OTel SDK keeps every attribute set it has
seen), in Prometheus and in the backend. A label that takes unbounded
values, such as a user ID, turns one metric into millions of series. It
slows the service, the queries and the alerts, and it costs money. This
page is the policy for every metric of the chassis and of the services
built on it.

## Rules

1. **A label has a small set of values that is known in advance.** Each
   value comes from the code or the config, not from a request or a
   message. Allowed: module, pool, consumer, scheduler and job names from
   the config, `criticality`, `state`, `result`/`outcome`, the HTTP method,
   the status code, the route *template* (`/orders/{id}`), the gRPC method,
   and the database system and pool name.
2. **Never a label:** user, tenant, account, order or session IDs; emails;
   request, trace, span or message IDs; the raw URL path or query string;
   SQL or Redis commands with values; error messages; IP addresses;
   timestamps; free text.
   - A tenant is only allowed as a label when the set of tenants is small
     and fixed (tens, not thousands). Otherwise use traces and logs.
   - An error becomes a small set of kinds (`timeout`, `unavailable`, an
     `apperr.Code`), never `err.Error()`.
3. **Identify the instance in the resource, not in labels.**
   `service.name`, `service.version` and the instance ID are set once on
   the OTel resource (`target_info`), and Prometheus adds `job` and
   `instance` to every series. Do not repeat them as labels on each metric.
4. **Estimate the budget before adding a label.** The series count of a
   metric is the product of the value counts of its labels. A histogram
   multiplies that by its buckets (+2). Keep a metric under about 100 series
   per instance. A higher count needs a reason in the PR.
5. **Detail goes to traces and logs.** Put "which request, which user,
   which order" on span attributes and log fields: they are sampled and
   kept per event, not per series.
6. **Use a histogram for latency, never a gauge per request**, with the
   units in the OTel name (`metric.WithUnit("s")`). The Prometheus exporter
   adds the suffix. Ask for percentiles in the query (`histogram_quantile`).
7. **Follow the OTel semantic conventions** for what they cover (HTTP,
   gRPC, database, messaging). Chassis-specific metrics are named
   `chassis.<area>.<name>`.

## Enforcement

- **Hard cap.** `observability.metrics.cardinality_limit` (default 2000)
  limits the attribute sets of each metric in the process. Past it, new
  sets are added to one series labeled `otel_metric_overflow="true"`, so
  totals stay right but the detail is lost. The `MetricCardinalityOverflow`
  alert in [`observability/monitoring/alerts.yaml`](../observability/monitoring/alerts.yaml)
  fires on that series: it means a label breaks rule 1, so fix the label
  rather than raising the limit.
- **Review.** A PR that adds or changes a metric lists its labels and their
  possible values, and documents the metric in the doc comment of its
  `WithMeterProvider` (as `worker`, `scheduler` and `brokers` do).

## Chassis metrics

Upper bounds per instance: M modules, P worker pools, J scheduled jobs,
C consumers, D database pools, K health checks.

| Metric (Prometheus name) | Labels | Series |
|---|---|---|
| `chassis_module_up` | module, criticality | M |
| `chassis_module_state` | module, criticality, state (6) | 6·M |
| `chassis_lifecycle_transitions_total` | module, from, to | ≤ 10·M |
| `chassis_startup_duration_seconds` | module | M · 14 buckets |
| `chassis_shutdown_duration_seconds` | module | M · 14 buckets |
| `chassis_degraded_modules` | none | 1 |
| `chassis_registration_errors_total` | reason (3) | 3 |
| `chassis_health_check_status` | check, optional | K |
| `chassis_version` | version | 1 |
| `chassis_log_dropped_total` | module (fluentd, loki, …) | log sinks |
| `chassis_worker_tasks_total` | pool, result (4) | 4·P |
| `chassis_worker_task_duration_seconds` | pool | P · buckets |
| `chassis_worker_queue_length` | pool | P |
| `chassis_scheduler_runs_total` | scheduler, job, result (4) | 4·J |
| `chassis_scheduler_run_duration_seconds` | scheduler, job | J · buckets |
| `chassis_scheduler_last_success_seconds` | scheduler, job | J |
| `chassis_scheduler_leader` (only with `single_replica`) | scheduler | schedulers |
| `chassis_brokers_messages_total` | consumer, messaging_system_name, outcome (4) | 4·C |
| `chassis_brokers_process_duration_seconds` | consumer, messaging_system_name, outcome | 4·C · buckets |
| `chassis_brokers_consumer_lag` | consumer, messaging_system_name, messaging_destination_name | C |
| `chassis_brokers_consumer_pending` (Redis Streams, JetStream) | consumer, messaging_system_name, messaging_destination_name | C |
| `chassis_outbox_messages_total` | outbox, result (3) | 3 · outboxes |
| `chassis_outbox_pending`, `chassis_outbox_failed`, `chassis_outbox_oldest_age_seconds` (every replica: use `max`) | outbox | outboxes |
| `chassis_inbox_messages_total` | inbox, result (new, duplicate) | 2 · inboxes |
| `chassis_inbox_forgotten_total` | inbox | inboxes |
| `db_client_operation_duration_seconds` (sqldb) | db_system_name, db_client_connection_pool_name, db_operation_name (the database/sql method, not the SQL) | D · methods · buckets |
| `db_client_connection_count` (sqldb, redb) | db_system_name, db_client_connection_pool_name, db_client_connection_state (idle, used) | 2·D |
| `db_client_connection_limit`, `db_client_connection_pending_requests` (redb), `db_client_connection_timeouts_total` (redb) | db_system_name, db_client_connection_pool_name | D |
| `chassis_db_connection_waits_total`, `chassis_db_connection_wait_time_seconds_total` | db_system_name, db_client_connection_pool_name | D |
| `chassis_noti_send_duration_seconds` | channel (4), client, outcome (3) | clients · 3 · buckets |
| `http_server_request_duration_seconds` | method, status code, route template, … | methods · codes · routes · buckets |
| `http_client_request_duration_seconds` (client/http, storage/s3, auth/oidc, auth/login) | method, status code, server address, … | methods · codes · servers · buckets |
| `rpc_client_call_duration_seconds` (client/grpc) | rpc_method, rpc_service, rpc_status_code, … | methods · codes · buckets |
| `rpc_server_call_duration_seconds` | rpc_method, rpc_service, rpc_status_code | methods · codes · buckets |

The transports use the OTel instrumentation (otelhttp, otelgrpc, the fiber
contrib), which labels by method, status and route template, never the raw
path. A handler that adds its own attributes with `otelhttp.Labeler`
follows the rules above.

The scheduler's `job` label clashes with the `job` label Prometheus adds,
so Prometheus stores it as `exported_job`.
