package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/doc/comment"
	"go/parser"
	"go/printer"
	"go/token"
	"io"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// configDocs prints the config keys of packages as Markdown. It reads the
// source, not the running service: every struct with koanf tags is found, the
// ones of the service included, with its doc comments and validation rules.
func (c *cli) configDocs(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("chassis config docs", flag.ContinueOnError)
	deps := flags.Bool("deps", false, "also document the packages they import, such as the chassis modules")
	patterns, err := c.parse(flags, args)
	if err != nil {
		return err
	}
	if len(patterns) == 0 {
		patterns = []string{"./..."}
	}

	list := []string{"list", "-json=ImportPath,Dir,GoFiles,Standard"}
	if *deps {
		list = append(list, "-deps")
	}
	out, err := c.run(ctx, "go", append(append(list, "--"), patterns...)...)
	if err != nil {
		return err
	}
	docs, err := readConfigPackages(bytes.NewReader(out))
	if err != nil {
		return err
	}
	docs.write(c.out)
	return nil
}

// configPackage is the part of a package that declares config.
type configPackage struct {
	path    string
	section string // "app", "servers.<name>", or "" when unknown
	order   []string
	structs map[string]*configStruct
	consts  map[string]string
}

// configStruct is a struct with koanf tags.
type configStruct struct {
	doc    string
	node   *ast.StructType
	file   *ast.File
	nested bool // the type of a field of another one
}

// configSources holds the packages by import path.
type configSources map[string]*configPackage

// readConfigPackages parses the packages of a "go list -json" output.
func readConfigPackages(list io.Reader) (configSources, error) {
	all := configSources{}
	dec := json.NewDecoder(list)
	for {
		var p struct {
			ImportPath, Dir string
			GoFiles         []string
			Standard        bool
		}
		if err := dec.Decode(&p); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, fmt.Errorf("read go list: %w", err)
		}
		if p.Standard {
			continue
		}
		pkg, err := parseConfigPackage(p.ImportPath, p.Dir, p.GoFiles)
		if err != nil {
			return nil, err
		}
		all[p.ImportPath] = pkg
	}
	for path, pkg := range all {
		for _, s := range pkg.structs {
			for _, f := range s.node.Fields.List {
				if target, _, _ := all.resolve(path, s.file, f.Type); target != nil {
					target.nested = true
				}
			}
		}
	}
	return all, nil
}

func parseConfigPackage(path, dir string, files []string) (*configPackage, error) {
	pkg := &configPackage{path: path, structs: map[string]*configStruct{}, consts: map[string]string{}}
	fset := token.NewFileSet()
	var parsed []*ast.File
	for _, name := range files {
		f, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", path, err)
		}
		parsed = append(parsed, f)
		for _, decl := range f.Decls {
			if d, ok := decl.(*ast.GenDecl); ok {
				pkg.addDecl(f, d)
			}
		}
	}
	for _, f := range parsed {
		pkg.findSection(f)
	}
	// A package that gets the name of its section from its caller declares
	// the usual one.
	pkg.section = cmp.Or(pkg.section, pkg.consts["DefaultSection"])
	return pkg, nil
}

// addDecl keeps the string constants and the structs with koanf tags of d.
func (p *configPackage) addDecl(f *ast.File, d *ast.GenDecl) {
	for _, spec := range d.Specs {
		switch s := spec.(type) {
		case *ast.ValueSpec:
			for i, name := range s.Names {
				if d.Tok == token.CONST && i < len(s.Values) {
					if v, ok := stringLit(s.Values[i]); ok {
						p.consts[name.Name] = v
					}
				}
			}
		case *ast.TypeSpec:
			st, ok := s.Type.(*ast.StructType)
			if !ok || !hasKoanfTag(st) {
				continue
			}
			doc := s.Doc
			if doc == nil {
				doc = d.Doc
			}
			p.order = append(p.order, s.Name.Name)
			p.structs[s.Name.Name] = &configStruct{doc: doc.Text(), node: st, file: f}
		}
	}
}

// findSection looks for the first UnmarshalKey call whose key can be read
// from the source.
func (p *configPackage) findSection(f *ast.File) {
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) != 2 || p.section != "" {
			return true
		}
		if fn, ok := call.Fun.(*ast.SelectorExpr); ok && fn.Sel.Name == "UnmarshalKey" {
			p.section = p.sectionOf(call.Args[0])
		}
		return true
	})
}

// sectionOf evaluates a section expression: a literal, a constant of the
// package, or one of them followed by the name of the module.
func (p *configPackage) sectionOf(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.BasicLit:
		s, _ := stringLit(e)
		return s
	case *ast.Ident:
		return p.consts[e.Name]
	case *ast.BinaryExpr:
		left := p.sectionOf(e.X)
		if left == "" {
			return ""
		}
		if right := p.sectionOf(e.Y); right != "" {
			return left + right
		}
		return strings.TrimSuffix(left, ".") + ".<name>"
	}
	return ""
}

// resolve returns the config struct a field type refers to, its package and
// what a list or a map adds to the key. The struct is nil for any other type.
func (all configSources) resolve(pkg string, f *ast.File, t ast.Expr) (s *configStruct, in, suffix string) {
	switch t := t.(type) {
	case *ast.StarExpr:
		return all.resolve(pkg, f, t.X)
	case *ast.MapType:
		s, in, suffix = all.resolve(pkg, f, t.Value)
		return s, in, ".<name>" + suffix
	case *ast.ArrayType:
		s, in, suffix = all.resolve(pkg, f, t.Elt)
		return s, in, "[]" + suffix
	case *ast.SelectorExpr:
		x, ok := t.X.(*ast.Ident)
		if !ok {
			return nil, "", ""
		}
		in := all.imported(f, x.Name)
		if p, ok := all[in]; ok {
			return p.structs[t.Sel.Name], in, ""
		}
	case *ast.Ident:
		if p, ok := all[pkg]; ok {
			return p.structs[t.Name], pkg, ""
		}
	}
	return nil, "", ""
}

// imported returns the path of the import that f knows as name. Without an
// alias the name is the last element of the path: true for the packages
// whose config is nested.
func (all configSources) imported(f *ast.File, name string) string {
	for _, imp := range f.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		if imp.Name != nil && imp.Name.Name == name || imp.Name == nil && path[strings.LastIndex(path, "/")+1:] == name {
			return path
		}
	}
	return ""
}

// configKey is one row of the output.
type configKey struct{ key, typ, rules, doc string }

// keys returns the keys of s and of the structs nested in it.
func (all configSources) keys(pkg string, s *configStruct, prefix string) []configKey {
	var keys []configKey
	for _, f := range s.node.Fields.List {
		name, opts, _ := strings.Cut(fieldTag(f, "koanf"), ",")
		if name == "-" || name == "" && opts != "squash" && opts != "remain" {
			continue
		}
		nested, in, suffix := all.resolve(pkg, s.file, f.Type)
		if opts == "squash" {
			if nested != nil {
				keys = append(keys, all.keys(in, nested, prefix)...)
			}
			continue
		}
		if opts == "remain" { // a map whose keys are keys of the section itself
			if nested != nil {
				keys = append(keys, all.keys(in, nested, prefix+strings.TrimPrefix(suffix, ".")+".")...)
			}
			continue
		}
		if nested != nil && nested != s {
			keys = append(keys, all.keys(in, nested, prefix+name+suffix+".")...)
			continue
		}
		doc := f.Doc.Text()
		if doc == "" {
			doc = f.Comment.Text()
		}
		keys = append(keys, configKey{prefix + name, typeName(f.Type), fieldTag(f, "validate"), doc})
	}
	return keys
}

func (all configSources) write(w io.Writer) {
	fmt.Fprint(w, "# Config reference\n\n"+
		"<!-- Written by \"chassis config docs\". Do not edit. -->\n")
	paths := make([]string, 0, len(all))
	for path := range all {
		paths = append(paths, path)
	}
	slices.SortFunc(paths, func(a, b string) int {
		return cmp.Or(cmp.Compare(all[a].section, all[b].section), cmp.Compare(a, b))
	})
	for _, path := range paths {
		pkg := all[path]
		roots := slices.DeleteFunc(slices.Clone(pkg.order), func(name string) bool { return pkg.structs[name].nested })
		for _, name := range roots {
			s := pkg.structs[name]
			// With several structs it is not known which one the section is.
			title := path[strings.LastIndex(path, "/")+1:] + "." + name
			if pkg.section != "" && len(roots) == 1 {
				title = pkg.section
			}
			fmt.Fprintf(w, "\n## `%s`\n\n`%s.%s`: %s\n\n", title, path, name, oneLine(s.doc))
			fmt.Fprint(w, "| Key | Type | Rules | Description |\n| --- | --- | --- | --- |\n")
			for _, k := range all.keys(path, s, "") {
				fmt.Fprintf(w, "| `%s` | %s | %s | %s |\n", k.key, cell(k.typ), cell(k.rules), strings.ReplaceAll(oneLine(k.doc), "|", `\|`))
			}
		}
	}
}

// cell returns s as code in a table cell, "" when it is empty.
func cell(s string) string {
	if s == "" {
		return ""
	}
	return "`" + strings.ReplaceAll(s, "|", `\|`) + "`"
}

// oneLine returns a doc comment as one line of Markdown. A <name> in it must
// not read as an HTML tag.
func oneLine(doc string) string {
	var p comment.Parser
	pr := comment.Printer{TextWidth: -1}
	return strings.ReplaceAll(strings.Join(strings.Fields(string(pr.Text(p.Parse(doc)))), " "), "<", `\<`)
}

func typeName(t ast.Expr) string {
	var buf bytes.Buffer
	if err := printer.Fprint(&buf, token.NewFileSet(), t); err != nil {
		return ""
	}
	switch s := buf.String(); s {
	case "time.Duration":
		return "duration"
	case "config.Secret":
		return "secret"
	default:
		return strings.TrimPrefix(s, "*")
	}
}

func fieldTag(f *ast.Field, key string) string {
	if f.Tag == nil {
		return ""
	}
	tag, err := strconv.Unquote(f.Tag.Value)
	if err != nil {
		return ""
	}
	return reflect.StructTag(tag).Get(key)
}

func hasKoanfTag(s *ast.StructType) bool {
	return slices.ContainsFunc(s.Fields.List, func(f *ast.Field) bool { return fieldTag(f, "koanf") != "" })
}

func stringLit(e ast.Expr) (string, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	return s, err == nil
}
