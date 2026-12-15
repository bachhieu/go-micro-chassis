// The app section of the config: who the service instance is (name,
// version, environment) and where it runs (datacenter, node, host, pod,
// address). New resolves it once and passes it to every module through the
// context given to Validate, Init, Start and Stop.

package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"

	"github.com/bachhieu/go-micro-chassis/config"

	"github.com/bachhieu/go-micro-chassis/app/buildinfo"
)

// ConfigSection is the config section the app reads Config from.
const ConfigSection = "app"

// ServersSection is the config section that holds one section per server
// (transport), keyed by the server name: servers.http, servers.grpc,
// servers.http-admin, ...
const ServersSection = "servers"

// Config identifies a running service instance.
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

	// OptionalRetry tunes the Init retries of optional modules. It is not
	// part of the instance identity: Attrs and LogValue leave it out.
	OptionalRetry RetryConfig `koanf:"optional_retry"`
}

// Merge returns i with every empty field filled from other. Fields set in i
// win.
func (i Config) Merge(other Config) Config {
	fill := func(dst *string, src string) {
		if *dst == "" {
			*dst = src
		}
	}
	fill(&i.Name, other.Name)
	fill(&i.Version, other.Version)
	fill(&i.Environment, other.Environment)
	fill(&i.Datacenter, other.Datacenter)
	fill(&i.Node, other.Node)
	fill(&i.Hostname, other.Hostname)
	fill(&i.PodName, other.PodName)
	fill(&i.PodIP, other.PodIP)
	fill(&i.Addr, other.Addr)
	fill(&i.InstanceID, other.InstanceID)
	i.OptionalRetry = other.OptionalRetry.merge(i.OptionalRetry)
	return i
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
func (i Config) Attrs() []any {
	var attrs []any
	add := func(key, value string) {
		if value != "" {
			attrs = append(attrs, slog.String(key, value))
		}
	}
	add("service", i.Name)
	add("version", i.Version)
	add("env", i.Environment)
	add("instance", i.InstanceID)
	return attrs
}

// LogValue logs every non-empty field as a group.
func (i Config) LogValue() slog.Value {
	var attrs []slog.Attr
	add := func(key, value string) {
		if value != "" {
			attrs = append(attrs, slog.String(key, value))
		}
	}
	add("name", i.Name)
	add("version", i.Version)
	add("environment", i.Environment)
	add("datacenter", i.Datacenter)
	add("node", i.Node)
	add("hostname", i.Hostname)
	add("pod_name", i.PodName)
	add("pod_ip", i.PodIP)
	add("addr", i.Addr)
	add("instance_id", i.InstanceID)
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

// loadConfigSection reads the app section of the package config instance.
func loadConfigSection() (Config, error) {
	var c Config
	err := config.UnmarshalKey(ConfigSection, &c)
	return c, err
}

// resolveConfig builds the app config. Earlier sources win:
//
//  1. options (WithName, WithVersion), given as opt;
//  2. the "app" config section, if config is initialized;
//  3. Kubernetes Downward API environment variables (configFromEnv);
//  4. the OS host name, and for InstanceID the pod name or else a random ID.
//
// A config section that cannot be read is an error: Run reports it.
func resolveConfig(
	opt Config,
	fromConfig func() (Config, error),
	getenv func(string) string,
	hostname func() (string, error),
) (Config, error) {
	fromCfg, err := fromConfig()
	if err != nil && !errors.Is(err, config.ErrNotInitialized) {
		err = fmt.Errorf("app config: %w", err)
	} else {
		err = nil
	}

	c := opt.Merge(fromCfg).Merge(configFromEnv(getenv))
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
	return c, err
}

// randomID returns 16 random hex characters.
func randomID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b) // never fails since Go 1.24
	return hex.EncodeToString(b)
}
