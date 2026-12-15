package buildinfo

import "testing"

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
