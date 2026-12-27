package main

// Guards the CLI's JSON output as an API. Allowlisted exemptions carry a reason and
// should only shrink.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// scanDirs are the trees searched for commands. pkg/flags is included because commands
// such as `tree` are defined there.
var scanDirs = []string{"commands", "../../pkg/flags"}

// streamingCommands print continuously or as a byte stream, so --json has no document.
// Add one only if it could not emit a JSON summary instead.
var streamingCommands = map[string]string{
	"commands/gotop/root.go":                        "a full-screen TUI; there is no document to emit",
	"commands/visor/ping/mux_bandwidth_tui_impl.go": "a live bandwidth TUI",
	"commands/proxy/mux_plot.go":                    "a live per-leg bandwidth+RTT terminal chart; there is no document to emit",
	"commands/tp/tp-viz.go":                         "starts a visualizer HTTP server; it serves pages, it does not return a value",
	"commands/visor/ping/tree_tui.go":               "an interactive TUI over a live BFS walk",
	"commands/reward/rules.go":                      "prints the mainnet rules as markdown or rendered HTML — a document to read, not data",
	"commands/rewards/services.go":                  "emits shell script bodies meant to be piped into sh or redirected to a file",
	"commands/rewards/calc.go":                      "writes its results to files; stdout is a human narrative of how the calculation went",
	"commands/jq/jq.go":                             "it IS jq; the caller's filter decides the shape",
	"commands/hv/shell.go":                          "drives a browser terminal over CDP; output is a live transcript",
	"commands/hv/eval.go":                           "prints whatever the page's JS returned; the caller chose the shape",
	"commands/hv/probe.go":                          "streams CDP events as they arrive, unbounded",
	"commands/hv/bidi.go":                           "streams BiDi events as they arrive, and hv drive is a control server, not a command that returns a value",
	"commands/dmsg/curl.go":                         "writes the fetched body, which is the point",
	"commands/rsync/rsync.go":                       "prints what rsync prints; scripts read that format, chosen with rsync's own flags",
	"commands/dmsg/iperf.go":                        "a throughput meter; prints intervals as they elapse",
	"commands/dmsg/probe.go":                        "prints per-port progress while probing",
	"commands/got/got.go":                           "an HTTP client; writes the response body",
	"commands/got/got_skywire.go":                   "as got.go",
	"commands/skychat/sendfile.go":                  "progress for a file transfer",
	"commands/util/foreach.go":                      "relays whatever the inner command printed",
	"commands/log/log.go":                           "bulk log collection; per-file progress",
	"commands/log/single_heapdump.go":               "one line naming where the visor wrote the dump",
	"commands/proxy/log.go":                         "stream of route and transport events",
}

// pendingJSON lists commands that ignore --json and need a pkg/cliout type. It only
// shrinks, since report fails on stale entries.
var pendingJSON = map[string]string{}

var localJSONFlags = map[string]string{}

// funcLocalShapes are output structs declared in function bodies, which consumers must
// retype by hand with no compiler check.
var funcLocalShapes = map[string]string{}

// TestNoLocalJSONFlag fails on a command that registers its own --json.
func TestNoLocalJSONFlag(t *testing.T) {
	var found []string
	forEachFile(t, func(path string, file *ast.File, fset *token.FileSet) {
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || !strings.HasPrefix(sel.Sel.Name, "BoolVar") {
				return true
			}
			// BoolVar(&v, "name", ...) / BoolVarP(&v, "name", "n", ...)
			if len(call.Args) < 2 {
				return true
			}
			lit, ok := call.Args[1].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			name, uerr := strconv.Unquote(lit.Value)
			if uerr == nil && name == "json" {
				found = append(found, path+":"+posLine(fset, call.Pos()))
			}
			return true
		})
	})
	report(t, found, localJSONFlags,
		"declares its own --json, shadowing the persistent flag on RootCmd",
		"delete the local flag and read the inherited one (cliout.JSONMode)")
}

// TestNoFunctionLocalOutputShape fails on a struct with json tags declared
// inside a function.
func TestNoFunctionLocalOutputShape(t *testing.T) {
	var found []string
	forEachFile(t, func(path string, file *ast.File, fset *token.FileSet) {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			// Only printed shapes count. A json-tagged struct may just decode another API's response.
			printed := printedTypes(fn)
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				ts, ok := n.(*ast.TypeSpec)
				if !ok {
					return true
				}
				st, ok := ts.Type.(*ast.StructType)
				if !ok || st.Fields == nil || !printed[ts.Name.Name] {
					return true
				}
				for _, f := range st.Fields.List {
					if f.Tag != nil && strings.Contains(f.Tag.Value, "json:") {
						found = append(found, path+":"+posLine(fset, ts.Pos())+" ("+ts.Name.Name+")")
						return false
					}
				}
				return true
			})
		}
	})
	report(t, found, funcLocalShapes,
		"declares a json-tagged struct inside a function, so nothing can import it",
		"move it to pkg/cliout/<group> and alias it here")
}

// TestEveryPrintingCommandHonoursJSON fails on a file that prints but never
// routes through the printer, so --json is silently ignored.
func TestEveryPrintingCommandHonoursJSON(t *testing.T) {
	var found []string
	forEachFile(t, func(path string, file *ast.File, fset *token.FileSet) {
		var prints, honors bool
		ast.Inspect(file, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkg, ok := sel.X.(*ast.Ident)
			if !ok {
				return true
			}
			switch {
			case (pkg.Name == "fmt" || pkg.Name == "cmdutil") && strings.HasPrefix(sel.Sel.Name, "Print"):
				prints = true
			// Fprint counts too, as a command that always outputs a document, like survey, uses it.
			case sel.Sel.Name == "PrintOutput",
				pkg.Name == "cliout" && (sel.Sel.Name == "Print" || sel.Sel.Name == "Fprint"),
				sel.Sel.Name == "JSONMode":
				honors = true
			}
			return true
		})
		if prints && !honors {
			found = append(found, path)
		}
	})
	allowed := map[string]string{}
	maps.Copy(allowed, streamingCommands)
	maps.Copy(allowed, pendingJSON)
	report(t, found, allowed,
		"prints without ever consulting --json, so a caller asking for JSON gets prose",
		"render through cliout.Print, or add it to streamingCommands with a reason")
}

// forEachFile parses every non-test Go file under the commands tree.
func forEachFile(t *testing.T, fn func(path string, file *ast.File, fset *token.FileSet)) {
	t.Helper()
	fset := token.NewFileSet()
	for _, dir := range scanDirs {
		walkOne(t, dir, fn, fset)
	}
}

func walkOne(t *testing.T, dir string, fn func(path string, file *ast.File, fset *token.FileSet), fset *token.FileSet) {
	t.Helper()
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		parsed, perr := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if perr != nil {
			return perr
		}
		fn(filepath.ToSlash(path), parsed, fset)
		return nil
	})
	if err != nil {
		t.Fatalf("walking %s: %v", dir, err)
	}
}

func posLine(fset *token.FileSet, p token.Pos) string {
	return strconv.Itoa(fset.Position(p).Line)
}

// report fails on anything found but not allowlisted, and on allowlist entries no longer
// needed.
func report(t *testing.T, found []string, allow map[string]string, problem, fix string) {
	t.Helper()
	var unexpected []string
	seen := map[string]bool{}
	for _, f := range found {
		key, _, _ := strings.Cut(f, ":")
		seen[key] = true
		if _, ok := allow[key]; !ok {
			unexpected = append(unexpected, f)
		}
	}
	slices.Sort(unexpected)
	if len(unexpected) > 0 {
		t.Errorf("%d file(s) %s.\nFix: %s.\n  %s",
			len(unexpected), problem, fix, strings.Join(unexpected, "\n  "))
	}
	var stale []string
	for k := range allow {
		if !seen[k] {
			stale = append(stale, k)
		}
	}
	slices.Sort(stale)
	if len(stale) > 0 {
		t.Errorf("%d allowlist entr(ies) no longer apply — delete them:\n  %s",
			len(stale), strings.Join(stale, "\n  "))
	}
}

// printedTypes returns struct types declared in fn that reach PrintOutput or
// cliout.Print. It matches by name since there is no type checking.
func printedTypes(fn *ast.FuncDecl) map[string]bool {
	varOfType := map[string]string{} // variable name -> struct type name
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		vs, ok := n.(*ast.ValueSpec)
		if !ok || vs.Type == nil {
			return true
		}
		name := typeName(vs.Type)
		if name == "" {
			return true
		}
		for _, id := range vs.Names {
			varOfType[id.Name] = name
		}
		return true
	})

	printed := map[string]bool{}
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || (sel.Sel.Name != "PrintOutput" && sel.Sel.Name != "Print") {
			return true
		}
		for _, arg := range call.Args {
			id, ok := arg.(*ast.Ident)
			if !ok {
				continue
			}
			if t, ok := varOfType[id.Name]; ok {
				printed[t] = true
			}
		}
		return true
	})
	return printed
}

// typeName unwraps []T, *T and T to the bare identifier.
func typeName(e ast.Expr) string {
	switch t := e.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.ArrayType:
		return typeName(t.Elt)
	case *ast.StarExpr:
		return typeName(t.X)
	}
	return ""
}
