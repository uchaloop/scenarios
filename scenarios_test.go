package main

import (
	"errors"
	"maps"
	"strings"
	"testing"
	"unicode/utf8"
)

const (
	simple  = "Feature: Read\n# TestA\nScenario: Read\nGiven start\nWhen read\nThen done\n"
	outline = `Feature: Read
# TestA
Scenario Outline: read <key>
Given <key>
When read
Then <new value>
Examples:
| new value | key |
| | a |
`
)

func TestEncoding(t *testing.T) {
	for _, value := range []string{"данные", "�", "\u200b"} {
		data := simple + "And " + value
		for _, input := range []string{data, strings.ReplaceAll(data, "\n", "\r\n")} {
			p := makeSample()
			if err := p.parse("file", input); err != nil || p.count != 1 || !maps.Equal(p.covered, map[testID]struct{}{{pkg: ".", name: "TestA"}: {}}) {
				t.Fatalf("%q: %v %d %v", input, err, p.count, p.covered)
			}
		}
	}
	tests := []struct{ data, want string }{
		{data: "\x00" + simple, want: "1: NUL byte"},
		{data: strings.Replace(simple, "Read", "R\x00ead", 1), want: "1: NUL byte"},
		{data: strings.Replace(simple, "TestA", "TestA\x00", 1), want: "2: NUL byte"},
		{data: strings.Replace(simple, "done", "\x00", 1), want: "6: NUL byte"},
		{data: strings.Replace(outline, "| a |", "| \x00 |", 1), want: "9: NUL byte"},
		{data: simple + "\x00", want: "7: NUL byte"},
		{data: simple + "\x00\xff", want: "7: NUL byte"},
		{data: simple + "\xff\x00", want: "7: invalid UTF-8"},
		{data: simple + "\xe2\x82\x00", want: "7: invalid UTF-8"},
		{data: simple + "\xff\n\x00", want: "7: invalid UTF-8"},
		{data: simple + "\x00\n\xff", want: "7: NUL byte"},
		{data: simple + strings.TrimPrefix(simple, "Feature: Read\n") + "\xe2", want: "12: invalid UTF-8"},
	}
	for _, tt := range tests {
		for _, data := range []string{tt.data, strings.ReplaceAll(tt.data, "\n", "\r\n")} {
			p := makeSample()
			err := p.parse("a\nb", data)
			if err == nil || err.Error() != "\"a\\nb\":"+tt.want || p.count != 0 || len(p.covered) != 0 {
				t.Errorf("%q: %v, want %s, coverage %v", data, err, tt.want, p.covered)
			}
		}
	}
}

func TestSteps(t *testing.T) {
	tests := []string{
		simple,
		strings.ReplaceAll(simple, "\n", "\r\n"),
		simple + "And saved\nWhen repeated\nThen done",
		outline,
		strings.Replace(outline, "When read", "And x < 10 and x <> 2\nWhen <key> >= <new value>", 1),
	}
	for _, tt := range tests {
		p := makeSample()
		if err := p.parse("a", tt); err != nil || len(p.covered) != 1 || p.count != 1 {
			t.Fatalf("%q: %v, %+v", tt, err, p)
		}
	}
}

func TestInvalidFile(t *testing.T) {
	tests := []struct{ data, want string }{
		{data: "", want: "missing Feature"},
		{data: simple + "\xff", want: "invalid UTF-8"},
		{data: "Feature: x\n" + simple, want: "invalid Feature"},
		{data: simple + "# Note: text", want: "unknown test"},
		{data: simple + "# TestA", want: "dangling"},
		{data: strings.Replace(simple, "# TestA\n", "", 1), want: "missing reference"},
		{data: strings.Replace(simple, "# TestA", "# TestA\n# TestA", 1), want: "unattached"},
		{data: strings.Replace(simple, "Given", "And", 1), want: "expected Given"},
		{data: simple + "Given again", want: "unexpected Given"},
		{data: simple + "When retry", want: "incomplete"},
		{data: simple + "And <key>", want: "outside Outline"},
		{data: simple + "And x < > y", want: "operand"},
		{data: simple + "And x<10", want: "placeholder"},
		{data: strings.Replace(outline, "<key>", "< key>", 1), want: "angle bracket"},
		{data: strings.Replace(outline, "new value | key", "key | key", 1), want: "duplicate column"},
		{data: strings.Replace(outline, "new value | key", "key", 1), want: "missing columns"},
		{data: strings.Replace(outline, "| | a |", "", 1), want: "missing Examples data"},
		{data: outline + "| 1 |", want: "expected 2 columns"},
		{data: outline + "Examples:", want: "table row"},
	}
	for _, tt := range tests {
		err := makeSample().parse("file", tt.data)
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("expected %q for %q, got %v", tt.want, tt.data, err)
		}
	}
}

func TestReferences(t *testing.T) {
	unicode := makeProfile(catalog{{pkg: ".", name: "TestЯ"}: {}})
	if err := unicode.parse("a", strings.Replace(simple, "TestA", "TestЯ", 1)); err != nil || unicode.count != 1 {
		t.Fatal(err)
	}
	tests := catalog{
		{pkg: ".", name: "TestA"}:   {file: "a"},
		{pkg: "job", name: "TestA"}: {file: "b"},
		{pkg: "job", name: "TestB"}: {file: "c"},
	}
	p := makeProfile(tests)
	data := strings.Replace(simple, "# TestA", "# Package: .\n# TestA, job::TestA, job::TestB", 1)
	if err := p.parse("a", data); err != nil || len(p.covered) != 3 {
		t.Fatalf("%v, %v", err, p.covered)
	}
	for _, ref := range []string{"TestA", "./job::TestA", "::TestB", "TestB/sub", "TestB, job::TestB",
		"TestB,", "TestB,,", "bad::TestB"} {
		if err := makeProfile(tests).parse("b", strings.Replace(simple, "TestA", ref, 1)); err == nil {
			t.Errorf("accepted %q", ref)
		}
	}
	if err := p.parse("c", strings.Replace(data, "TestA, job::TestA, job::TestB", "TestB", 1)); err == nil {
		t.Fatal("ignored package scope")
	}
}

func TestDiagnostics(t *testing.T) {
	data := strings.Replace(simple, "TestA", "TestMissing", 1) + "# TestA\nScenario: second\nGiven ok\nThen broken"
	err := makeSample().parse("file", data)
	if err == nil || err.Error() != "file:2: unknown test \"TestMissing\"\nfile:10: expected When before Then" {
		t.Fatal(err)
	}
	data = strings.Replace(simple, "TestA", "TestA/sub\rvalue, Test\x1bMissing", 1)
	err = makeSample().parse("a\nb", data)
	want := "\"a\\nb\":2: unsupported subtest \"TestA/sub\\rvalue\"\n\"a\\nb\":2: unknown test \"Test\\x1bMissing\""
	if err == nil || err.Error() != want {
		t.Fatal(err)
	}
	group, isOK := err.(interface{ Unwrap() []error })
	if !isOK || len(group.Unwrap()) != 2 {
		t.Fatal(err)
	}
	for _, issue := range group.Unwrap() {
		if errors.Unwrap(issue) == nil {
			t.Fatal(issue)
		}
	}
	data = strings.Replace(simple, "# TestA", "# Package: a\x1b[31m\n# TestA", 1)
	if err := makeSample().parse("файл", data); err == nil || err.Error() != "файл:2: invalid Package \"a\\x1b[31m\"" {
		t.Fatal(err)
	}
}

func TestReferenceRemoval(t *testing.T) {
	tests := catalog{{pkg: ".", name: "TestA"}: {file: "a"}, {pkg: ".", name: "TestB"}: {file: "b"}}
	data := strings.Replace(simple, "# TestA", "# TestA, TestB", 1) + `# TestB
Scenario: Repeat
Given x
When y
Then z`
	for _, name := range []string{"TestA", "TestB"} {
		p := makeProfile(tests)
		if err := p.parse("file", strings.Replace(data, "TestA, TestB", name, 1)); err != nil {
			t.Fatal(err)
		}
		if _, isCovered := p.covered[testID{pkg: ".", name: "TestA"}]; isCovered != (name == "TestA") {
			t.Fatal(p.covered)
		}
		if _, isCovered := p.covered[testID{pkg: ".", name: "TestB"}]; !isCovered {
			t.Fatal(p.covered)
		}
	}
}

func TestReferenceState(t *testing.T) {
	invalid := strings.Replace(simple, "# TestA", "# Package: missing\n# TestЯ, TestUnknown, .::TestA,,", 1)
	after := makeSample()
	err := after.parse("x", invalid)
	if err == nil || strings.Count(err.Error(), "unknown test \"\"") != 2 || len(after.covered) != 0 {
		t.Fatal(err)
	}
	if err := after.parse("next", simple); err != nil || after.count != 1 {
		t.Fatal(err)
	}
	body := strings.TrimPrefix(simple, "Feature: Read\n")
	for _, prefix := range []string{"# TestA\n", "# TestA, TestMissing\n", "#TestA\n"} {
		p := makeSample()
		err := p.parse("a", "Feature: x\n"+prefix+body)
		if err == nil || p.count != 1 ||
			!strings.Contains(err.Error(), "unattached") || strings.Contains(err.Error(), "duplicate") {
			t.Fatal(err, p.count)
		}
	}
	p := makeSample()
	if err := p.parse("a", simple+body); err != nil || p.count != 2 {
		t.Fatal(err, p.count)
	}
	if err := p.parse("b", simple); err != nil || p.count != 3 {
		t.Fatal(err, p.count)
	}
	err = p.parse("c", simple+strings.TrimPrefix(body, "# TestA\n"))
	if err == nil || p.count != 4 ||
		!strings.Contains(err.Error(), "missing reference") {
		t.Fatal(err, p.count)
	}
}

func TestCoverage(t *testing.T) {
	a := testID{pkg: ".", name: "TestA"}
	b := testID{pkg: ".", name: "TestB"}
	tests := catalog{a: {}, b: {}}
	previous := makeProfile(tests)
	if err := previous.parse("first", simple); err != nil {
		t.Fatal(err)
	}
	damaged := strings.Replace(simple, "TestA", "TestB", 1) + "\x00"
	if err := previous.parse("second", damaged); err == nil || previous.count != 1 || len(previous.covered) != 1 {
		t.Fatal(err, previous.covered)
	}
	if _, isCovered := previous.covered[a]; !isCovered {
		t.Fatal(previous.covered)
	}
	for _, bad := range []string{"TestA, Missing", "Missing, TestA", "TestA,", "TestA, .::TestA",
		"TestA\n# Package: .", "TestA\n#bad"} {
		p := makeProfile(tests)
		err := p.parse("a", strings.Replace(simple, "TestA", bad, 1))
		if err == nil || len(p.covered) != 0 || p.count != 0 {
			t.Fatal(bad, err, p.covered)
		}
	}
	p := makeProfile(tests)
	err := p.parse("bad", strings.Replace(simple, "Then done", "", 1))
	if err == nil || len(p.covered) != 0 || p.count != 0 {
		t.Fatal(err, p.covered)
	}
	err = p.parse("both", strings.Replace(simple, "TestA", "TestA, TestB", 1))
	if err != nil || len(p.covered) != 2 || p.count != 1 {
		t.Fatal(err, p.covered)
	}
	err = p.parse("again", simple+"# TestA, Missing\nScenario: next\nGiven a\nWhen b\nThen c")
	if err == nil || len(p.covered) != 2 || p.count != 2 {
		t.Fatal(err, p.covered)
	}
}

func TestInvalidScope(t *testing.T) {
	p := makeSample()
	data := strings.Replace(simple, "# TestA",
		"# Package: missing\n# TestUnknown, TestЯ, .::TestOther, .::TestA, .::TestA, TestA/sub,", 1)
	err := p.parse("file", data)
	if err == nil || len(p.covered) != 0 || p.count != 0 {
		t.Fatal(err)
	}
	want := `file:2: invalid Package missing
file:3: unknown test ".::TestOther"
file:3: duplicate reference .::TestA
file:3: unsupported subtest TestA/sub
file:3: unknown test ""`
	if err.Error() != want {
		t.Fatal(err)
	}
}

func TestPlaceholders(t *testing.T) {
	for _, op := range []string{"<", ">", "<=", ">=", "<>"} {
		tests := []struct {
			text string
			want map[string]struct{}
		}{
			{text: "<name> " + op + " <value>", want: map[string]struct{}{"name": {}, "value": {}}},
			{text: "<name> " + op + " 10", want: map[string]struct{}{"name": {}}},
			{text: "10 " + op + " <value>", want: map[string]struct{}{"value": {}}},
			{text: "10 " + op + " 20", want: map[string]struct{}{}},
			{text: "<name> " + op + " <name>", want: map[string]struct{}{"name": {}}},
		}
		for _, tt := range tests {
			names := make(map[string]struct{})
			if err := collectPlaceholders(tt.text, names); err != nil {
				t.Errorf("%q: %v", tt.text, err)

				continue
			}
			if !maps.Equal(names, tt.want) {
				t.Errorf("%q: got %v, want %v", tt.text, names, tt.want)
			}
		}
	}
}

func TestExamples(t *testing.T) {
	names := map[string]struct{}{"key": {}, "a\rb": {}}
	err := checkExamples([]string{"| key |"}, 1, names)
	if err == nil || err.Error() != `2: missing columns: "a\rb"` {
		t.Fatal(err)
	}

	tests := []struct{ header, row, want string }{
		{header: "| Key |", row: "| a |", want: `2: unknown or duplicate column "Key"`},
		{header: "| key | key |", row: "| a | b |", want: `2: unknown or duplicate column "key"`},
		{header: "| other |", row: "| a |", want: `2: unknown or duplicate column "other"`},
		{header: "| |", row: "| a |", want: `2: unknown or duplicate column ""`},
	}
	for _, tt := range tests {
		err := checkExamples([]string{tt.header, tt.row}, 1, map[string]struct{}{"key": {}})
		if err == nil || err.Error() != tt.want {
			t.Errorf("%s: got %v, want %s", tt.header, err, tt.want)
		}
	}
	if err := checkExamples([]string{"| key |", "| |"}, 1, map[string]struct{}{"key": {}}); err != nil {
		t.Fatal(err)
	}
}

func FuzzFile(f *testing.F) {
	for _, data := range []string{"\x00", "\xff\x00", "\x00\xff", "\xe2\x82", "\uFFFD", simple + "\x00"} {
		f.Add(data)
	}
	for _, data := range []string{"", simple, outline, "\xff", strings.ReplaceAll(simple, "\n", "\r\n"),
		strings.Replace(simple, "TestA", "TestA, .::TestA,", 1),
		strings.Replace(simple, "TestA", "Package: wrong\n# .::TestA", 1), simple + "# TestA\n# TestA"} {
		f.Add(data)
	}
	f.Fuzz(func(t *testing.T, data string) {
		a, b := makeSample(), makeSample()
		first, second := a.parse("a", data), b.parse("a", data)
		if a.count != b.count || !maps.Equal(a.covered, b.covered) || (first == nil) != (second == nil) ||
			first != nil && first.Error() != second.Error() {
			t.Fatal("unstable diagnostics")
		}
		if !utf8.ValidString(data) || strings.IndexByte(data, 0) >= 0 {
			if first == nil || a.count != 0 || len(a.covered) != 0 {
				t.Fatal("invalid encoding registered coverage")
			}
		}
		if first == nil && (a.count == 0 || len(a.covered) != 1) {
			t.Fatal("empty success")
		}
		if makeSample().parse("a", data+"\n# TestMissing") == nil {
			t.Fatal("accepted invalid suffix")
		}
	})
}

func FuzzScenario(f *testing.F) {
	f.Add("Given a\nWhen b\nThen c")
	f.Add("Given <x>\nWhen b\nThen c")
	f.Add("Given <<x>\nWhen b\nThen <y")
	f.Add("Given a\nWhen b\nThen 1 <= 2\nExamples:\n| x |")
	f.Fuzz(func(t *testing.T, steps string) {
		data := "Scenario: check\n" + steps
		if checkScenario(strings.Split(data+"\nWhen unfinished", "\n"), 1) == nil {
			t.Fatal("accepted incomplete steps")
		}
	})
}

func makeSample() *profile {
	return makeProfile(catalog{{pkg: ".", name: "TestA"}: {file: "a_test.go", line: 1}})
}
