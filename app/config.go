package app

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"os"

	"github.com/bachhieu/go-micro-chassis/app/buildinfo"
	"github.com/bachhieu/go-micro-chassis/app/internal/lifecycle"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// ConfigSection is the config section the app reads Config from.
const ConfigSection = "app"

// ServersSection is the config section that holds one section per server
// (transport), keyed by the server name: servers.http, servers.grpc,
// servers.http-admin, ...
// const ServersSection = "servers"

// Config is the "app" config section: who this service instance is, where it
// runs and, in Lifecycle, how it runs its modules.
type Config struct {
	// Name is the service name, e.g. "notification-service".
	Name string `koanf:"name"`
	// Version is the service version, e.g. "1.4.2" or a commit hash.
	Version string `koanf:"version"`
	// Environment is the deployment environment, e.g. "dev", "staging",
	// "production".
	Environment string `koanf:"environment"`
	// Datacenter is the datacenter, region or zone the instance runs in.
	Datacenter string `koanf:"datacenter"`
	// Node is the machine or Kubernetes node the instance runs on.
	Node string `koanf:"node"`
	// Hostname is the host name of the process (the pod name in Kubernetes).
	Hostname string `koanf:"hostname"`
	// PodName is the Kubernetes pod name.
	PodName string `koanf:"pod_name"`
	// PodIP is the Kubernetes pod IP.
	PodIP string `koanf:"pod_ip"`
	// Addr is the main address the service listens on, e.g. ":8080".
	Addr string `koanf:"addr"`
	// InstanceID identifies this process among the instances of the
	// service. It is never empty once resolved by the app.
	InstanceID string `koanf:"instance_id"`

	// Lifecycle holds the timeouts, health checks and retries of the modules.
	// It is not part of the identity: Attrs and LogValue leave it out.
	Lifecycle lifecycle.Config `koanf:"lifecycle"`
}

// DefaultConfig returns the config of an app that sets nothing.
func DefaultConfig() Config {
	return Config{Lifecycle: lifecycle.DefaultConfig()}
}

// load sets c to the defaults, then to what the config section says, then
// applies opts, which win over the file. What is still empty comes from the
// Kubernetes Downward API variables (the K8S_* names are for existing
// deployments), the build info and the OS. InstanceID is the pod name, or else
// a random ID.
func (c *Config) load(opts ...Option) error {
	*c = DefaultConfig()
	if err := config.UnmarshalKey(ConfigSection, c); err != nil {
		return fmt.Errorf("app: %w", err)
	}
	for _, opt := range opts {
		opt(c)
	}
	if l := c.Lifecycle; l.DrainDelay >= l.ShutdownTimeout {
		return fmt.Errorf("app: app.lifecycle.drain_delay (%s) must be shorter than shutdown_timeout (%s)", l.DrainDelay, l.ShutdownTimeout)
	}

	c.PodName = cmp.Or(c.PodName, os.Getenv("POD_NAME"), os.Getenv("K8S_POD_NAME"))
	c.PodIP = cmp.Or(c.PodIP, os.Getenv("POD_IP"), os.Getenv("K8S_POD_IP"))
	c.Node = cmp.Or(c.Node, os.Getenv("NODE_NAME"), os.Getenv("K8S_NODE_NAME"), os.Getenv("K8S_NODE_IP"))
	c.Version = cmp.Or(c.Version, buildinfo.Read().ModuleVersion()) // go install module@v1.2.3
	if c.Hostname == "" {
		c.Hostname, _ = os.Hostname() // best effort: empty if unknown
	}
	c.InstanceID = cmp.Or(c.InstanceID, c.PodName, randomID())

	logger.SetAttrs(c.Attrs()...)
	return nil
}

// Attrs returns the fields that identify the instance in every log record:
// service, version, env and instance. Empty fields are left out.
func (c Config) Attrs() []any {
	var attrs []any
	add := func(key, value string) {
		if value != "" {
			attrs = append(attrs, slog.String(key, value))
		}
	}
	add("service", c.Name)
	add("version", c.Version)
	add("env", c.Environment)
	add("instance", c.InstanceID)
	return attrs
}

// LogValue logs every non-empty field as a group.
func (c Config) LogValue() slog.Value {
	var attrs []slog.Attr
	add := func(key, value string) {
		if value != "" {
			attrs = append(attrs, slog.String(key, value))
		}
	}
	add("name", c.Name)
	add("version", c.Version)
	add("env", c.Environment)
	add("datacenter", c.Datacenter)
	add("node", c.Node)
	add("hostname", c.Hostname)
	add("pod_name", c.PodName)
	add("pod_ip", c.PodIP)
	add("addr", c.Addr)
	add("instance_id", c.InstanceID)
	return slog.GroupValue(attrs...)
}

type configKey struct{}

// ContextWithConfig returns a copy of ctx that carries c.
func ContextWithConfig(ctx context.Context, c Config) context.Context {
	return context.WithValue(ctx, configKey{}, c)
}

// ConfigFromContext returns the Config carried by ctx, if any.
func ConfigFromContext(ctx context.Context) (Config, bool) {
	c, ok := ctx.Value(configKey{}).(Config)
	return c, ok
}

func randomID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b) // never fails since Go 1.24
	return hex.EncodeToString(b)
}
