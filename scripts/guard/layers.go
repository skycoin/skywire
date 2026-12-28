package main

import (
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

var layerDescriptor = regexp.MustCompile(`(?m)^// Package .*\bc([0-9])-([a-z]+-[a-z0-9]+)\s*$`)

// layerPackage is one package of this module and what it imports from the module.
type layerPackage struct {
	layer   int
	system  string
	imports map[string]bool
}

// layersCheck fails when a package imports one with a higher c<layer> label, or when two
// systems of one layer import each other, or when only one system uses a c0 package. With list it prints the tiers instead.
func layersCheck(list bool) error {
	pkgs, err := layersScan()
	if err != nil {
		return err
	}
	if list {
		for tier, dirs := range layersTiers(pkgs) {
			fmt.Printf("t%d: %d packages\n", tier, len(dirs))
			for _, d := range dirs {
				fmt.Println("  " + d)
			}
		}
		return nil
	}
	upward := layersUpward(pkgs)
	for _, u := range upward {
		fmt.Println(u)
	}
	circles := layersCircles(pkgs)
	for _, c := range circles {
		fmt.Println(c)
	}
	single := layersBaseSingleUse(pkgs)
	for _, s := range single {
		fmt.Println(s)
	}
	fmt.Printf("layers: %d packages in %d tiers\n", len(pkgs), len(layersTiers(pkgs)))
	if len(upward) > 0 {
		return fmt.Errorf("%d imports go up, see docs/code-descriptors.md", len(upward))
	}
	if len(circles) > 0 {
		return fmt.Errorf("%d pairs of systems import each other, see docs/code-descriptors.md", len(circles))
	}
	if len(single) > 0 {
		return fmt.Errorf("%d packages of c0 serve one system, see docs/code-descriptors.md", len(single))
	}
	return nil
}

// layersScan reads the imports for every platform. It includes generated files, which have
// no label of their own.
func layersScan() (map[string]*layerPackage, error) {
	gomod, err := os.ReadFile("go.mod")
	if err != nil {
		return nil, err
	}
	module, err := layerModule(string(gomod))
	if err != nil {
		return nil, err
	}
	out, err := exec.Command("git", "ls-files", "-z", "--cached", "--others", "--exclude-standard", "--", "*.go").Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-files: %w", err)
	}
	pkgs := map[string]*layerPackage{}
	for _, file := range strings.Split(string(out), "\x00") {
		if skipFile(file) {
			continue
		}
		src, err := os.ReadFile(file) //nolint:gosec // paths come from git ls-files
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if err := layerFileAdd(pkgs, module, file, string(src)); err != nil {
			return nil, err
		}
	}
	return pkgs, nil
}

func layerModule(gomod string) (string, error) {
	for _, l := range strings.Split(gomod, "\n") {
		if name, ok := strings.CutPrefix(strings.TrimSpace(l), "module "); ok {
			return strings.TrimSpace(name), nil
		}
	}
	return "", fmt.Errorf("go.mod names no module")
}

func layerFileAdd(pkgs map[string]*layerPackage, module, file, src string) error {
	f, err := parser.ParseFile(token.NewFileSet(), file, src, parser.ImportsOnly)
	if err != nil {
		return err
	}
	dir := path.Dir(file)
	p := pkgs[dir]
	if p == nil {
		p = &layerPackage{layer: -1, imports: map[string]bool{}}
		pkgs[dir] = p
	}
	if m := layerDescriptor.FindStringSubmatch(src); m != nil {
		p.layer = max(p.layer, int(m[1][0]-'0'))
		p.system = m[2]
	}
	for _, spec := range f.Imports {
		name, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			return err
		}
		if name == module {
			p.imports["."] = true
		} else if d, ok := strings.CutPrefix(name, module+"/"); ok {
			p.imports[d] = true
		}
	}
	return nil
}

// layersUpward lists each import of a package with a higher label.
func layersUpward(pkgs map[string]*layerPackage) []string {
	var out []string
	for dir, p := range pkgs {
		for i := range p.imports {
			q := pkgs[i]
			if q == nil || p.layer < 0 || q.layer <= p.layer {
				continue
			}
			out = append(out, fmt.Sprintf("%s (c%d) imports %s (c%d)", dir, p.layer, i, q.layer))
		}
	}
	sort.Strings(out)
	return out
}

// layersCircles lists the pairs of systems of one layer that import each other through
// different packages, with one import each way.
func layersCircles(pkgs map[string]*layerPackage) []string {
	type pair struct {
		layer    int
		from, to string
	}
	example := map[pair]string{}
	for dir, p := range pkgs {
		for i := range p.imports {
			q := pkgs[i]
			if q == nil || p.layer < 0 || q.layer != p.layer || q.system == p.system {
				continue
			}
			k, e := pair{p.layer, p.system, q.system}, dir+" imports "+i
			if old := example[k]; old == "" || e < old {
				example[k] = e
			}
		}
	}
	var out []string
	for k, e := range example {
		if back := example[pair{k.layer, k.to, k.from}]; back != "" && k.from < k.to {
			out = append(out, fmt.Sprintf("c%d-%s and c%d-%s import each other: %s, %s", k.layer, k.from, k.layer, k.to, e, back))
		}
	}
	sort.Strings(out)
	return out
}

// layersBaseSingleUse lists the c0 packages that only one system uses. They belong to that
// system. A package that another c0 package uses is part of the base.
func layersBaseSingleUse(pkgs map[string]*layerPackage) []string {
	users := map[string]map[string]bool{}
	for _, p := range pkgs {
		for i := range p.imports {
			if users[i] == nil {
				users[i] = map[string]bool{}
			}
			user := p.system
			if p.layer == 0 {
				user = "c0"
			}
			users[i][user] = true
		}
	}
	var out []string
	for dir, p := range pkgs {
		if p.layer != 0 || len(users[dir]) != 1 || users[dir]["c0"] {
			continue
		}
		for system := range users[dir] {
			out = append(out, fmt.Sprintf("%s (c0-%s) is used only by %s", dir, p.system, system))
		}
	}
	sort.Strings(out)
	return out
}

// layersTiers groups the packages. t0 imports nothing of the module, and any other package
// is one tier above the highest it imports.
func layersTiers(pkgs map[string]*layerPackage) [][]string {
	tier := map[string]int{}
	var visit func(dir string) int
	visit = func(dir string) int {
		if t, ok := tier[dir]; ok {
			return t
		}
		tier[dir] = 0 // two platforms can import each other, which is no cycle in a build
		t := 0
		for i := range pkgs[dir].imports {
			if pkgs[i] != nil {
				t = max(t, visit(i)+1)
			}
		}
		tier[dir] = t
		return t
	}
	var out [][]string
	for dir := range pkgs {
		t := visit(dir)
		for len(out) <= t {
			out = append(out, nil)
		}
		out[t] = append(out[t], dir)
	}
	for _, dirs := range out {
		slices.Sort(dirs)
	}
	return out
}
