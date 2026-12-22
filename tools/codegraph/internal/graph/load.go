package graph

import (
	"bufio"
	"errors"
	"fmt"
	"go/ast"
	"go/build"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

type pkg struct {
	dir   string // slash path relative to the module root, "." for the root
	files []*ast.File
	types *types.Package
	info  *types.Info
	busy  bool
}

// loader type-checks the module's own packages from source. Packages outside
// the module and the standard library are replaced by empty ones, so the graph
// can be built where private dependencies cannot be downloaded. Links between
// the module's own symbols survive that.
type loader struct {
	root   string
	module string
	fset   *token.FileSet
	pkgs   map[string]*pkg // by import path
	order  []*pkg
	std    types.Importer
	stubs  map[string]*types.Package
	tables map[string]bool // from CREATE TABLE in .sql files
}

var (
	moduleLine  = regexp.MustCompile(`^module\s+"?([^\s"]+)`)
	createTable = regexp.MustCompile(`(?i)\bcreate\s+table\s+(?:if\s+not\s+exists\s+)?"?([a-z_][\w]*)"?(?:\."?([a-z_]\w*)"?)?`)
	versionElem = regexp.MustCompile(`^v\d+$`)
)

// Build indexes the Go module rooted at root.
func Build(root string) (*Graph, error) {
	l := &loader{
		root: root, fset: token.NewFileSet(), pkgs: map[string]*pkg{},
		stubs: map[string]*types.Package{}, tables: map[string]bool{},
	}
	var err error
	if l.module, err = modulePath(filepath.Join(root, "go.mod")); err != nil {
		return nil, err
	}
	l.std = importer.ForCompiler(l.fset, "source", nil)
	if err := l.parse(); err != nil {
		return nil, err
	}
	if len(l.pkgs) == 0 {
		return nil, fmt.Errorf("no Go files in %s", root)
	}
	for importPath := range l.pkgs {
		l.check(importPath)
	}
	return l.link(), nil
}

func modulePath(file string) (string, error) {
	f, err := os.Open(file)
	if err != nil {
		return "", fmt.Errorf("the graph needs a module root: %w", err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if m := moduleLine.FindStringSubmatch(sc.Text()); m != nil {
			return m[1], nil
		}
	}
	return "", errors.Join(fmt.Errorf("no module line in %s", file), sc.Err())
}

func (l *loader) parse() error {
	return filepath.WalkDir(l.root, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		base := d.Name()
		if d.IsDir() {
			if name == l.root {
				return nil
			}
			if base == "vendor" || base == "testdata" || base == "node_modules" || strings.HasPrefix(base, ".") || strings.HasPrefix(base, "_") {
				return filepath.SkipDir
			}
			if _, err := os.Stat(filepath.Join(name, "go.mod")); err == nil {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		switch {
		case strings.HasSuffix(base, ".sql"):
			text, err := os.ReadFile(name)
			if err != nil {
				return err
			}
			for _, m := range createTable.FindAllStringSubmatch(string(text), -1) {
				l.tables[tableName(m[1], m[2])] = true
			}
		case strings.HasSuffix(base, ".go") && !strings.HasSuffix(base, "_test.go"):
			return l.parseFile(name)
		}
		return nil
	})
}

func (l *loader) parseFile(name string) error {
	dir, base := filepath.Split(name)
	if ok, err := build.Default.MatchFile(dir, base); err != nil || !ok {
		return nil // excluded by a build tag, or unreadable as Go
	}
	rel, err := filepath.Rel(l.root, name)
	if err != nil {
		return err
	}
	src, err := os.ReadFile(name)
	if err != nil {
		return err
	}
	rel = filepath.ToSlash(rel)
	// A syntax error still yields the declarations before it.
	file, _ := parser.ParseFile(l.fset, rel, src, parser.ParseComments|parser.SkipObjectResolution)
	if file == nil {
		return nil
	}
	relDir := path.Dir(rel)
	importPath := l.module
	if relDir != "." {
		importPath += "/" + relDir
	}
	p := l.pkgs[importPath]
	if p == nil {
		p = &pkg{dir: relDir}
		l.pkgs[importPath] = p
	}
	// One directory can hold a second package behind "go run"; keep the first.
	if len(p.files) == 0 || p.files[0].Name.Name == file.Name.Name {
		p.files = append(p.files, file)
	}
	return nil
}

// Import implements types.Importer.
func (l *loader) Import(importPath string) (*types.Package, error) {
	if importPath == "unsafe" {
		return types.Unsafe, nil
	}
	if p := l.pkgs[importPath]; p != nil {
		l.check(importPath)
		if p.types != nil {
			return p.types, nil
		}
		return l.stub(importPath), nil // import cycle
	}
	first, _, _ := strings.Cut(importPath, "/")
	if !strings.Contains(first, ".") {
		if p, err := l.std.Import(importPath); err == nil {
			return p, nil
		}
	}
	return l.stub(importPath), nil
}

func (l *loader) stub(importPath string) *types.Package {
	if p := l.stubs[importPath]; p != nil {
		return p
	}
	name := path.Base(importPath)
	if versionElem.MatchString(name) {
		name = path.Base(path.Dir(importPath))
	}
	name, _, _ = strings.Cut(strings.TrimPrefix(name, "go-"), ".")
	p := types.NewPackage(importPath, strings.ReplaceAll(name, "-", "_"))
	p.MarkComplete()
	l.stubs[importPath] = p
	return p
}

func (l *loader) check(importPath string) {
	p := l.pkgs[importPath]
	if p.types != nil || p.busy {
		return
	}
	p.busy = true
	p.info = &types.Info{
		Types:      map[ast.Expr]types.TypeAndValue{},
		Defs:       map[*ast.Ident]types.Object{},
		Uses:       map[*ast.Ident]types.Object{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
	}
	conf := types.Config{
		Importer:                 l,
		Error:                    func(error) {}, // expected: stubbed packages are empty
		DisableUnusedImportCheck: true,
	}
	p.types, _ = conf.Check(importPath, l.fset, p.files, p.info)
	p.busy = false
	l.order = append(l.order, p)
}

func tableName(first, second string) string {
	if second == "" {
		return strings.ToLower(first)
	}
	return strings.ToLower(first + "." + second)
}
