package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

type testID struct {
	pkg  string
	name string
}

type location struct {
	file string
	line int
}

type catalog map[testID]location

type testModule struct {
	Path   string `json:"Path"`
	IsMain bool   `json:"Main"`
}

type testPackage struct {
	Module       testModule `json:"Module"`
	ImportPath   string     `json:"ImportPath"`
	TestGoFiles  []string   `json:"TestGoFiles"`
	XTestGoFiles []string   `json:"XTestGoFiles"`
}

func (id testID) String() string {
	return id.pkg + "::" + id.name
}

func (l location) String() string {
	return fmt.Sprintf("%s:%d", display(l.file), l.line)
}

func discover(tags string) (catalog, error) {
	cmd := exec.Command("go", "list", "-tags="+tags, "-json=Module,ImportPath,TestGoFiles,XTestGoFiles", "./...")
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=readonly")
	var stderr bytes.Buffer

	cmd.Stderr = &stderr
	data, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list: %w: %s", err, strings.TrimSpace(stderr.String()))
	}

	tests, err := decodePackages(data)
	if err != nil {
		return nil, err
	}
	if len(tests) == 0 {
		return nil, fmt.Errorf("no tests found with tags %q", tags)
	}

	return tests, nil
}

func decodePackages(data []byte) (catalog, error) {
	tests := make(catalog)
	decoder := json.NewDecoder(bytes.NewReader(data))
	for {
		var pkg testPackage

		err := decoder.Decode(&pkg)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("decode go list: %w", err)
		}
		name, err := pkg.packagePath()
		if err != nil {
			return nil, err
		}
		dir, err := filepath.Localize(name)
		if err != nil {
			return nil, err
		}
		if err := validateDir(dir); err != nil {
			return nil, err
		}
		var mainPos location

		for _, file := range append(pkg.TestGoFiles, pkg.XTestGoFiles...) {
			if filepath.Base(file) != file || !strings.HasSuffix(file, "_test.go") {
				return nil, fmt.Errorf("invalid test filename %q", file)
			}
			if err := tests.addFile(name, filepath.Join(dir, file), &mainPos); err != nil {
				return nil, err
			}
		}
	}

	return tests, nil
}

func (pkg *testPackage) packagePath() (string, error) {
	module := pkg.Module.Path
	if len(module) == 0 || !pkg.Module.IsMain {
		return "", fmt.Errorf("invalid main module package %q", pkg.ImportPath)
	}
	if pkg.ImportPath == module {
		return ".", nil
	}
	name, isFound := strings.CutPrefix(pkg.ImportPath, module+"/")
	if !isFound || name == "." {
		return "", fmt.Errorf("invalid package path: %s", display(pkg.ImportPath))
	}

	return name, nil
}

func (tests catalog) addFile(pkg, path string, mainPos *location) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s: expected regular file", display(path))
	}
	set := token.NewFileSet()
	file, err := parser.ParseFile(set, path, nil, parser.SkipObjectResolution)
	if err != nil {
		return err
	}
	for _, decl := range file.Decls {
		fn, isOK := decl.(*ast.FuncDecl)
		if !isOK || fn.Recv != nil || !isTest(fn.Name.Name) {
			continue
		}
		id := testID{pkg: pkg, name: fn.Name.Name}
		pos := location{file: path, line: set.PositionFor(fn.Pos(), false).Line}
		arg := testArgument(fn.Type)
		if id.name == "TestMain" && arg == "M" {
			if mainPos.line != 0 {
				return fmt.Errorf("multiple definitions of TestMain in %s: %s and %s", display(pkg), *mainPos, pos)
			}
			*mainPos = pos

			continue
		}
		if arg != "T" {
			return fmt.Errorf("%s: invalid test signature for %s", pos, id)
		}
		if previous, isOK := tests[id]; isOK {
			return fmt.Errorf("duplicate test %s: %s and %s", id, previous, pos)
		}
		tests[id] = pos
	}

	return nil
}

func isTest(name string) bool {
	suffix, isFound := strings.CutPrefix(name, "Test")
	if !isFound {
		return false
	}
	r, _ := utf8.DecodeRuneInString(suffix)

	return !unicode.IsLower(r)
}

func testArgument(fn *ast.FuncType) string {
	if fn.TypeParams != nil || fn.Results.NumFields() != 0 || fn.Params.NumFields() != 1 {
		return ""
	}
	ptr, isPointer := fn.Params.List[0].Type.(*ast.StarExpr)
	if !isPointer {
		return ""
	}
	switch arg := ptr.X.(type) {
	case *ast.Ident:
		return arg.Name
	case *ast.SelectorExpr:
		return arg.Sel.Name
	}

	return ""
}

func subtractBase(extra, base catalog) error {
	var lost []string

	for id, previous := range base {
		current, isPresent := extra[id]
		switch {
		case !isPresent:
			lost = append(lost, fmt.Sprintf("%s removed (%s)", id, previous))
		case current.file != previous.file:
			lost = append(lost, fmt.Sprintf("%s moved (%s -> %s)", id, previous, current))
		default:
			delete(extra, id)
		}
	}
	if len(lost) > 0 {
		slices.Sort(lost)

		return fmt.Errorf("build tags changed base tests: %s", strings.Join(lost, ", "))
	}
	if len(extra) == 0 {
		return errors.New("build tags added no tests")
	}

	return nil
}
