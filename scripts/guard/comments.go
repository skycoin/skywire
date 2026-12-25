package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"os"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// commentLinesMax is the limit of the Comments section of AGENTS.md.
const commentLinesMax = 2

const commentsAllowlist = "comments-allowlist.txt"

var (
	commentDirective  = regexp.MustCompile(`^//([a-z0-9]+:[a-z0-9]|nolint|export |line |\s*\+build )`)
	commentDescriptor = regexp.MustCompile(`^// Package .*\bc[0-9]+(-[a-z0-9]+)+`)
	commentOutput     = regexp.MustCompile(`(?i)^//\s*(unordered )?output:`)
)

// commentExcess counts the comment lines of f above commentLinesMax per block.
// Directives, the descriptor line, cgo preambles and example output are free.
func commentExcess(f *ast.File, fset *token.FileSet) int {
	free := map[*ast.CommentGroup]bool{}
	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.IMPORT {
			continue
		}
		for _, s := range g.Specs {
			if spec, ok := s.(*ast.ImportSpec); ok && spec.Path.Value == `"C"` {
				free[g.Doc] = true
				free[spec.Doc] = true
			}
		}
	}
	excess := 0
	for _, group := range f.Comments {
		if free[group] || commentOutput.MatchString(group.List[0].Text) {
			continue
		}
		lines := 0
		for _, c := range group.List {
			if commentDirective.MatchString(c.Text) || commentDescriptor.MatchString(c.Text) {
				continue
			}
			lines += fset.Position(c.End()).Line - fset.Position(c.Pos()).Line + 1
		}
		excess += max(0, lines-commentLinesMax)
	}
	return excess
}

// commentsCheck compares each file with its count in the allowlist. A count
// may go down, and update writes the lower counts back.
func commentsCheck(dir string, list, update bool) error {
	found := map[string]int{}
	err := scanFiles(skipVendored, func(f *ast.File, fset *token.FileSet, file string) {
		if n := commentExcess(f, fset); n > 0 {
			found[file] = n
		}
	})
	if err != nil {
		return err
	}
	if list {
		fmt.Print(commentsFormat(found))
		return nil
	}
	allowPath := path.Join(dir, commentsAllowlist)
	lines, err := readLines(allowPath)
	if err != nil {
		return err
	}
	allowed, err := commentsParse(lines)
	if err != nil {
		return fmt.Errorf("%s: %w", allowPath, err)
	}
	over := commentsOver(found, allowed)
	for _, l := range over {
		fmt.Println(l)
	}
	if update {
		for file, n := range allowed {
			allowed[file] = min(n, found[file])
		}
		if err := os.WriteFile(allowPath, []byte(commentsFormat(allowed)), 0o600); err != nil {
			return err
		}
	}
	total := 0
	for _, n := range allowed {
		total += n
	}
	fmt.Printf("comments: %d lines allowlisted in %d files\n", total, len(allowed))
	if len(over) > 0 {
		return fmt.Errorf("comments over %d lines, see the Comments section of AGENTS.md", commentLinesMax)
	}
	return nil
}

func commentsOver(found, allowed map[string]int) []string {
	var out []string
	for file, n := range found {
		if n > allowed[file] {
			out = append(out, fmt.Sprintf("%s: %d comment lines over the limit of %d per block, %d allowlisted", file, n, commentLinesMax, allowed[file]))
		}
	}
	sort.Strings(out)
	return out
}

func commentsParse(lines []string) (map[string]int, error) {
	out := make(map[string]int, len(lines))
	for _, l := range lines {
		file, count, ok := strings.Cut(l, " ")
		n, err := strconv.Atoi(count)
		if !ok || err != nil {
			return nil, fmt.Errorf("bad line %q", l)
		}
		out[file] = n
	}
	return out, nil
}

func commentsFormat(counts map[string]int) string {
	var lines []string
	for file, n := range counts {
		if n > 0 {
			lines = append(lines, fmt.Sprintf("%s %d\n", file, n))
		}
	}
	sort.Strings(lines)
	return strings.Join(lines, "")
}
