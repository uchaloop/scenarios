# Contributing to scenarios

## Requirements

Use Go 1.23.0 or later. The CLI and its tests use the standard library. Keep `go` on PATH because integration tests build the command and run it in temporary modules.

## Local development

Work from the scenarios module root. Disable any parent workspace for standalone checks in this shell.

```sh
export GOWORK=off
go version
go run . -h
```

## Running checks

```sh
gofmt -l *.go
go vet ./...
go test ./...
go test -race ./...
go run .
```

Formatting should produce no file names. The last command checks the project's own scenarios. No installed copy of the CLI is required. Check changes on the minimum Go version and a current toolchain. Use a platform with race detector support for the race run.

## Scenario coverage

For each new top-level test, add a matching reference under [tests](tests). Update the relevant scenarios when behavior changes. Follow the [scenario format](README.md#scenario-format) and reference the parent test for subtests.

During review, compare the setup, actions and assertions with each referenced scenario. Check every example row. A successful reference check alone cannot establish that the assertions cover the stated behavior.

## Testing changes

Reproduce a bug with a focused test before fixing it. For command changes, build the binary and run it from a temporary Go module. Check exit codes, diagnostics and summaries. Keep the [README examples](README.md#quick-start) and `TestCommand` in sync. Run the README commands independently when changing the examples.

```sh
go test -run '^TestCommand$' -count=1 -v .
```

Filesystem behavior varies by platform. Exercise distinct directory names on case-sensitive filesystems and aliases on case-insensitive ones. Symlink creation can require privileges. The read failure test requires a process that cannot read files with mode 000. Windows permissions work differently. Skip only the affected check when the required capability is unavailable. Fail on unexpected setup errors.

For parser changes, run each fuzz target separately.

```sh
go test -run '^$' -fuzz '^FuzzFile$' -fuzztime=30s
go test -run '^$' -fuzz '^FuzzScenario$' -fuzztime=30s
```

## Benchmarks

```sh
go test -run '^$' -bench . -benchmem -count=5
```

Compare the same benchmark names on the same machine and Go version. Record the toolchain, inputs and allocation counts with the results.

## Submitting changes

Explain the behavior change and list the checks you ran. Include any platform-specific skips and update the user documentation for changes to the CLI or scenario format.
