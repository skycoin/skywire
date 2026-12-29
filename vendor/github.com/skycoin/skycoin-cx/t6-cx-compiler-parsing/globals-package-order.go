package parsing

import (
	"slices"

	ast "github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// globalsPackageOrder returns packages in groups, each after the groups its
// packages import, as Go does (https://go.dev/ref/spec#Program_initialization).
// Packages that import each other are one group, and others keep their order.
func globalsPackageOrder(prgrm *ast.CXProgram, packages []ast.CXPackageIndex) [][]ast.CXPackageIndex {
	position := make(map[ast.CXPackageIndex]int, len(packages))
	for i, pkgIdx := range packages {
		position[pkgIdx] = i
	}
	// This is the strongly connected components algorithm of Tarjan.
	visited := map[ast.CXPackageIndex]int{}
	lowest := map[ast.CXPackageIndex]int{}
	closed := map[ast.CXPackageIndex]bool{}
	var open []ast.CXPackageIndex
	var groups [][]ast.CXPackageIndex
	var visit func(pkgIdx ast.CXPackageIndex)
	visit = func(pkgIdx ast.CXPackageIndex) {
		visited[pkgIdx] = len(visited) + 1
		lowest[pkgIdx] = visited[pkgIdx]
		open = append(open, pkgIdx)
		for _, importedIdx := range globalsPackageImports(prgrm, pkgIdx, position) {
			if visited[importedIdx] == 0 {
				visit(importedIdx)
			}
			if !closed[importedIdx] {
				lowest[pkgIdx] = min(lowest[pkgIdx], lowest[importedIdx])
			}
		}
		if lowest[pkgIdx] != visited[pkgIdx] {
			return
		}
		start := slices.Index(open, pkgIdx)
		var group []ast.CXPackageIndex
		for _, memberIdx := range open[start:] {
			closed[memberIdx] = true
			if _, found := position[memberIdx]; found {
				group = append(group, memberIdx)
			}
		}
		open = open[:start]
		if len(group) > 0 {
			slices.SortFunc(group, func(left, right ast.CXPackageIndex) int { return position[left] - position[right] })
			groups = append(groups, group)
		}
	}
	for _, pkgIdx := range packages {
		if visited[pkgIdx] == 0 {
			visit(pkgIdx)
		}
	}
	return groups
}

// globalsPackageImports returns the packages that pkgIdx imports, those of
// position first and in its order.
func globalsPackageImports(prgrm *ast.CXProgram, pkgIdx ast.CXPackageIndex, position map[ast.CXPackageIndex]int) []ast.CXPackageIndex {
	pkg, err := prgrm.PackageFromArrayGet(pkgIdx)
	if err != nil {
		return nil
	}
	imports := make([]ast.CXPackageIndex, 0, len(pkg.Imports))
	for _, importedIdx := range pkg.Imports {
		imports = append(imports, importedIdx)
	}
	rank := func(importedIdx ast.CXPackageIndex) int {
		if at, found := position[importedIdx]; found {
			return at
		}
		return len(position) + int(importedIdx)
	}
	slices.SortFunc(imports, func(left, right ast.CXPackageIndex) int { return rank(left) - rank(right) })
	return imports
}
