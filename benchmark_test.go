package main

import (
	"fmt"
	"maps"
	"strings"
	"testing"
)

func BenchmarkParseFile(b *testing.B) {
	data := "Feature: Batch\n" + strings.Repeat(strings.TrimPrefix(simple, "Feature: Read\n"), 32)
	p := makeSample()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		clear(p.covered)
		p.count = 0

		if err := p.parse("batch", data); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	if p.count != 32 || !maps.Equal(p.covered, map[testID]struct{}{{pkg: ".", name: "TestA"}: {}}) {
		b.Fatal(p.count, p.covered)
	}
}

func BenchmarkReferences(b *testing.B) {
	for _, ref := range []string{"TestA", ".::TestA"} {
		b.Run(ref, func(b *testing.B) {
			data := strings.Replace(simple, "TestA", ref, 1)
			p := makeSample()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				clear(p.covered)
				p.count = 0

				if err := p.parse("ref", data); err != nil {
					b.Fatal(err)
				}
			}
			b.StopTimer()
			if p.count != 1 || !maps.Equal(p.covered, map[testID]struct{}{{pkg: ".", name: "TestA"}: {}}) {
				b.Fatal(p.count, p.covered)
			}
		})
	}
}

func BenchmarkScenario(b *testing.B) {
	for _, data := range []string{simple, outline} {
		lines := strings.Split(data, "\n")[2:]
		b.Run(lines[0], func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if err := checkScenario(lines, 3); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkProfileDifference(b *testing.B) {
	base := make(catalog)
	for i := 0; i < 250; i++ {
		base[testID{pkg: ".", name: fmt.Sprintf("Test%d", i)}] = location{file: "base_test.go", line: i + 1}
	}
	id := testID{pkg: ".", name: "TestExtra"}
	extra := maps.Clone(base)
	extra[id] = location{file: "extra_test.go", line: 1}
	var batch [16]catalog

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i += len(batch) {
		b.StopTimer()
		current := batch[:min(len(batch), b.N-i)]
		for j := range current {
			current[j] = maps.Clone(extra)
		}
		b.StartTimer()
		for _, tests := range current {
			if err := subtractBase(tests, base); err != nil {
				b.Fatal(err)
			}
		}
	}
	b.StopTimer()

	last := batch[(b.N-1)%len(batch)]
	if len(last) != 1 || last[id] != extra[id] || len(base) != 250 || len(extra) != 251 {
		b.Fatal("unexpected profile difference")
	}
}

func BenchmarkProfile(b *testing.B) {
	tests := make(catalog)
	var documents [3]string

	for i := range documents {
		pkg := fmt.Sprintf("pkg%d", i)
		var doc strings.Builder

		fmt.Fprintf(&doc, "Feature: Batch\n# Package: %s\n", pkg)
		for j := 0; j < 10; j++ {
			name := fmt.Sprintf("Test%d", j)
			tests[testID{pkg: pkg, name: name}] = location{file: "sample_test.go", line: j + 1}
			doc.WriteString(strings.Replace(strings.TrimPrefix(simple, "Feature: Read\n"), "TestA", name, 1))
		}
		documents[i] = doc.String()
	}
	var p *profile

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p = makeProfile(tests)
		for _, data := range documents {
			if err := p.parse("batch", data); err != nil {
				b.Fatal(err)
			}
		}
	}
	b.StopTimer()

	if p.count != len(tests) || len(p.covered) != len(tests) {
		b.Fatal(p.count, len(p.covered))
	}
	for id := range tests {
		if _, isCovered := p.covered[id]; !isCovered {
			b.Fatal(id)
		}
	}
}
