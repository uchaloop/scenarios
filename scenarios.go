package main

import (
	"errors"
	"fmt"
	"go/token"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"
)

type profile struct {
	tests    catalog
	packages map[string]struct{}
	byName   map[string][]string
	covered  map[testID]struct{}
	count    int
}

func makeProfile(tests catalog) *profile {
	p := &profile{
		tests:    tests,
		packages: make(map[string]struct{}),
		byName:   make(map[string][]string),
		covered:  make(map[testID]struct{}),
	}
	for id := range tests {
		p.packages[id.pkg] = struct{}{}
		p.byName[id.name] = append(p.byName[id.name], id.pkg)
	}

	return p
}

func (p *profile) parse(path, data string) error {
	if err := validateEncoding(path, data); err != nil {
		return err
	}
	lines := strings.Split(data, "\n")
	var (
		errs           []error
		isFeatureSeen  bool
		isScenarioSeen bool
		scope          string
		isScopeInvalid bool
	)

	fail := func(i int, msg string) { errs = append(errs, fmt.Errorf("%s:%d: %s", display(path), i+1, msg)) }
	pending := -1
	refs := make(map[testID]struct{})
	readRefs := func(line string, index int) {
		clear(refs)
		if !strings.HasPrefix(line, "# ") {
			fail(index, "expected test reference")

			return
		}
		before := len(errs)
		rest := line[2:]
		for isMore := true; isMore; {
			var item string

			item, rest, isMore = strings.Cut(rest, ",")
			ref := strings.TrimSpace(item)
			if isScopeInvalid && token.IsIdentifier(ref) && isTest(ref) {
				continue
			}
			id, err := p.resolve(ref, scope)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s:%d: %w", display(path), index+1, err))
			} else if _, isDuplicate := refs[id]; isDuplicate {
				fail(index, "duplicate reference "+id.String())
			} else {
				refs[id] = struct{}{}
			}
		}
		if len(errs) != before {
			clear(refs)
		}
	}

	for i := 0; i < len(lines); {
		line := strings.TrimSpace(lines[i])
		index := i
		i++
		switch {
		case len(line) == 0:
			continue
		case strings.HasPrefix(line, "Feature:"):
			if isFeatureSeen || pending >= 0 || isScenarioSeen || len(strings.TrimSpace(line[len("Feature:"):])) == 0 {
				fail(index, "invalid Feature")
			}
			isFeatureSeen = true
		case strings.HasPrefix(line, "# Package:"):
			name := strings.TrimSpace(line[len("# Package:"):])
			if _, isKnown := p.packages[name]; !isKnown || !isFeatureSeen ||
				len(scope) != 0 || pending >= 0 || isScenarioSeen {
				fail(index, "invalid Package "+display(name))
				isScopeInvalid = true

				continue
			}
			scope = name
		case strings.HasPrefix(line, "#"):
			if pending >= 0 {
				fail(pending, "unattached reference")
			}
			pending = index
			readRefs(line, index)
		case isScenario(line):
			isScenarioSeen = true
			if pending < 0 {
				fail(index, "missing reference")
			}
			for i < len(lines) {
				next := strings.TrimSpace(lines[i])
				if strings.HasPrefix(next, "#") || strings.HasPrefix(next, "Feature:") || isScenario(next) {
					break
				}
				i++
			}
			if err := checkScenario(lines[index:i], index+1); err != nil {
				errs = append(errs, fmt.Errorf("%s:%w", display(path), err))
			} else if pending >= 0 && !isScopeInvalid && len(refs) > 0 {
				maps.Copy(p.covered, refs)
				p.count++
			}
			pending = -1
		default:
			fail(index, "unexpected line")
		}
	}
	if !isFeatureSeen {
		fail(0, "missing Feature")
	}
	if pending >= 0 && len(refs) > 0 {
		fail(pending, "dangling reference")
	}
	if !isScenarioSeen {
		fail(0, "no scenarios")
	}

	return errors.Join(errs...)
}

func (p *profile) resolve(ref, scope string) (testID, error) {
	pkg, name, isQualified := strings.Cut(ref, "::")
	if !isQualified {
		pkg, name = scope, ref
	}
	if strings.Contains(name, "/") {
		return testID{}, fmt.Errorf("unsupported subtest %s", display(ref))
	}
	if !isQualified && len(pkg) == 0 {
		matches := p.byName[name]
		if len(matches) > 1 {
			return testID{}, fmt.Errorf("ambiguous test %s", display(ref))
		}
		if len(matches) == 1 {
			pkg = matches[0]
		}
	}
	id := testID{pkg: pkg, name: name}
	if _, isKnown := p.tests[id]; !isKnown {
		return testID{}, fmt.Errorf("unknown test %q", ref)
	}

	return id, nil
}

func validateEncoding(path, data string) error {
	prefix, _, isNULPresent := strings.Cut(data, "\x00")
	if !utf8.ValidString(prefix) {
		line := 1
		for {
			part, rest, isMore := strings.Cut(prefix, "\n")
			if !utf8.ValidString(part) {
				return fmt.Errorf("%s:%d: invalid UTF-8", display(path), line)
			}
			if !isMore {
				break
			}
			prefix = rest
			line++
		}
	}
	if isNULPresent {
		return fmt.Errorf("%s:%d: NUL byte", display(path), 1+strings.Count(prefix, "\n"))
	}

	return nil
}

func isScenario(line string) bool {
	return strings.HasPrefix(line, "Scenario:") || strings.HasPrefix(line, "Scenario Outline:")
}

func checkScenario(lines []string, start int) error {
	kind, title, _ := strings.Cut(strings.TrimSpace(lines[0]), ":")
	if len(strings.TrimSpace(title)) == 0 {
		return fmt.Errorf("%d: missing scenario title", start)
	}

	var placeholders map[string]struct{}

	if kind == "Scenario Outline" {
		placeholders = make(map[string]struct{})
	}
	if err := collectPlaceholders(title, placeholders); err != nil {
		return fmt.Errorf("%d: %w", start, err)
	}
	var state string

	last := start
	for i, raw := range lines[1:] {
		line := strings.TrimSpace(raw)
		if len(line) == 0 {
			continue
		}

		n := start + i + 1
		if line == "Examples:" {
			if placeholders == nil || state != "Then" {
				return fmt.Errorf("%d: unexpected Examples", n)
			}

			return checkExamples(lines[i+2:], n, placeholders)
		}

		word, body, _ := strings.Cut(line, " ")
		if len(strings.TrimSpace(body)) == 0 {
			return fmt.Errorf("%d: expected step text", n)
		}

		switch word {
		case "Given":
			if len(state) != 0 {
				return fmt.Errorf("%d: unexpected Given after %s", n, state)
			}
		case "When":
			if state != "Given" && state != "Then" {
				return fmt.Errorf("%d: expected Given before When", n)
			}
		case "Then":
			if state != "When" {
				return fmt.Errorf("%d: expected When before Then", n)
			}
		case "And":
			if len(state) == 0 {
				return fmt.Errorf("%d: expected Given before And", n)
			}
		default:
			return fmt.Errorf("%d: unknown step %q", n, word)
		}

		if err := collectPlaceholders(body, placeholders); err != nil {
			return fmt.Errorf("%d: %w", n, err)
		}

		if word != "And" {
			state, last = word, n
		}
	}

	if state != "Then" {
		return fmt.Errorf("%d: incomplete scenario, expected Given, When and Then", last)
	}

	if placeholders != nil {
		return fmt.Errorf("%d: missing Examples", start)
	}

	return nil
}

func collectPlaceholders(text string, names map[string]struct{}) error {
	text = strings.TrimSpace(text)
	var operandStart int

	for start := 0; start < len(text); {
		if text[start] != '<' && text[start] != '>' {
			start++
			continue
		}
		end := start + 1
		if end < len(text) && (text[end] == '=' || text[start] == '<' && text[end] == '>') {
			end++
		}
		if start > 0 && text[start-1] == ' ' && end < len(text) && text[end] == ' ' {
			if len(strings.TrimSpace(text[operandStart:start])) == 0 || len(strings.TrimSpace(text[end:])) == 0 {
				return errors.New("missing operand")
			}
			operandStart = end
			start = end
			continue
		}
		if text[start] != '<' || end != start+1 {
			return errors.New("unexpected angle bracket")
		}
		closingOffset := strings.IndexByte(text[end:], '>')
		if closingOffset < 1 {
			return errors.New("invalid placeholder")
		}
		name := text[end : end+closingOffset]
		if strings.TrimSpace(name) != name || strings.Contains(name, "<") {
			return fmt.Errorf("invalid placeholder %q", name)
		}
		if names == nil {
			return errors.New("placeholder outside Outline")
		}
		names[name] = struct{}{}
		start = end + closingOffset + 1
	}

	return nil
}

func checkExamples(lines []string, start int, names map[string]struct{}) error {
	var width, rows int

	for i, raw := range lines {
		line := strings.TrimSpace(raw)
		if len(line) == 0 {
			continue
		}

		n := start + i + 1
		if len(line) < 2 || line[0] != '|' || line[len(line)-1] != '|' {
			return fmt.Errorf("%d: expected an Examples table row", n)
		}

		cells := strings.Split(line[1:len(line)-1], "|")
		if width != 0 {
			if len(cells) != width {
				return fmt.Errorf("%d: expected %d columns, got %d", n, width, len(cells))
			}

			rows++

			continue
		}

		width = len(cells)
		for _, cell := range cells {
			name := strings.TrimSpace(cell)
			if _, isKnown := names[name]; !isKnown {
				return fmt.Errorf("%d: unknown or duplicate column %q", n, name)
			}

			delete(names, name)
		}

		if len(names) != 0 {
			return fmt.Errorf(
				"%d: missing columns: %s", n,
				display(strings.Join(slices.Sorted(maps.Keys(names)), ", ")),
			)
		}
	}

	if width == 0 {
		return fmt.Errorf("%d: missing Examples header", start)
	}

	if rows == 0 {
		return fmt.Errorf("%d: missing Examples data", start)
	}

	return nil
}
