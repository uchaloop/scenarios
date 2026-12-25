package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
)

func TestFlags(t *testing.T) {
	t.Run("invalid arguments", func(t *testing.T) {
		tests := [][]string{
			{"extra"},
			{"-dir", ".", "-tags", "x", "-tags-dir", "."},
			{"-dir", "tests/parser", "-tags", "x", "-tags-dir", "tests/command"},
			{"-unknown"},
			{"-dir="},
			{"-dir", ".."},
			{"-tags="},
			{"-tags", "integration"},
			{"-tags-dir", "tests"},
			{"-tags", "x", "-tags-dir", "tests"},
		}
		for _, tt := range tests {
			var out, stderr bytes.Buffer

			if code := run(tt, &out, &stderr); code != 2 || out.Len() != 0 || stderr.Len() == 0 {
				t.Errorf("%v: code %d, stdout %q, stderr %q", tt, code, out.String(), stderr.String())
			}
		}
	})

	t.Run("help", func(t *testing.T) {
		var out, stderr bytes.Buffer

		if code := run([]string{"-h"}, &out, &stderr); code != 0 || out.Len() != 0 {
			t.Fatal(code, out.String(), stderr.String())
		}
		got := make(map[string]int)
		for _, line := range strings.Split(stderr.String(), "\n") {
			fields := strings.Fields(line)
			if len(fields) == 0 || !strings.HasPrefix(fields[0], "-") {
				continue
			}
			if len(fields) != 2 || fields[1] != "string" {
				t.Fatalf("unexpected flag declaration %q", line)
			}
			got[fields[0]]++
		}
		if !maps.Equal(got, map[string]int{"-dir": 1, "-tags": 1, "-tags-dir": 1}) {
			t.Fatal(stderr.String())
		}
	})
}

func TestSummaryWrite(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a.scenarios", simple)
	out, err := os.CreateTemp(t.TempDir(), "summary")
	if err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	if err := checkProfile(out, "default", dir, "", makeSample().tests); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("expected closed file error, got %v", err)
	}
}

func TestCommand(t *testing.T) {
	binary := buildCommand(t)
	args := []string{"-tags", "integration", "-tags-dir", "tests/tag"}

	setup := func(t *testing.T) string {
		t.Helper()
		dir := t.TempDir()
		writeFile(t, dir, "go.mod", "module example\n\ngo 1.23.0\n")
		writeFile(t, dir, "a_test.go", `package example
import ("testing";"fmt")
func init(){fmt.Println("TestGhost");panic("must never run")}

func TestMain(m *testing.M){}

func TestA(*testing.T){}
`)
		writeFile(t, dir, "b_test.go", `//go:build integration

package example_test
import . "testing"
func TestB(*T){}
`)
		writeFile(t, dir, "sub/a_test.go", `package sub
import "testing"
func TestMain(*testing.M){}`)
		writeFile(t, dir, "tests/a.scenarios", simple)
		writeFile(t, dir, "tests/tag/b.scenarios", strings.Replace(simple, "TestA", "TestB", 1))
		writeFile(t, dir, "tests/sub/go.mod", "module nested\n")
		writeFile(t, dir, "tests/sub/invalid.scenarios", "broken")

		return dir
	}
	invoke := func(t *testing.T, dir string, args ...string) (string, int) {
		t.Helper()
		cmd := exec.Command(binary, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GOWORK="+filepath.Join(dir, "missing.work"), "GOFLAGS=-tags=integration")
		out, err := cmd.CombinedOutput()
		if err != nil && cmd.ProcessState == nil {
			t.Fatal(err)
		}

		return string(out), cmd.ProcessState.ExitCode()
	}

	t.Run("README quick start and build tags", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, dir, "go.mod", "module example.com/calculator\n\ngo 1.23.0\n")
		writeFile(t, dir, "calculator_test.go", `package calculator

import "testing"

func TestAddition(t *testing.T) {
	if got := 2 + 3; got != 5 {
		t.Fatalf("got %d, want 5", got)
	}
}
`)
		writeFile(t, dir, "tests/calculator.scenarios", `Feature: Addition

  # TestAddition
  Scenario: Add two positive numbers
    Given the numbers 2 and 3
    When they are added
    Then the result is 5
`)
		const summary = "default: checked 1 files, 1 scenarios, 1 tests\n"

		if out, code := invoke(t, dir); code != 0 || out != summary {
			t.Fatal(code, out)
		}

		writeFile(t, dir, "integration_test.go", `//go:build integration

package calculator_test

import "testing"

func TestSum(t *testing.T) {
	if got := 4 + 5; got != 9 {
		t.Fatalf("got %d, want 9", got)
	}
}
`)
		writeFile(t, dir, "tests/integration/sum.scenarios", `Feature: Sum

  # TestSum
  Scenario: Add four and five
    Given the numbers 4 and 5
    When they are added
    Then the result is 9
`)
		out, code := invoke(t, dir)
		want := filepath.Join("tests", "integration", "sum.scenarios") + `:3: unknown test "TestSum"` + "\n"
		if code != 1 || out != want {
			t.Fatal(code, out)
		}

		out, code = invoke(t, dir, "-tags", "integration", "-tags-dir", "tests/integration")
		if code != 0 || out != summary+"integration: checked 1 files, 1 scenarios, 1 tests\n" {
			t.Fatal(code, out)
		}
	})

	t.Run("discovery", func(t *testing.T) {
		out, code := invoke(t, setup(t), args...)
		const want = "default: checked 1 files, 1 scenarios, 1 tests\n" +
			"integration: checked 1 files, 1 scenarios, 1 tests\n"
		if code != 0 || out != want {
			t.Fatal(code, out)
		}
	})

	t.Run("invalid directories", func(t *testing.T) {
		dir := setup(t)
		for _, path := range []string{"tests/sub", "tests/../tests", "tests/tag/b.scenarios"} {
			if out, code := invoke(t, dir, "-dir", path); code != 2 {
				t.Error(path, code, out)
			}
		}
	})

	t.Run("nested module", func(t *testing.T) {
		dir := setup(t)
		if out, code := invoke(t, dir, "-tags", "integration", "-tags-dir", "tests/sub"); code != 2 {
			t.Fatal(code, out)
		}
		writeFile(t, dir, "tests/sub/tag/skip.scenarios", simple)
		out, code := invoke(t, dir, "-tags", "integration", "-tags-dir", "tests/sub/tag")
		if code != 2 || !strings.Contains(out, "nested module") {
			t.Fatal(code, out)
		}
	})

	t.Run("duplicate test main", func(t *testing.T) {
		dir := setup(t)
		writeFile(t, dir, "hooks_test.go", `//go:build integration

package example_test
import "testing"
func TestMain(*testing.M){}`)
		out, code := invoke(t, dir, args...)
		if code != 1 || !strings.Contains(out, "default: checked") ||
			!strings.Contains(out, "multiple definitions of TestMain") || !strings.Contains(out, "hooks_test.go:5") {
			t.Fatal(code, out)
		}
	})

	t.Run("escaped path", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Windows does not support newlines in file names")
		}
		dir := setup(t)
		writeFile(t, dir, "tests/bad\nname.scenarios", "broken")
		out, code := invoke(t, dir, args...)
		if code != 1 || !strings.Contains(out, "bad\\nname.scenarios") || strings.Contains(out, "bad\nname") {
			t.Fatal(code, out)
		}
	})

	t.Run("invalid default profile", func(t *testing.T) {
		dir := setup(t)
		writeFile(t, dir, "tests/a.scenarios", strings.Replace(simple, "TestA", "TestGhost", 1))
		out, code := invoke(t, dir, args...)
		if code != 1 || !strings.Contains(out, "unknown test") || strings.Contains(out, "missing scenarios") ||
			!strings.Contains(out, "integration: checked") {
			t.Fatal(code, out)
		}
	})

	t.Run("invalid tagged profile", func(t *testing.T) {
		dir := setup(t)
		writeFile(t, dir, "tests/tag/b.scenarios", strings.Replace(simple, "TestA", "TestGhost", 1))
		out, code := invoke(t, dir, args...)
		want := "default: checked 1 files, 1 scenarios, 1 tests\n" +
			filepath.Join("tests", "tag", "b.scenarios") + ":2: unknown test \"TestGhost\"\n"
		if code != 1 || out != want {
			t.Fatal(code, out)
		}
	})

	t.Run("both profiles invalid", func(t *testing.T) {
		dir := setup(t)
		writeFile(t, dir, "tests/a.scenarios", strings.Replace(simple, "TestA", "TestMissing", 1))
		writeFile(t, dir, "tests/tag/b.scenarios", strings.Replace(simple, "TestA", "TestGhost", 1))
		out, code := invoke(t, dir, args...)
		want := filepath.Join("tests", "a.scenarios") + ":2: unknown test \"TestMissing\"\n" +
			filepath.Join("tests", "tag", "b.scenarios") + ":2: unknown test \"TestGhost\"\n"
		if code != 1 || out != want {
			t.Fatal(code, out)
		}
	})

	t.Run("missing coverage", func(t *testing.T) {
		dir := setup(t)
		writeFile(t, dir, "extra_test.go", `package example
import "testing"
func TestOther(*testing.T){}`)
		out, code := invoke(t, dir, args...)
		if code != 1 || !strings.Contains(out, "missing scenarios for 1 of 2 tests") ||
			!strings.Contains(out, ".::TestOther") {
			t.Fatal(code, out)
		}
	})
}

func TestEnvironment(t *testing.T) {
	binary := buildCommand(t)
	dir := t.TempDir()
	writeFile(t, dir, "go.mod", "module example\ngo 1.23.0\n")
	source := writeFile(t, dir, "a_test.go", "package a\nfunc TestA(*T){}")
	writeFile(t, dir, "b_test.go", "//go:build race || integration\n\npackage a\nfunc TestB(*T){}")
	writeFile(t, dir, "tests/a.scenarios", simple)
	env := writeFile(t, dir, "env", "GOFLAGS=-overlay=missing.json\n")
	replacement := writeFile(t, dir, "replacement", "package a\nfunc TestGhost(*T){}")
	overlay, err := json.Marshal(map[string]map[string]string{
		"Replace": {source: replacement, filepath.Join(dir, "virtual_test.go"): replacement},
	})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, "overlay.json", string(overlay))
	writeFile(t, dir, "other.mod", "module other\ngo 1.23.0\n")
	environment := slices.DeleteFunc(os.Environ(), func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")

		return strings.EqualFold(key, "GOFLAGS")
	})
	invoke := func(flags ...string) (string, error) {
		cmd := exec.Command(binary)
		cmd.Dir = dir
		cmd.Env = append(environment, "GOENV="+env, "GOWORK="+filepath.Join(dir, "absent.work"))
		cmd.Env = append(cmd.Env, flags...)
		out, err := cmd.CombinedOutput()

		return string(out), err
	}
	const want = "default: checked 1 files, 1 scenarios, 1 tests\n"
	if out, err := invoke(); err != nil || out != want {
		t.Errorf("absent GOFLAGS: %v %s", err, out)
	}
	flags := []string{
		"", "-tags=integration", "-race", "-overlay=overlay.json", "-overlay=missing.json",
		"-modfile=missing.mod", "-deps -test", "-find", "-json",
	}
	for _, flag := range flags {
		if out, err := invoke("GOFLAGS=" + flag); err != nil || out != want {
			t.Errorf("%q: %v %s", flag, err, out)
		}
	}
	writeFile(t, dir, "bad.go", "package b")
	if out, err := invoke("GOFLAGS=-e"); err == nil || !strings.Contains(out, "go list") {
		t.Fatal(err, out)
	}
	writeFile(t, dir, "bad.go", "package a")
	writeFile(t, dir, "go.mod", "invalid")
	if out, err := invoke("GOFLAGS=-modfile=other.mod"); err == nil || !strings.Contains(out, "go list") {
		t.Fatal(err, out)
	}
}

func TestNoScenarioFiles(t *testing.T) {
	tests := []struct {
		name, file string
		isNested   bool
	}{
		{name: "empty directory"},
		{name: "other extension", file: "readme.txt"},
		{name: "nested module", file: "sub/a.scenarios", isNested: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if tt.file != "" {
				writeFile(t, dir, tt.file, simple)
			}
			if tt.isNested {
				writeFile(t, dir, "sub/go.mod", "module nested\n")
			}
			var out bytes.Buffer

			err := checkProfile(&out, "default", dir, "", makeSample().tests)
			if err == nil || err.Error() != display(dir)+": no scenario files" || out.Len() != 0 {
				t.Fatal(err, out.String())
			}
		})
	}
}

func TestMultiFiles(t *testing.T) {
	dir := t.TempDir()
	first := writeFile(t, dir, "a.scenarios", "Feature: x\n# TestUnknown\nScenario: x\nGiven x\nThen z")
	writeFile(t, dir, "b.scenarios", simple)
	last := writeFile(t, dir, "nested/z.scenarios", "\x00")
	var out bytes.Buffer

	err := checkProfile(&out, "default", dir, "", makeSample().tests)
	want := display(first) + ":2: unknown test \"TestUnknown\"\n" +
		display(first) + ":5: expected When before Then\n" +
		display(last) + ":1: NUL byte"
	if err == nil || err.Error() != want || out.Len() != 0 {
		t.Fatal(err, out.String())
	}
}

func TestReadFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Chmod cannot revoke read access on Windows")
	}
	dir := t.TempDir()
	first := writeFile(t, dir, "a.scenarios", "\x00")
	blocked := writeFile(t, dir, "b.scenarios", simple)
	last := writeFile(t, dir, "c.scenarios", "\xff")
	if err := os.Chmod(blocked, 0000); err != nil {
		t.Fatal(err)
	}
	_, readErr := os.ReadFile(blocked)
	if readErr == nil {
		t.Skip("process can read files without read permissions")
	}
	if !errors.Is(readErr, fs.ErrPermission) {
		t.Fatal(readErr)
	}
	var out bytes.Buffer

	err := checkProfile(&out, "default", dir, "", makeSample().tests)
	want := display(first) + ":1: NUL byte\n" + readErr.Error() + "\n" + display(last) + ":1: invalid UTF-8"
	if !errors.Is(err, fs.ErrPermission) || err.Error() != want || out.Len() != 0 {
		t.Fatal(err, out.String())
	}
}

func TestWalkFailure(t *testing.T) {
	dir := t.TempDir()
	first := writeFile(t, dir, "a.scenarios", "\x00")
	writeFile(t, dir, "b.scenarios/child", simple)
	writeFile(t, dir, "c.scenarios", "\xff")
	var out bytes.Buffer

	err := checkProfile(&out, "default", dir, "", makeSample().tests)
	want := display(first) + ":1: NUL byte\n" + display(filepath.Join(dir, "b.scenarios")) + ": expected regular file"
	if err == nil || err.Error() != want || out.Len() != 0 {
		t.Fatal(err, out.String())
	}
}

func TestSymlink(t *testing.T) {
	target := t.TempDir()
	tests := []struct{ name, target string }{
		{name: "regular file", target: writeFile(t, target, "valid", simple)},
		{name: "directory", target: target},
		{name: "missing target", target: filepath.Join(target, "missing")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, dir, "default.scenarios", simple)
			makeSymlink(t, tt.target, filepath.Join(dir, "link.scenarios"))
			var out bytes.Buffer

			err := checkProfile(&out, "default", dir, "", makeSample().tests)
			if err == nil || !strings.Contains(err.Error(), "link.scenarios: expected regular file") {
				t.Fatal(err)
			}
		})
	}
}

func TestLinkedInputs(t *testing.T) {
	tests := []struct {
		name      string
		target    string
		isAllowed bool
	}{
		{name: "regular file", target: "ok.scenarios", isAllowed: true},
		{name: "directory", target: "."},
		{name: "missing target", target: "missing"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, dir, "ok.scenarios", simple)
			makeSymlink(t, filepath.Join(dir, tt.target), filepath.Join(dir, "other"))
			var out bytes.Buffer

			if err := checkProfile(&out, "base", dir, "", makeSample().tests); (err == nil) != tt.isAllowed {
				t.Fatal(tt.target, err)
			}
		})
	}

	t.Run("linked test file", func(t *testing.T) {
		dir := t.TempDir()
		link := filepath.Join(dir, "linked_test.go")
		makeSymlink(t, writeFile(t, dir, "real.go", "package example"), link)
		if err := make(catalog).addFile(".", link, &location{}); err == nil {
			t.Fatal("accepted linked test")
		}
	})
}

func TestModuleBoundary(t *testing.T) {
	t.Run("root link", func(t *testing.T) {
		dir := t.TempDir()
		path := writeFile(t, dir, "real.mod", "module example\ngo 1.23.0\n")
		makeSymlink(t, path, filepath.Join(dir, "go.mod"))
		writeFile(t, dir, "tests/a.scenarios", simple)
		cmd := exec.Command(buildCommand(t))
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1 ||
			!bytes.Contains(out, []byte("non-regular go.mod")) {
			t.Fatal(err, string(out))
		}
	})
	t.Run("nested", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, dir, "root.scenarios", simple)
		writeFile(t, dir, "sub.scenarios/go.mod", "invalid")
		writeFile(t, dir, "sub.scenarios/bad.scenarios", "broken")
		var out bytes.Buffer

		err := checkProfile(&out, "base", dir, "", makeSample().tests)
		if err != nil || !strings.Contains(out.String(), "checked 1 files") {
			t.Fatal(err, out.String())
		}
	})

	t.Run("missing marker", func(t *testing.T) {
		if isRoot, err := isModuleRoot(t.TempDir()); isRoot || err != nil {
			t.Fatal(isRoot, err)
		}
	})
	t.Run("directory marker", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "go.mod"), 0700); err != nil {
			t.Fatal(err)
		}
		if _, err := isModuleRoot(dir); err == nil {
			t.Fatal("accepted directory")
		}
	})
	t.Run("linked marker", func(t *testing.T) {
		dir := t.TempDir()
		makeSymlink(t, writeFile(t, dir, "real", "module a"), filepath.Join(dir, "go.mod"))
		if _, err := isModuleRoot(dir); err == nil {
			t.Fatal("accepted symlink")
		}
	})
}

func TestTagsDir(t *testing.T) {
	t.Run("nested profile", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, dir, "a.scenarios", simple)
		writeFile(t, dir, "deep/tag.scenarios/b.scenarios", "invalid")
		var out bytes.Buffer

		err := checkProfile(
			&out, "base", dir, filepath.Join(dir, "deep", "tag.scenarios"), makeSample().tests,
		)
		if err != nil {
			t.Fatal(err)
		}
	})

	if _, err := os.Stat("TESTS/parser"); err == nil {
		alt := options{dir: "tests", tags: "integration", tagsDir: "TESTS/parser"}
		if err := alt.validate(); err != nil {
			t.Fatal(err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	opts := options{dir: "./tests", tags: "integration", tagsDir: "./tests/parser"}
	if err := opts.validate(); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	writeFile(t, dir, "default.scenarios", simple)
	writeFile(t, dir, "tag/bad.scenarios", "invalid")
	skip := filepath.Join(dir, "TAG")
	if _, err := os.Stat(skip); err == nil {
		var out bytes.Buffer

		if err := checkProfile(&out, "base", dir, skip, makeSample().tests); err != nil {
			t.Fatal(err)
		}

		return
	} else if !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}

	writeFile(t, dir, "TAG/other.scenarios", "invalid")
	tests := []struct{ skip, want, exclude string }{
		{skip: "TAG", want: "bad.scenarios", exclude: "other.scenarios"},
		{skip: "tag", want: "other.scenarios", exclude: "bad.scenarios"},
	}
	for _, tt := range tests {
		var out bytes.Buffer

		err := checkProfile(&out, "base", dir, filepath.Join(dir, tt.skip), makeSample().tests)
		if err == nil || !strings.Contains(err.Error(), tt.want) || strings.Contains(err.Error(), tt.exclude) {
			t.Error(tt.skip, err)
		}
	}
}

func TestScenarioFileType(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "root.scenarios")
	writeFile(t, dir, "valid.scenarios", simple)
	writeFile(t, dir, "ignored.SCENARIOS", "broken")
	var out bytes.Buffer

	err := checkProfile(&out, "base\nlabel", dir, "", makeSample().tests)
	if err != nil || !strings.HasPrefix(out.String(), "\"base\\nlabel\": checked 1 files") {
		t.Fatal(err, out.String())
	}
	writeFile(t, dir, "child.scenarios/valid.scenarios", simple)
	err = checkProfile(&out, "base", dir, "", makeSample().tests)
	if err == nil || !strings.Contains(err.Error(), "child.scenarios: expected regular file") {
		t.Fatal(err)
	}
}

func TestDisplay(t *testing.T) {
	tests := []struct{ input, want string }{
		{input: "", want: ""},
		{input: "a b", want: "a b"},
		{input: "файл", want: "файл"},
		{input: "�", want: "�"},
		{input: "\x60", want: "\x60"},
		{input: "\n", want: "\"\\n\""},
		{input: "\r", want: "\"\\r\""},
		{input: "\t", want: "\"\\t\""},
		{input: "\x1b", want: "\"\\x1b\""},
		{input: "\xff", want: "\"\\xff\""},
		{input: "\xe2\x82", want: "\"\\xe2\\x82\""},
		{input: "\u200b", want: "\"\\u200b\""},
		{input: "\u202e", want: "\"\\u202e\""},
		{input: "\u00a0", want: "\"\\u00a0\""},
	}
	for _, tt := range tests {
		if got := display(tt.input); got != tt.want {
			t.Errorf("%q: got %q, want %q", tt.input, got, tt.want)
		}
	}
}

func buildCommand(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	binary := filepath.Join(dir, "scenarios.exe")
	if out, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}

	return binary
}

func writeFile(t *testing.T, dir, name, data string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}

	return path
}

func makeSymlink(t *testing.T, target, path string) {
	t.Helper()

	const windowsPrivilegeNotHeld syscall.Errno = 1314

	if err := os.Symlink(target, path); err != nil {
		if errors.Is(err, errors.ErrUnsupported) ||
			runtime.GOOS == "windows" && errors.Is(err, windowsPrivilegeNotHeld) {
			t.Skip(err)
		}
		t.Fatal(err)
	}
}
