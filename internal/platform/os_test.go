package platform

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFileIsNotATerminal(t *testing.T) {
	t.Parallel()

	f, err := os.Create(filepath.Join(t.TempDir(), "out.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if IsTerminal(f) || HasColor(f) {
		t.Errorf("file: terminal = %v, color = %v, want false", IsTerminal(f), HasColor(f))
	}
}

func TestNullDeviceHasNoColorOnWindows(t *testing.T) {
	t.Parallel()

	if !IsWindows() {
		t.Skip("the null device counts as a terminal elsewhere")
	}
	f, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if HasColor(f) {
		t.Error("HasColor(NUL) = true")
	}
}
