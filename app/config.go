package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"

	"github.com/bachhieu/go-micro-chassis/app/buildinfo"
	"github.com/bachhieu/go-micro-chassis/app/internal/lifecycle"
)

// ConfigSection is the config section the app reads Config from.
const ConfigSection = "app"

// ServersSection is the config section that holds one section per server
// (transport), keyed by the server name: servers.http, servers.grpc,
// servers.http-admin, ...
const ServersSection = "servers"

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
	// It is not part of the identity: Merge, Attrs and LogValue leave it out.
	Lifecycle lifecycle.Config `koanf:"lifecycle"`
}

// Merge returns c with every empty field filled from other. Fields set in c
// win.
func (c Config) Merge(other Config) Config {
	fill := func(dst *string, src string) {
		if *dst == "" {
			*dst = src
		}
	}
	fill(&c.Name, other.Name)
	fill(&c.Version, other.Version)
	fill(&c.Environment, other.Environment)
	fill(&c.Datacenter, other.Datacenter)
	fill(&c.Node, other.Node)
	fill(&c.Hostname, other.Hostname)
	fill(&c.PodName, other.PodName)
	fill(&c.PodIP, other.PodIP)
	fill(&c.Addr, other.Addr)
	fill(&c.InstanceID, other.InstanceID)
	return c
}

// Env variables read by configFromEnv, in order of preference. The POD_* and
// NODE_NAME names are the usual Kubernetes Downward API names; the K8S_*
// names are kept for existing deployments.
var (
	envPodName = []string{"POD_NAME", "K8S_POD_NAME"}
	envPodIP   = []string{"POD_IP", "K8S_POD_IP"}
	envNode    = []string{"NODE_NAME", "K8S_NODE_NAME", "K8S_NODE_IP"}
)

// configFromEnv reads the pod and node fields set by the Kubernetes Downward API:
// PodName from POD_NAME (or K8S_POD_NAME), PodIP from POD_IP (or
// K8S_POD_IP) and Node from NODE_NAME (or K8S_NODE_NAME, K8S_NODE_IP).
// getenv is usually os.Getenv.
func configFromEnv(getenv func(string) string) Config {
	first := func(keys []string) string {
		for _, k := range keys {
			if v := getenv(k); v != "" {
				return v
			}
		}
		return ""
	}
	return Config{
		PodName: first(envPodName),
		PodIP:   first(envPodIP),
		Node:    first(envNode),
	}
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
	add("environment", c.Environment)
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

// resolve fills what is still empty from the Kubernetes Downward API
// variables (configFromEnv), the build info and the OS host name. InstanceID
// is the pod name, or else a random ID.
func (c Config) resolve(getenv func(string) string, hostname func() (string, error)) Config {
	c = c.Merge(configFromEnv(getenv))
	if c.Version == "" {
		c.Version = buildinfo.Read().ModuleVersion() // go install module@v1.2.3
	}
	if c.Hostname == "" {
		c.Hostname, _ = hostname() // best effort: empty if unknown
	}
	if c.InstanceID == "" {
		c.InstanceID = c.PodName
	}
	if c.InstanceID == "" {
		c.InstanceID = randomID()
	}
	return c
}

func randomID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b) // never fails since Go 1.24
	return hex.EncodeToString(b)
}
