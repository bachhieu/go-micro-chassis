// Package buildinfo reads what Go embeds in the binary
// (debug.ReadBuildInfo): module version, VCS commit, commit time, dirty
// flag and Go version. No -ldflags needed.
package buildinfo

import (
	"log/slog"
	"runtime"
	"runtime/debug"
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
}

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
