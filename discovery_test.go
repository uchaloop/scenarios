package main

import (
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiscovery(t *testing.T) {
	path := writeFile(t, t.TempDir(), "a_test.go", `package example
import t "testing"
type T = t.T
type S int
func (S) TestMethod(*t.T){}

func Testlower(*t.T){}

func Testя(*t.T){}

func Test(*t.T){}

func TestЯ(*t.T){}

func Test_1(*T){}

func TestMain(*t.T){}

func Example(){}

func FuzzA(*t.F){}
`)
	tests := make(catalog)
	if err := tests.addFile(".", path, &location{}); err != nil {
		t.Fatal(err)
	}
	if len(tests) != 4 {
		t.Fatal(tests)
	}
	for _, name := range []string{"Test", "TestЯ", "Test_1", "TestMain"} {
		if tests[testID{pkg: ".", name: name}].file != path {
			t.Fatal(name)
		}
	}
}

func TestMainDiscovery(t *testing.T) {
	const (
		inner        = "package a\nimport t \"testing\"\n"
		outer        = "package a_test\nimport . \"testing\"\n"
		hook         = "func TestMain(*t.M){}\n"
		externalHook = "func TestMain(*M){}\n"
	)
	tests := []struct {
		name, first, second, conflict string
		isTest                        bool
	}{
		{name: "internal", first: inner + hook},
		{name: "external", first: outer + externalHook},
		{name: "same file", first: inner + hook + hook, conflict: "a_test.go:4"},
		{name: "two files", first: inner + hook, second: inner + hook, conflict: "b_test.go:3"},
		{name: "two packages", first: inner + hook, second: outer + externalHook, conflict: "b_test.go:3"},
		{name: "external test", first: inner + hook, second: outer + "func TestMain(*T){}", isTest: true},
		{name: "internal test", first: inner + "func TestMain(*t.T){}", second: outer + externalHook, isTest: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			found := make(catalog)
			var mainPos location

			first := writeFile(t, dir, "a_test.go", tt.first)
			err := found.addFile(".", first, &mainPos)
			if err == nil && len(tt.second) > 0 {
				err = found.addFile(".", writeFile(t, dir, "b_test.go", tt.second), &mainPos)
			}
			if len(tt.conflict) > 0 {
				if err == nil || !strings.Contains(err.Error(), "multiple definitions of TestMain") ||
					!strings.Contains(err.Error(), first+":3 and ") || !strings.HasSuffix(err.Error(), tt.conflict) {
					t.Fatal(err)
				}

				return
			}
			_, isFound := found[testID{pkg: ".", name: "TestMain"}]
			if err != nil || mainPos.line == 0 || isFound != tt.isTest || len(found) > 1 {
				t.Fatal(err, mainPos, found)
			}
		})
	}
}

func TestSignature(t *testing.T) {
	dir := t.TempDir()
	tests := []struct {
		name       string
		signatures []string
	}{
		{name: "TestA", signatures: []string{"()", "(t T)", "(a,b *T)", "(t *T) error", "[A any](*T)", "(*M)"}},
		{name: "TestMain", signatures: []string{
			"()", "(a,b *M)", "(*M) error", "[P any](*M)", "[P any](*T)", "(...*M)", "(m (*M))", "(*B)",
		}},
	}
	for _, tt := range tests {
		for _, signature := range tt.signatures {
			path := writeFile(t, dir, "a_test.go", "package a\nfunc "+tt.name+signature+" {}")
			if err := make(catalog).addFile(".", path, &location{}); err == nil {
				t.Error(tt.name, signature)
			}
		}
	}
}

func TestDuplicateID(t *testing.T) {
	dir := t.TempDir()
	tests := make(catalog)
	first := writeFile(t, dir, "a_test.go", "package a\nfunc TestA(*T){}")
	second := writeFile(t, dir, "b_test.go", "package a_test\n\nfunc TestA(*T){}")
	if err := tests.addFile(".", first, &location{}); err != nil {
		t.Fatal(err)
	}
	err := tests.addFile(".", second, &location{})
	if err == nil ||
		!strings.Contains(err.Error(), first+":2 and "+second+":3") {
		t.Fatal(err)
	}
}

func TestProfileDifference(t *testing.T) {
	root := testID{pkg: ".", name: "TestA"}
	job := testID{pkg: "job", name: "TestA"}
	base := catalog{root: {file: "a"}}
	original := maps.Clone(base)
	for _, extra := range []catalog{{root: {file: "a"}}, {job: {file: "b"}}} {
		if err := subtractBase(extra, base); err == nil {
			t.Fatal("accepted invalid profile")
		}
		if !maps.Equal(base, original) {
			t.Fatal("changed base", base)
		}
	}
	err := subtractBase(
		catalog{root: {file: "new", line: 5}},
		catalog{job: {file: "b", line: 2}, root: {file: "a", line: 1}},
	)
	const want = "build tags changed base tests: .::TestA moved (a:1 -> new:5), job::TestA removed (b:2)"
	if err == nil || err.Error() != want {
		t.Fatal(err)
	}
	extra := catalog{root: {file: "a", line: 4}, job: {file: "b"}}
	if err := subtractBase(extra, base); err != nil || !maps.Equal(extra, catalog{job: {file: "b"}}) || !maps.Equal(base, original) {
		t.Fatal(err, extra)
	}
}

func TestPackageStream(t *testing.T) {
	const pkg = `{"Module":{"Main":true,"Path":"m"},"ImportPath":"m"}`
	if _, err := decodePackages([]byte(pkg + "\n" + pkg)); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	previous, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(previous); err != nil {
			t.Fatal(err)
		}
	})
	writeFile(t, dir, "a_test.go", "package a\nfunc TestA(*T){}")
	writeFile(t, dir, "sub/b_test.go", "package sub_test\nfunc TestB(*T){}")
	const stream = `{"Module":{"Main":true,"Path":"m"},"ImportPath":"m","TestGoFiles":["a_test.go"]}
{"Module":{"Main":true,"Path":"m"},"ImportPath":"m/sub","XTestGoFiles":["b_test.go"]}`
	got, err := decodePackages([]byte(stream))
	want := catalog{
		{pkg: ".", name: "TestA"}:   {file: "a_test.go", line: 2},
		{pkg: "sub", name: "TestB"}: {file: filepath.Join("sub", "b_test.go"), line: 2},
	}
	if err != nil || !maps.Equal(got, want) {
		t.Fatal(err, got)
	}
	suffixes := []string{
		"{", "]", "}", "null", "{}", `{"ImportPath":"m"}`,
		`{"Module":{"Main":true,"Path":"m"}}`,
		`{"Module":{"Main":false,"Path":"m"},"ImportPath":"m"}`,
		`{"Module":{"Main":true},"ImportPath":"m"}`,
	}
	for _, suffix := range suffixes {
		if _, err := decodePackages([]byte(pkg + "\n" + suffix)); err == nil {
			t.Errorf("accepted %q", suffix)
		}
	}
}

func TestPackagePath(t *testing.T) {
	pkg := testPackage{Module: testModule{IsMain: true, Path: "example.org/m"}}
	tests := []struct{ path, want string }{
		{path: "example.org/m", want: "."},
		{path: "example.org/m/a/b", want: "a/b"},
	}
	for _, tt := range tests {
		pkg.ImportPath = tt.path
		if got, err := pkg.packagePath(); err != nil || got != tt.want {
			t.Fatal(got, err)
		}
	}
	for _, path := range []string{
		"", "other", "example.org/more", "example.org/m/", "example.org/m/.",
		"example.org/m/../tests", "example.org/m//tests", "example.org/m/tests/",
		"example.org/m/./tests", "example.org/m/tests/../tests",
	} {
		data := []byte(`{"Module":{"Main":true,"Path":"example.org/m"},"ImportPath":"` + path + `"}`)
		if _, err := decodePackages(data); err == nil {
			t.Error(path)
		}
	}
}

func TestLocation(t *testing.T) {
	path := writeFile(t, t.TempDir(), "a_test.go", "package a\n//line other.go:999\nfunc TestX(*T){}")
	tests := make(catalog)
	if err := tests.addFile(".", path, &location{}); err != nil {
		t.Fatal(err)
	}
	if got := tests[testID{pkg: ".", name: "TestX"}].String(); got != path+":3" {
		t.Fatal(got)
	}

	if got := (location{file: "path\nfile", line: 3}).String(); got != "\"path\\nfile\":3" {
		t.Fatal(got)
	}
	dir := t.TempDir()
	for _, directive := range []string{"", "//line other.go:999\n"} {
		path := writeFile(t, dir, "bad_test.go", "package a\n"+directive+"func TestBad( {")
		_, want := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err := tests.addFile(".", path, &location{}); want == nil || err == nil || err.Error() != want.Error() {
			t.Fatal(err, want)
		}
	}
	path = writeFile(t, dir, "hooks_test.go", `package a
//line x:900
func TestMain(*M){}
//line x:900
func TestMain(*M){}`)
	err := tests.addFile(".", path, &location{})
	if err == nil || !strings.Contains(err.Error(), path+":3 and "+path+":5") {
		t.Fatal(err)
	}
}
