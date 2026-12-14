// Package metadata describes the running service instance: who it is
// (name, version, environment) and where it runs (datacenter, node, host,
// pod). The app resolves it once at start-up and passes it to every module
// through the context given to Validate, Init, Start and Stop.
package metadata

import (
	"context"
	"log/slog"
)

// DefaultSection is the config section the app reads Info from.
const DefaultSection = "app"

// Info identifies a running service instance.
type Info struct {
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
	// InstanceID identifies this process among the instances of the
	// service. It is never empty once resolved by the app.
	InstanceID string `koanf:"instance_id"`
}

// Merge returns i with every empty field filled from other. Fields set in i
// win.
func (i Info) Merge(other Info) Info {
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
	fill(&i.InstanceID, other.InstanceID)
	return i
}

// Env variables read by FromEnv, in order of preference. The POD_* and
// NODE_NAME names are the usual Kubernetes Downward API names; the K8S_*
// names are kept for existing deployments.
var (
	envPodName = []string{"POD_NAME", "K8S_POD_NAME"}
	envPodIP   = []string{"POD_IP", "K8S_POD_IP"}
	envNode    = []string{"NODE_NAME", "K8S_NODE_NAME", "K8S_NODE_IP"}
)

// FromEnv reads the pod and node fields set by the Kubernetes Downward API:
// PodName from POD_NAME (or K8S_POD_NAME), PodIP from POD_IP (or
// K8S_POD_IP) and Node from NODE_NAME (or K8S_NODE_NAME, K8S_NODE_IP).
// getenv is usually os.Getenv.
func FromEnv(getenv func(string) string) Info {
	first := func(keys []string) string {
		for _, k := range keys {
			if v := getenv(k); v != "" {
				return v
			}
		}
		return ""
	}
	return Info{
		PodName: first(envPodName),
		PodIP:   first(envPodIP),
		Node:    first(envNode),
	}
}

// Attrs returns the fields that identify the instance in every log record:
// service, version, env and instance. Empty fields are left out.
func (i Info) Attrs() []any {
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
func (i Info) LogValue() slog.Value {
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
	add("instance_id", i.InstanceID)
	return slog.GroupValue(attrs...)
}

type contextKey struct{}

// NewContext returns a copy of ctx that carries info.
func NewContext(ctx context.Context, info Info) context.Context {
	return context.WithValue(ctx, contextKey{}, info)
}

// FromContext returns the Info carried by ctx, if any.
func FromContext(ctx context.Context) (Info, bool) {
	info, ok := ctx.Value(contextKey{}).(Info)
	return info, ok
}
