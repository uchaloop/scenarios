# scenarios

**scenarios checks scenario files against top-level Go tests.** It validates steps and example tables, resolves references and reports tests without scenarios. It reads Go source without running package initializers or tests.

[Installation](#installation) · [Quick start](#quick-start) · [Format](#scenario-format) · [References](#test-references) · [Build tags](#build-tags) · [CLI](#command-line-options) · [Diagnostics](#errors-and-diagnostics) · [Limitations](#limitations)

## Installation

Use Go 1.23.0 or later. From the root of the scenarios source tree, build the command and add its directory to the current shell's search path.

```sh
GOWORK=off go build -o scenarios .
export PATH="$PWD:$PATH"
```

Keep the Go command on PATH. Run subsequent checks from the root of the module you want to check.

## Quick start

In an empty directory, create a module and a directory for its scenarios.

```sh
go mod init example.com/calculator
mkdir tests
```

Create `calculator_test.go`.

```go
package calculator

import "testing"

func TestAddition(t *testing.T) {
	if got := 2 + 3; got != 5 {
		t.Fatalf("got %d, want 5", got)
	}
}
```

Create `tests/calculator.scenarios`. The reference above the scenario names the Go test that covers it.

```gherkin
Feature: Addition

  # TestAddition
  Scenario: Add two positive numbers
    Given the numbers 2 and 3
    When they are added
    Then the result is 5
```

Run both checks from the directory containing `go.mod`.

```sh
go test ./...
scenarios
```

The CLI prints the following summary.

```text
default: checked 1 files, 1 scenarios, 1 tests
```

## How it works

1. The command runs `go list ./...` with `GOWORK=off` and `GOFLAGS=-mod=readonly`. This replaces inherited flags such as `-overlay`, `-modfile` and `-tags`. Native build constraints such as GOOS and GOARCH still apply.
2. It reads internal and external test declarations with `go/parser`. Each test has a module-relative package path and a name.
3. It walks the scenario directory, checks references and reports any discovered tests left uncovered. Run the command separately for each nested module.

## Scenario format

Use UTF-8 without NUL bytes and LF or CRLF line endings. Keywords and the `.scenarios` suffix are case-sensitive. The format supports the constructs below. Lines starting with `#` are reserved for references and package declarations.

### Steps

Start each file with one nonempty `Feature:` heading. Include at least one scenario. Put a test reference immediately before each `Scenario:` or `Scenario Outline:` heading and give it a title.

Start with one `Given`, then write one or more `When` and `Then` pairs. Use `And` to continue the preceding step. Each step needs text. Separate comparison operators such as `<`, `>=` and `<>` from their operands with spaces.

### Scenario outlines

This alternative to the quick start file describes two cases. If you use it, extend the Go test to exercise both cases.

```gherkin
Feature: Addition

  # TestAddition
  Scenario Outline: Add <left> and <right>
    Given the numbers <left> and <right>
    When they are added
    Then the result is <result>

    Examples:
      | left | right | result |
      | 2    | 3     | 5      |
      | 0    | 4     | 4      |
```

Use placeholders only in outline titles and steps. Finish with one `Examples:` table containing a header and at least one data row. Each placeholder must have exactly one matching column, with the same case. Column order is free. Names can contain internal spaces. Rows must have the same width as the header and may contain empty values.

An outline counts as one scenario. Rows do not generate subtests or supply arguments to Go.

## Test references

| Form | Meaning |
|---|---|
| `# TestAddition` | Unique test name in the current profile, or a name in the declared package |
| `# .::TestAddition` | Test in the module root |
| `# internal/math::TestAddition` | Test in a subpackage |
| `# TestAddition, TestSubtraction` | Two tests covering one scenario |
| `# Package: internal/math` | Scope for unqualified names in this file |

Place the optional package declaration once after `Feature:` and before the first reference. Use slash-separated paths relative to the module root. Qualify ambiguous names. A test can cover several scenarios. Repeating the same test in one list is an error, even with different spellings.

| Declaration | Requires a scenario |
|---|---|
| Top-level `TestAddition(*testing.T)` or `TestMain(*testing.T)` | Yes |
| Entry point `TestMain(*testing.M)` | No |
| Benchmarks, fuzz targets, examples and methods | No |
| Subtests created by `t.Run` | Reference the parent test only |

Internal and external tests in the same directory share a namespace. Duplicate test identifiers, multiple entry points in one package and invalid test signatures detected during discovery fail the check.

## Build tags

Extend the quick start module with `integration_test.go`.

```go
//go:build integration

package calculator_test

import "testing"

func TestSum(t *testing.T) {
	if got := 4 + 5; got != 9 {
		t.Fatalf("got %d, want 9", got)
	}
}
```

Create `tests/integration/sum.scenarios` in a new `tests/integration` directory.

```gherkin
Feature: Sum

  # TestSum
  Scenario: Add four and five
    Given the numbers 4 and 5
    When they are added
    Then the result is 9
```

Run both profiles in one invocation.

```sh
go test -tags integration ./...
scenarios -tags integration -tags-dir tests/integration
```

```text
default: checked 1 files, 1 scenarios, 1 tests
integration: checked 1 files, 1 scenarios, 1 tests
```

Only an explicit `-tags-dir` excludes that subtree from the default profile. Running plain `scenarios` now reports an unknown `TestSum` reference.

The tagged build must add at least one test and retain all default tests in their original packages and source files. Line numbers may change. The tagged scenario directory covers only the new tests.

## Command-line options

| Option | Default | Purpose |
|---|---|---|
| `-dir` | `tests` | Scenario directory relative to the module root |
| `-tags` | Empty | Additional Go build tags |
| `-tags-dir` | Empty | Module-relative directory strictly inside `-dir` |
| `-h` | | Show help on stderr |

Supply both tag options together. Directory arguments must be local paths without `..` components or symlinks. Scenario files must be regular files. Nested modules are skipped.

## Errors and diagnostics

| Exit code | Meaning |
|---|---|
| 0 | All checks passed or help was requested |
| 1 | Discovery, file access, validation, coverage or summary output failed |
| 2 | Invalid arguments or directory selection |

Successful profiles print summaries to stdout. Diagnostics go to stderr. Check the exit code even when one profile prints a successful summary.

Within a profile, parse and file read errors accumulate in traversal order. Filesystem errors retain their native messages. A structural error such as a directory named `broken.scenarios` stops that walk and preserves earlier errors. Coverage diagnostics are suppressed for a failed walk or parse.

## Limitations

Discovery checks syntax without resolving types. A local type named `T` can match the shape of `*testing.T`. Run `go test ./...` to verify compilation and behavior. Review each scenario against the test assertions, including every example row. The CLI cannot determine whether a test proves the described result.

## Reference

[Contributing](CONTRIBUTING.md) · [CLI scenarios](tests/command/cli.scenarios) · [Discovery scenarios](tests/discovery/tests.scenarios) · [Parser scenarios](tests/parser/files.scenarios)
