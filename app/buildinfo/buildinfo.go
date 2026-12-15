// Package buildinfo reads what Go embeds in the binary
// (debug.ReadBuildInfo): module version, VCS commit, commit time, dirty
// flag and Go version. No -ldflags needed.
package buildinfo

import (
	"log/slog"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"
)

// Build describes the binary, read from the build information Go embeds
// (debug.ReadBuildInfo): no -ldflags needed. VCS fields are empty when the
// binary was built outside a repository, with -buildvcs=false, or by go run.
type Build struct {
	// Module is the main module path.
	Module string `json:"module"`
	// Version is the main module version, "(devel)" for a local build.
	Version string `json:"version"`
	// Commit is the VCS revision.
	Commit string `json:"commit"`
	// Time is the commit time.
	Time time.Time `json:"time,omitzero"`
	// Dirty reports uncommitted changes at build time.
	Dirty bool `json:"dirty"`
	// GoVersion is the Go version that built the binary.
	GoVersion string `json:"go_version"`
	// Chassis is the version of the chassis module linked into the binary,
	// "(devel)" when it is built from a local checkout or a replace.
	Chassis string `json:"chassis,omitempty"`
}

// ChassisModule is the module path of the chassis.
const ChassisModule = "github.com/bachhieu/go-micro-chassis"

// ShortCommit returns the first 12 characters of Commit, plus "-dirty"
// when the tree had changes.
func (b Build) ShortCommit() string {
	c := b.Commit
	if len(c) > 12 {
		c = c[:12]
	}
	if c != "" && b.Dirty {
		c += "-dirty"
	}
	return c
}

// LogValue logs the set fields as a group.
func (b Build) LogValue() slog.Value {
	attrs := []slog.Attr{slog.String("go", b.GoVersion)}
	if b.Version != "" {
		attrs = append(attrs, slog.String("version", b.Version))
	}
	if b.Chassis != "" {
		attrs = append(attrs, slog.String("chassis", b.Chassis))
	}
	if b.Commit != "" {
		attrs = append(attrs, slog.String("commit", b.ShortCommit()))
	}
	if !b.Time.IsZero() {
		attrs = append(attrs, slog.Time("time", b.Time))
	}
	return slog.GroupValue(attrs...)
}

var buildOnce = sync.OnceValue(func() Build {
	b := Build{GoVersion: runtime.Version()}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return b
	}
	b.Module, b.Version = info.Main.Path, info.Main.Version
	b.Chassis = chassisVersion(info)
	if info.GoVersion != "" {
		b.GoVersion = info.GoVersion
	}
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			b.Commit = s.Value
		case "vcs.time":
			b.Time, _ = time.Parse(time.RFC3339, s.Value)
		case "vcs.modified":
			b.Dirty = s.Value == "true"
		}
	}
	return b
})

// chassisVersion returns the version of the chassis module in info: the
// main module's when the binary is the chassis itself, else the dependency's,
// "(devel)" when it is replaced by a local directory. A test binary lists
// no dependencies: for one of a chassis module (database/sqldb, ...) it
// returns that module's version, else "".
func chassisVersion(info *debug.BuildInfo) string {
	if info.Main.Path == ChassisModule {
		return info.Main.Version
	}
	for _, d := range info.Deps {
		if d.Path != ChassisModule {
			continue
		}
		if d.Replace != nil {
			if d.Replace.Version != "" {
				return d.Replace.Version
			}
			return "(devel)"
		}
		return d.Version
	}
	if strings.HasPrefix(info.Main.Path, ChassisModule+"/") {
		return info.Main.Version
	}
	return ""
}

// Read returns the build information of the running binary. It is read
// once and cached.
func Read() Build { return buildOnce() }

// ModuleVersion returns the main module version when it is a real one
// (go install module@v1.2.3), empty for a local "(devel)" build.
func (b Build) ModuleVersion() string {
	if b.Version == "(devel)" {
		return ""
	}
	return b.Version
}
