# Sample dashboard and alerts

Starting points for monitoring a service built on the chassis, scraped by
Prometheus from the observability module's `/metrics`:

- [`dashboard.json`](dashboard.json): Grafana dashboard. Import it
  (Dashboards → New → Import) and pick the Prometheus data source. The
  `Service` variable lists the scrape jobs that export `chassis_version`.
- [`alerts.yaml`](alerts.yaml): Prometheus alerting rules
  (`rule_files: [alerts.yaml]`, or the `groups` of a `PrometheusRule`).

Both follow the golden signals (traffic, errors, latency, saturation), then
the chassis itself (module states, degraded modules, startup and shutdown
duration, health checks), background work (worker pools, scheduled jobs,
message consumers), dependencies (database and Redis pools) and the Go
runtime.

Metric names are the Prometheus names of the OTel instruments: dots become
underscores, the unit becomes a suffix (`_seconds`) and counters get
`_total`. The HTTP and gRPC metrics follow the OTel semantic conventions
(`http_server_request_duration_seconds`, `rpc_server_call_duration_seconds`).

The scheduler's `job` attribute clashes with the `job` label Prometheus adds
to every scraped series, so Prometheus stores it as `exported_job` (unless
the scrape config sets `honor_labels: true`).

Thresholds are examples. Tune them per service, and add alerts on what the
service itself does (business metrics) next to these.
