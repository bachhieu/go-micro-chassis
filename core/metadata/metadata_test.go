package metadata_test

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/bachhieu/go-micro-chassis/core/metadata"
)

func TestMerge(t *testing.T) {
	t.Parallel()

	got := metadata.Info{Name: "svc", Version: ""}.Merge(metadata.Info{
		Name: "other", Version: "1.0.0", Environment: "prod", InstanceID: "abc",
	})
	want := metadata.Info{Name: "svc", Version: "1.0.0", Environment: "prod", InstanceID: "abc"}
	if got != want {
		t.Errorf("Merge = %+v, want %+v", got, want)
	}
}

func TestFromEnv(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		env  map[string]string
		want metadata.Info
	}{
		"empty": {nil, metadata.Info{}},
		"downward API names": {
			map[string]string{"POD_NAME": "svc-7d9", "POD_IP": "10.1.2.3", "NODE_NAME": "node-1"},
			metadata.Info{PodName: "svc-7d9", PodIP: "10.1.2.3", Node: "node-1"},
		},
		"K8S_ names": {
			map[string]string{"K8S_POD_NAME": "svc-7d9", "K8S_POD_IP": "10.1.2.3", "K8S_NODE_IP": "192.168.1.5"},
			metadata.Info{PodName: "svc-7d9", PodIP: "10.1.2.3", Node: "192.168.1.5"},
		},
		"downward API names win": {
			map[string]string{"POD_NAME": "a", "K8S_POD_NAME": "b"},
			metadata.Info{PodName: "a"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := metadata.FromEnv(func(k string) string { return tt.env[k] }); got != tt.want {
				t.Errorf("FromEnv = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestContext(t *testing.T) {
	t.Parallel()

	if _, ok := metadata.FromContext(context.Background()); ok {
		t.Error("FromContext on empty ctx: ok = true")
	}
	info := metadata.Info{Name: "svc", InstanceID: "abc"}
	got, ok := metadata.FromContext(metadata.NewContext(context.Background(), info))
	if !ok || got != info {
		t.Errorf("FromContext = %+v, %v", got, ok)
	}
}

func TestLogging(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	info := metadata.Info{Name: "svc", Version: "1.0.0", PodIP: "10.1.2.3", InstanceID: "abc"}
	log := slog.New(slog.NewTextHandler(&buf, nil))
	log.With(info.Attrs()...).Info("hello", "meta", info)

	out := buf.String()
	for _, want := range []string{
		"service=svc", "version=1.0.0", "instance=abc",
		"meta.name=svc", "meta.pod_ip=10.1.2.3", "meta.instance_id=abc",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("log %q missing %q", out, want)
		}
	}
	for _, unwanted := range []string{"env=", "meta.environment", "meta.node"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("log %q has empty field %q", out, unwanted)
		}
	}
}
