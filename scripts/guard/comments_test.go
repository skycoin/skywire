package main

import (
	"go/parser"
	"go/token"
	"reflect"
	"testing"
)

func TestCommentExcess(t *testing.T) {
	for name, c := range map[string]struct {
		src  string
		want int
	}{
		"two lines":        {"package x\n\n// a\n// b\nvar v int\n", 0},
		"four lines":       {"package x\n\n// a\n// b\n//\n// c\nvar v int\n", 2},
		"two blocks":       {"package x\n\n// a\n// b\n\n// c\n// d\nvar v int\n", 0},
		"block comment":    {"package x\n\n/*\na\nb\n*/\nvar v int\n", 2},
		"descriptor":       {"// Package x pkg/x/x.go c3-vis-pty\n// a\n// b\npackage x\n", 0},
		"directives":       {"package x\n\n// a\n// b\n//nolint:gosec\n//go:noinline\nfunc f() {}\n", 0},
		"cgo preamble":     {"package x\n\n// int a;\n// int b;\n// int c;\nimport \"C\"\n", 0},
		"example output":   {"package x\n\nfunc f() {\n\t// Output:\n\t// 1\n\t// 2\n}\n", 0},
		"trailing comment": {"package x\n\nvar (\n\ta int // a\n\tb int // b\n\tc int // c\n)\n", 0},
	} {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, "x.go", c.src, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(name, err)
		}
		if got := commentExcess(f, fset); got != c.want {
			t.Errorf("%s: got %d, want %d", name, got, c.want)
		}
	}
}

func TestCommentsOver(t *testing.T) {
	allowed, err := commentsParse([]string{"a.go 3", "b.go 3", "c.go 3"})
	if err != nil {
		t.Fatal(err)
	}
	if got := commentsOver(map[string]int{"a.go": 3, "b.go": 1}, allowed); got != nil {
		t.Errorf("a lower count fails: %q", got)
	}
	if got := commentsOver(map[string]int{"a.go": 4, "new.go": 1}, allowed); len(got) != 2 {
		t.Errorf("got %q, want a.go and new.go", got)
	}
	if got, want := commentsFormat(map[string]int{"b.go": 1, "a.go": 2, "c.go": 0}), "a.go 2\nb.go 1\n"; !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if _, err := commentsParse([]string{"a.go"}); err == nil {
		t.Error("a line without a count passes")
	}
}
