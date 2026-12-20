package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// TestDocumentedAPIPathsHaveRoutes keeps docs/API.md honest in both directions:
// every path the document names must exist in the mux, and every registered
// /api/v1 route must be named in the document. A typo in the document, or a
// route renamed without the docs, otherwise sends an integrator to a 404 that
// the document promised; a route added without a sentence is a feature an
// integrator cannot discover.
//
// The scan covers every non-test Go file under internal/api and internal/web,
// because a route registered outside internal/api/api.go is still part of the
// same contract. Subtree registrations such as /api/v1/targets/ are documented
// by their concrete children (/api/v1/targets/{id}/probes); the child suffixes
// are read from the handlers themselves, so a new action inside a subtree also
// needs a sentence. A bare prefix match is not enough, because the exact
// /api/v1/targets route would otherwise cover the whole subtree on its own.
func TestDocumentedAPIPathsHaveRoutes(t *testing.T) {
	t.Parallel()

	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}

	routes, funcs := scanAPIRoutes(t, root)
	children := subtreeChildren(routes, funcs)

	docs, err := os.ReadFile(filepath.Join(root, "docs", "API.md")) // #nosec G304 -- repo file.
	if err != nil {
		t.Fatal(err)
	}
	// A method followed by a path. Method combinations such as POST/GET are
	// written as separate backticked fragments in the document, so one method
	// is enough to anchor a mention.
	pathRE := regexp.MustCompile("(?:GET|POST|PUT|PATCH|DELETE) (/(?:api/v1)/[A-Za-z0-9/_{}-]+)")

	seen := make(map[string]string)
	for _, match := range pathRE.FindAllStringSubmatch(string(docs), -1) {
		normalized := normalizeAPIPath(match[1])
		if _, ok := seen[normalized]; !ok {
			seen[normalized] = match[1]
		}
	}
	if len(seen) == 0 {
		t.Fatal("the docs scan found no API paths; the pattern is wrong")
	}

	var documented []string
	for _, path := range seen {
		documented = append(documented, path)
	}
	sort.Strings(documented)
	var missing []string
	for _, path := range documented {
		if !hasRoute(normalizeAPIPath(path), routes, children) {
			missing = append(missing, path)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("documented paths with no route: %s", strings.Join(missing, ", "))
	}

	// Reverse direction: every route in the mux needs a documented path. Keep
	// the placeholders in the documented path so a subtree can only be matched
	// by a concrete child, not by its exact prefix. For subtrees, every child
	// suffix found in the handler must have its own documented path.
	undocumented := make(map[string]struct{})
	for _, route := range routes {
		if !strings.HasSuffix(route.path, "/") {
			if _, ok := seen[normalizeAPIPath(route.path)]; !ok {
				undocumented[route.path] = struct{}{}
			}
			continue
		}
		prefix := normalizeAPIPath(route.path) + "/"
		found := false
		for path := range seen {
			if strings.HasPrefix(path, prefix) && len(path) > len(prefix) {
				found = true
				break
			}
		}
		if !found {
			undocumented[route.path] = struct{}{}
			continue
		}
		for _, child := range children[route.path] {
			if _, ok := seen[child]; !ok {
				undocumented[child] = struct{}{}
			}
		}
	}
	var missingDocs []string
	for route := range undocumented {
		missingDocs = append(missingDocs, route)
	}
	sort.Strings(missingDocs)
	if len(missingDocs) > 0 {
		t.Fatalf("registered API routes with no documentation: %s", strings.Join(missingDocs, ", "))
	}
}

// apiRoute is one literal /api/v1 registration and the handler it names.
type apiRoute struct {
	path    string
	handler string
}

// scanAPIRoutes parses every non-test Go file under internal/api and
// internal/web and returns the literal /api/v1 registrations plus the handler
// declarations, so subtree suffixes can be read from the same source.
func scanAPIRoutes(t *testing.T, root string) ([]apiRoute, map[string]*ast.FuncDecl) {
	t.Helper()

	fset := token.NewFileSet()
	var files []*ast.File
	for _, dir := range []string{
		filepath.Join(root, "internal", "api"),
		filepath.Join(root, "internal", "web"),
	} {
		err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				return nil
			}
			name := entry.Name()
			if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				return nil
			}
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			files = append(files, file)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	funcs := make(map[string]*ast.FuncDecl)
	var routes []apiRoute
	for _, file := range files {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || fn.Body == nil {
				continue
			}
			funcs[fn.Name.Name] = fn
		}
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || (sel.Sel.Name != "HandleFunc" && sel.Sel.Name != "Handle") || len(call.Args) < 2 {
				return true
			}
			literal, ok := call.Args[0].(*ast.BasicLit)
			if !ok || literal.Kind != token.STRING {
				return true
			}
			path, err := strconv.Unquote(literal.Value)
			if err != nil || !strings.HasPrefix(path, "/api/v1/") {
				return true
			}
			routes = append(routes, apiRoute{path: path, handler: handlerName(call.Args[1])})
			return true
		})
	}
	sort.Slice(routes, func(i, j int) bool {
		if routes[i].path == routes[j].path {
			return routes[i].handler < routes[j].handler
		}
		return routes[i].path < routes[j].path
	})
	if len(routes) == 0 {
		t.Fatal("the route scan found nothing; the pattern is wrong")
	}
	return routes, funcs
}

// handlerName returns the first handle* method in a registration expression.
// Wrappers such as onlyGET(s.handleBoard) are unwrapped, and a subtree's
// handler is named so its child suffixes can be read.
func handlerName(expr ast.Expr) string {
	var name string
	ast.Inspect(expr, func(node ast.Node) bool {
		if name != "" {
			return false
		}
		sel, ok := node.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if strings.HasPrefix(sel.Sel.Name, "handle") {
			name = sel.Sel.Name
			return false
		}
		return true
	})
	return name
}

// subtreeChildren maps a subtree registration to the concrete child patterns
// its handler serves, with a * placeholder for the path id. A suffix found in
// the handler but not in docs/API.md is drift.
func subtreeChildren(routes []apiRoute, funcs map[string]*ast.FuncDecl) map[string][]string {
	children := make(map[string][]string)
	for _, route := range routes {
		if !strings.HasSuffix(route.path, "/") {
			continue
		}
		for _, suffix := range subtreeSuffixes(route.handler, funcs) {
			children[route.path] = append(children[route.path], route.path+"*/"+suffix)
		}
		sort.Strings(children[route.path])
	}
	return children
}

// subtreeSuffixes reads the action suffixes a subtree handler dispatches to.
// It follows one level of handle* calls, which is where the trampoline handlers
// (/api/v1/targets/ and /api/v1/incidents/) put their concrete routes. Suffixes
// come from HasSuffix, TrimSuffix, and the s, ok := strings.Cut(rest, "/")
// switch that those handlers use.
func subtreeSuffixes(handler string, funcs map[string]*ast.FuncDecl) []string {
	seen := make(map[string]bool)
	suffixes := make(map[string]bool)

	var walk func(name string, depth int)
	walk = func(name string, depth int) {
		if name == "" || seen[name] || depth > 1 {
			return
		}
		seen[name] = true
		fn := funcs[name]
		if fn == nil || fn.Body == nil {
			return
		}
		suffixSwitch := callsSelector(fn.Body, "strings", "Cut")
		var next []string
		ast.Inspect(fn.Body, func(node ast.Node) bool {
			switch n := node.(type) {
			case *ast.CallExpr:
				sel, ok := n.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				pkg, ok := sel.X.(*ast.Ident)
				if !ok || pkg.Name != "strings" {
					return true
				}
				switch sel.Sel.Name {
				case "HasSuffix":
					if len(n.Args) == 2 {
						if suffix, ok := stringLiteral(n.Args[1]); ok {
							addSuffix(suffixes, suffix)
						}
					}
				case "TrimSuffix":
					if len(n.Args) == 2 && mentionsURLPath(n.Args[0]) {
						if suffix, ok := stringLiteral(n.Args[1]); ok {
							addSuffix(suffixes, suffix)
						}
					}
				}
			case *ast.SwitchStmt:
				if !suffixSwitch {
					return true
				}
				for _, stmt := range n.Body.List {
					clause, ok := stmt.(*ast.CaseClause)
					if !ok {
						continue
					}
					for _, expr := range clause.List {
						if suffix, ok := stringLiteral(expr); ok && suffix != "" && !strings.Contains(suffix, "/") {
							suffixes[suffix] = true
						}
					}
				}
			case *ast.SelectorExpr:
				id, ok := n.X.(*ast.Ident)
				if ok && id.Name == "s" && strings.HasPrefix(n.Sel.Name, "handle") && n.Sel.Name != name {
					next = append(next, n.Sel.Name)
				}
			}
			return true
		})
		for _, child := range next {
			walk(child, depth+1)
		}
	}
	walk(handler, 0)

	out := make([]string, 0, len(suffixes))
	for suffix := range suffixes {
		out = append(out, suffix)
	}
	sort.Strings(out)
	return out
}

func addSuffix(suffixes map[string]bool, raw string) {
	raw = strings.TrimPrefix(raw, "/")
	if raw == "" || strings.Contains(raw, "/") {
		return
	}
	suffixes[raw] = true
}

func stringLiteral(expr ast.Expr) (string, bool) {
	literal, ok := expr.(*ast.BasicLit)
	if !ok || literal.Kind != token.STRING {
		return "", false
	}
	value, err := strconv.Unquote(literal.Value)
	if err != nil {
		return "", false
	}
	return value, true
}

func mentionsURLPath(expr ast.Expr) bool {
	found := false
	ast.Inspect(expr, func(node ast.Node) bool {
		if found {
			return false
		}
		sel, ok := node.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Path" {
			return true
		}
		url, ok := sel.X.(*ast.SelectorExpr)
		if !ok || url.Sel.Name != "URL" {
			return true
		}
		if id, ok := url.X.(*ast.Ident); ok && id.Name == "r" {
			found = true
			return false
		}
		return true
	})
	return found
}

func callsSelector(node ast.Node, pkg, name string) bool {
	found := false
	ast.Inspect(node, func(n ast.Node) bool {
		if found {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		id, ok := sel.X.(*ast.Ident)
		if ok && id.Name == pkg && sel.Sel.Name == name {
			found = true
			return false
		}
		return true
	})
	return found
}

var apiPlaceholderRE = regexp.MustCompile(`\{[A-Za-z0-9_]+\}`)

// normalizeAPIPath replaces path placeholders with * so a documented path and
// a handler-derived child pattern can be compared without caring about the
// parameter's name.
func normalizeAPIPath(path string) string {
	return apiPlaceholderRE.ReplaceAllString(strings.TrimSuffix(path, "/"), "*")
}

// hasRoute reports whether a normalized documented path is served by one of
// the registrations. A trailing slash is a subtree: its bare id child
// (prefix/*) and every concrete child suffix are accepted.
func hasRoute(path string, routes []apiRoute, children map[string][]string) bool {
	path = strings.TrimSuffix(path, "/")
	for _, route := range routes {
		routePath := strings.TrimSuffix(route.path, "/")
		if !strings.HasSuffix(route.path, "/") {
			if routePath == path {
				return true
			}
			continue
		}
		if path == routePath+"/*" {
			return true
		}
		for _, child := range children[route.path] {
			if strings.TrimSuffix(child, "/") == path {
				return true
			}
		}
	}
	return false
}

// TestCLICommandsAreDocumented keeps §9 of docs/API.md complete. The document
// claims to list the commands the binary accepts, so a command added to the
// dispatcher without a contract entry is a feature an operator cannot discover.
func TestCLICommandsAreDocumented(t *testing.T) {
	t.Parallel()

	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(root, "cmd", "netweather", "main.go")) // #nosec G304 -- repo file.
	if err != nil {
		t.Fatal(err)
	}
	const runStart = "func run(args []string, stdout io.Writer) error {"
	start := strings.Index(string(raw), runStart)
	if start < 0 {
		t.Fatal("the command dispatcher was not found; the scan pattern is wrong")
	}
	rest := string(raw)[start:]
	end := strings.Index(rest, "\n}\n")
	if end < 0 {
		t.Fatal("the end of run was not found; the scan pattern is wrong")
	}
	// Only the top-level switch in run dispatches commands; nested switches
	// are indented further and the aliases start with a dash.
	commandRE := regexp.MustCompile(`(?m)^\tcase "([a-z][a-z-]*)"`)
	var commands []string
	for _, match := range commandRE.FindAllStringSubmatch(rest[:end], -1) {
		commands = append(commands, match[1])
	}
	if len(commands) == 0 {
		t.Fatal("the dispatcher scan found no commands; the pattern is wrong")
	}

	docs, err := os.ReadFile(filepath.Join(root, "docs", "API.md")) // #nosec G304 -- repo file.
	if err != nil {
		t.Fatal(err)
	}
	var missing []string
	for _, command := range commands {
		if !strings.Contains(string(docs), "netweather "+command) {
			missing = append(missing, command)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("commands with no CLI contract in docs/API.md: %s", strings.Join(missing, ", "))
	}
}

// TestAgentFlagsAreDocumented keeps the remote-agent setup table in step with
// cmd/netweather/agent.go. A renamed or new flag otherwise leaves an operator
// guessing at the agent's actual interface.
func TestAgentFlagsAreDocumented(t *testing.T) {
	t.Parallel()

	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(root, "cmd", "netweather", "agent.go")) // #nosec G304 -- repo file.
	if err != nil {
		t.Fatal(err)
	}
	flagRE := regexp.MustCompile(`fs\.(?:String|Duration|Bool)\("([a-z-]+)"`)
	var flags []string
	for _, match := range flagRE.FindAllStringSubmatch(string(raw), -1) {
		flags = append(flags, match[1])
	}
	if len(flags) == 0 {
		t.Fatal("the flag scan found nothing; the pattern is wrong")
	}

	docs, err := os.ReadFile(filepath.Join(root, "docs", "API.md")) // #nosec G304 -- repo file.
	if err != nil {
		t.Fatal(err)
	}
	var missing []string
	for _, flag := range flags {
		if !strings.Contains(string(docs), "--"+flag) {
			missing = append(missing, "--"+flag)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("agent flags with no documentation in docs/API.md: %s", strings.Join(missing, ", "))
	}
}
