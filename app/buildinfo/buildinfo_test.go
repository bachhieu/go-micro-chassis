package buildinfo

import (
	"runtime/debug"
	"testing"
)

func TestRead(t *testing.T) {
	t.Parallel()

	b := Read()
	if b.GoVersion == "" {
		t.Error("GoVersion empty")
	}
	short := Build{Commit: "0123456789abcdef", Dirty: true}.ShortCommit()
	if short != "0123456789ab-dirty" {
		t.Errorf("ShortCommit = %q", short)
	}
	if (Build{}).ShortCommit() != "" || (Build{Version: "(devel)"}).ModuleVersion() != "" {
		t.Error("empty build should give empty values")
	}
}

func TestChassisVersion(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		info debug.BuildInfo
		want string
	}{
		{name: "chassis is main", info: debug.BuildInfo{Main: debug.Module{Path: ChassisModule, Version: "v0.3.0"}}, want: "v0.3.0"},
		{name: "dependency", info: debug.BuildInfo{Main: debug.Module{Path: "example.com/svc"}, Deps: []*debug.Module{{Path: ChassisModule, Version: "v0.2.1"}}}, want: "v0.2.1"},
		{name: "local replace", info: debug.BuildInfo{Deps: []*debug.Module{{Path: ChassisModule, Version: "v0.0.0", Replace: &debug.Module{Path: "../.."}}}}, want: "(devel)"},
		{name: "versioned replace", info: debug.BuildInfo{Deps: []*debug.Module{{Path: ChassisModule, Replace: &debug.Module{Path: "example.com/fork", Version: "v0.2.2"}}}}, want: "v0.2.2"},
		{name: "chassis submodule test binary", info: debug.BuildInfo{Main: debug.Module{Path: ChassisModule + "/database/sqldb", Version: "(devel)"}}, want: "(devel)"},
		{name: "absent", info: debug.BuildInfo{Main: debug.Module{Path: "example.com/svc"}}, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := chassisVersion(&tt.info); got != tt.want {
				t.Errorf("chassisVersion = %q, want %q", got, tt.want)
			}
		})
	}
}
