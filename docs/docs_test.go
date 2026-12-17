// Package docs tests the documentation.
package docs

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	goBlock  = regexp.MustCompile("(?ms)^```go\n(package .*?)^```$")
	mdLink   = regexp.MustCompile(`\]\(([^)\s]+)\)`)
	testFunc = regexp.MustCompile(`(?m)^func Test`)
)

// pages returns the Markdown pages with "\n" line ends, by path.
func pages(t *testing.T) map[string]string {
	t.Helper()
	found := map[string]string{}
	for _, pattern := range []string{"../README.md", "*.md", "guide/*.md", "benchmarks/*.md", "reference/*.md"} {
		files, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			found[f] = strings.ReplaceAll(string(b), "\r\n", "\n")
		}
	}
	return found
}

// TestGoProgramsCompile builds every Go block that starts with a package
// clause. An overlay makes each one a package of this repository, so it
// builds against this version of the chassis.
func TestGoProgramsCompile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root, err := filepath.Abs("compiled") // exists only in the overlay
	if err != nil {
		t.Fatal(err)
	}
	overlay := struct{ Replace map[string]string }{map[string]string{}}
	overlayFile := filepath.Join(dir, "overlay.json")
	out := filepath.Join(dir, "bin") + string(filepath.Separator)
	// go build ignores test files, go test -c ignores packages without any. With a
	// directory as -o, go build would skip the packages that are not main.
	build := []string{"build", "-overlay", overlayFile, "-o", os.DevNull}
	buildTests := []string{"test", "-c", "-vet=off", "-overlay", overlayFile, "-o", out}
	for page, text := range pages(t) {
		for i, m := range goBlock.FindAllStringSubmatch(text, -1) {
			name := fmt.Sprintf("%s%d", strings.ReplaceAll(strings.TrimSuffix(filepath.Base(page), ".md"), "-", ""), i)
			file := "block.go"
			if testFunc.MatchString(m[1]) {
				file = "block_test.go"
				buildTests = append(buildTests, "./compiled/"+name)
			} else {
				build = append(build, "./compiled/"+name)
			}
			src := filepath.Join(dir, name+"_"+file)
			if err := os.WriteFile(src, []byte(m[1]), 0o600); err != nil {
				t.Fatal(err)
			}
			overlay.Replace[filepath.Join(root, name, file)] = src
		}
	}
	if len(overlay.Replace) == 0 {
		t.Fatal("no Go program found in the pages")
	}
	b, err := json.Marshal(overlay)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(overlayFile, b, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{build, buildTests} {
		if out, err := exec.CommandContext(t.Context(), "go", args...).CombinedOutput(); err != nil {
			t.Errorf("go %s: %v\n%s", args[0], err, out)
		}
	}
}

// TestLinksExist checks the links to files of this repository.
func TestLinksExist(t *testing.T) {
	t.Parallel()
	for page, text := range pages(t) {
		for _, m := range mdLink.FindAllStringSubmatch(text, -1) {
			u, err := url.Parse(m[1])
			if err != nil {
				t.Errorf("%s: link %q: %v", page, m[1], err)
				continue
			}
			if u.Scheme != "" || u.Path == "" {
				continue
			}
			if _, err := os.Stat(filepath.Join(filepath.Dir(page), filepath.FromSlash(u.Path))); err != nil {
				t.Errorf("%s: link %q: no such file", page, m[1])
			}
		}
	}
}
