package main

import (
	"bytes"
	"embed"
	"errors"
	"flag"
	"fmt"
	"go/format"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"text/template"
)

//go:embed templates/*.tmpl
var templateFiles embed.FS

var templates = template.Must(template.ParseFS(templateFiles, "templates/*.tmpl"))

// namePattern is a NAME argument: lowercase words joined by "-" or "_".
var namePattern = regexp.MustCompile(`^[a-z][a-z0-9]*([-_][a-z0-9]+)*$`)

// scaffold is the data of the templates.
type scaffold struct {
	Package string // package of the generated files
	Name    string // as given: order-created
	Snake   string // order_created
	Pascal  string // OrderCreated
	Version string // version of this tool
}

func newScaffold(name string) (scaffold, error) {
	if !namePattern.MatchString(name) {
		return scaffold{}, usagef("name %q: want lowercase words joined by - or _, such as order-created", name)
	}
	words := strings.FieldsFunc(name, func(r rune) bool { return r == '-' || r == '_' })
	s := scaffold{Name: name, Snake: strings.Join(words, "_"), Version: toolVersion()}
	for _, w := range words {
		s.Pascal += strings.ToUpper(w[:1]) + w[1:]
	}
	return s, nil
}

func (c *cli) generate(args []string) error {
	if len(args) == 0 {
		return usagef("usage: chassis generate http-handler|consumer|migration NAME")
	}
	kind := args[0]
	switch kind {
	case "-h", "-help", "--help":
		fmt.Fprint(c.out, usage)
		return nil
	case "http-handler", "consumer", "migration":
	default:
		return usagef("cannot generate %q: want http-handler, consumer or migration", kind)
	}

	flags := flag.NewFlagSet("chassis generate "+kind, flag.ContinueOnError)
	defaultDir := "."
	if kind == "migration" {
		defaultDir = "migrations"
	}
	dir := flags.String("dir", defaultDir, "directory to write to, created if needed")
	var pkg string
	if kind != "migration" {
		flags.StringVar(&pkg, "package", "", "Go package name (default: the package in the directory, else its name)")
	}
	names, err := c.parse(flags, args[1:])
	if err != nil {
		return err
	}
	if len(names) != 1 {
		return usagef("generate %s takes one NAME", kind)
	}
	s, err := newScaffold(names[0])
	if err != nil {
		return err
	}

	if kind == "migration" {
		return c.generateMigration(*dir, s)
	}
	if s.Package, err = packageName(*dir, pkg); err != nil {
		return err
	}
	suffix, tmpl := "_handler", "http_handler"
	if kind == "consumer" {
		suffix, tmpl = "_consumer", "consumer"
	}
	return c.write(*dir, []file{
		{name: s.Snake + suffix + ".go", template: tmpl + ".go.tmpl"},
		{name: s.Snake + suffix + "_test.go", template: tmpl + "_test.go.tmpl"},
	}, s)
}

var migrationVersion = regexp.MustCompile(`^(\d+)_.*\.sql$`)

// generateMigration writes the migration after the latest one of dir.
func (c *cli) generateMigration(dir string, s scaffold) error {
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read migrations: %w", err)
	}
	var latest int64
	for _, e := range entries {
		if m := migrationVersion.FindStringSubmatch(e.Name()); m != nil {
			v, err := strconv.ParseInt(m[1], 10, 64)
			if err != nil {
				return fmt.Errorf("migration %s: %w", e.Name(), err)
			}
			latest = max(latest, v)
		}
	}
	name := fmt.Sprintf("%04d_%s.up.sql", latest+1, s.Snake)
	return c.write(dir, []file{{name: name, template: "migration.sql.tmpl"}}, s)
}

// file is one file to write from a template.
type file struct{ name, template string }

// write renders every file before it writes one, and never replaces a file.
func (c *cli) write(dir string, files []file, s scaffold) error {
	contents := make([][]byte, len(files))
	for i, f := range files {
		var buf bytes.Buffer
		if err := templates.ExecuteTemplate(&buf, f.template, s); err != nil {
			return fmt.Errorf("render %s: %w", f.name, err)
		}
		contents[i] = buf.Bytes()
		if strings.HasSuffix(f.name, ".go") {
			src, err := format.Source(contents[i])
			if err != nil {
				return fmt.Errorf("format %s: %w", f.name, err)
			}
			contents[i] = src
		}
		if _, err := os.Lstat(filepath.Join(dir, f.name)); err == nil { //nolint:gosec // the developer chose the directory
			return fmt.Errorf("%s already exists", filepath.Join(dir, f.name))
		}
	}
	if err := os.MkdirAll(dir, 0o750); err != nil { //nolint:gosec // the developer chose the directory
		return fmt.Errorf("create directory: %w", err)
	}
	for i, f := range files {
		path := filepath.Join(dir, f.name)
		if err := writeNew(path, contents[i]); err != nil {
			return err
		}
		fmt.Fprintln(c.out, "created", filepath.ToSlash(path))
	}
	return nil
}

func writeNew(path string, content []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644) //nolint:gosec // source code, in a directory the developer chose
	if err != nil {
		return fmt.Errorf("create file: %w", err)
	}
	_, err = f.Write(content)
	if err = errors.Join(err, f.Close()); err != nil {
		return fmt.Errorf("write file: %w", err)
	}
	return nil
}

// packageName returns name if given, else the package of the Go files of
// dir, else the name of dir.
func packageName(dir, name string) (string, error) {
	if name == "" {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			return "", fmt.Errorf("list %s: %w", dir, err)
		}
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue // may be the _test package
			}
			src, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.PackageClauseOnly)
			if err != nil {
				return "", fmt.Errorf("read the package of %s: %w", dir, err)
			}
			return src.Name.Name, nil
		}
		abs, err := filepath.Abs(dir)
		if err != nil {
			return "", fmt.Errorf("resolve %s: %w", dir, err)
		}
		name = strings.ToLower(strings.NewReplacer("-", "", "_", "", ".", "").Replace(filepath.Base(abs)))
	}
	if !token.IsIdentifier(name) {
		return "", usagef("%q is not a package name: set one with --package", name)
	}
	return name, nil
}
