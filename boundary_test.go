package main

// The boundary gate turns the dependency-direction rules into a failing test
// instead of a convention. One command runs it and a violation exits non-zero:
//
//	go test -run TestBoundary .
//
// It is also part of every plain `go test ./...`, so no full test run can pass
// while the architecture rules are broken.

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

const modulePath = "github.com/example/idea-editor"

// forbidden[scope] lists import path prefixes a package in that scope must
// never import. exact[name] entries must match the import path exactly.
//
// domain: pure rules only — no filesystem IO, no processes, no network, no UI.
// path/filepath is allowed on purpose: it is path arithmetic, it never touches
// a disk.
//
// app: orchestration over ports. os is allowed (documented: root validation
// via os.Stat); the expensive/risky IO stays behind the FileWalker and
// ChangeSource ports.
//
// adapters: may import external implementations (that is their job) and the
// domain rules, but must not import the app layer or each other.
var forbidden = map[string][]string{
	"domain": {
		"github.com/example/idea-editor/internal/app",
		"github.com/example/idea-editor/internal/adapters",
		"github.com/wailsapp",
		"github.com/fsnotify",
		"os",
		"io/fs",
		"os/exec",
		"net",
		"net/http",
	},
	"app": {
		"github.com/example/idea-editor/internal/adapters",
		"github.com/wailsapp",
		"github.com/fsnotify",
		"os/exec",
		"net",
		"net/http",
	},
	"adapters": {
		"github.com/example/idea-editor/internal/app",
	},
}

// crossProduct are module path markers that must never appear anywhere in the
// idea-editor dependency graph (direct or transitive): the product is
// independent by decision D3 and consumes no workspace modules.
var crossProduct = []string{
	"Ben-guanzhi", "dbcore", "host-sdk", "workspace-spec", "TableProGo",
	"polydb", "fynequery", "sqltui", "vivastudio", "mcp-facade", "plugin-runtime",
}

// scopeOf classifies a package of this module into a gate scope. Anything
// outside internal/ is transport (root main, build scaffolding) and carries no
// import restrictions beyond the cross-product rule.
func scopeOf(importPath string) string {
	switch {
	case strings.HasPrefix(importPath, modulePath+"/internal/domain/"):
		return "domain"
	case strings.HasPrefix(importPath, modulePath+"/internal/app/"):
		return "app"
	case strings.HasPrefix(importPath, modulePath+"/internal/adapters/"):
		return "adapters"
	default:
		return "transport"
	}
}

// goListJSON streams `go list -test -json ./...` (this module's packages
// only). The -test flag is load-bearing: without it external test packages
// (package foo_test) are invisible, so their imports escape the gate — the
// blind spot found by the 2026-12-08 independent audit (probe v2). Entries
// for test binaries ("path [path.test]") are synthetic duplicates of the
// real package and are skipped to avoid double-reporting.
func goListJSON(t *testing.T) []map[string]any {
	t.Helper()
	out, err := exec.Command("go", "list", "-test", "-json", "./...").Output()
	if err != nil {
		t.Fatalf("go list -test -json ./...: %v", err)
	}
	dec := json.NewDecoder(strings.NewReader(string(out)))
	var pkgs []map[string]any
	for dec.More() {
		var pkg map[string]any
		if err := dec.Decode(&pkg); err != nil {
			t.Fatalf("decode go list output: %v", err)
		}
		if path, _ := pkg["ImportPath"].(string); strings.HasSuffix(path, ".test") {
			continue // synthetic test-binary package ("path.test"); its imports
			// duplicate the real package and would false-positive (test binaries
			// legitimately import os etc.). Real external test packages keep
			// their "_test" ImportPath and are checked.
		}
		pkgs = append(pkgs, pkg)
	}
	return pkgs
}

func importStrings(pkg map[string]any, field string) []string {
	raw, ok := pkg[field].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func TestBoundaryImportRules(t *testing.T) {
	pkgs := goListJSON(t)
	violations := 0
	for _, pkg := range pkgs {
		path, _ := pkg["ImportPath"].(string)
		if !strings.HasPrefix(path, modulePath) {
			continue
		}
		scope := scopeOf(path)
		// Production imports and test imports obey the same rules: a smuggled
		// dependency in a _test.go file would be just as real. XTestImports
		// covers external test packages (package foo_test), which only appear
		// with `go list -test`.
		imports := append(importStrings(pkg, "Imports"), importStrings(pkg, "TestImports")...)
		imports = append(imports, importStrings(pkg, "XTestImports")...)
		for _, imp := range imports {
			if why := violation(path, scope, imp); why != "" {
				t.Error(why)
				violations++
			}
		}
	}
	if violations > 0 {
		t.Fatalf("boundary gate: %d violation(s); direction is cmd → app → domain, adapters implement app ports and are wired by cmd", violations)
	}
}

// violation returns a human-readable reason when imp breaks the rules for the
// given scope, or "" when the import is allowed. Factored out so the matching
// rules themselves are unit-testable in both directions.
func violation(path, scope, imp string) string {
	for _, bad := range forbidden[scope] {
		if imp == bad || strings.HasPrefix(imp, bad+"/") {
			return joinReason(path, scope, imp, "forbidden dependency")
		}
	}
	if scope == "adapters" && strings.HasPrefix(imp, modulePath+"/internal/adapters/") && imp != path {
		return joinReason(path, scope, imp, "adapter imports another adapter")
	}
	for _, marker := range crossProduct {
		if strings.Contains(imp, marker) {
			return joinReason(path, scope, imp, "cross-product dependency")
		}
	}
	return ""
}

func joinReason(path, scope, imp, why string) string {
	return path + " (" + scope + ") imports " + imp + ": " + why
}

func TestBoundaryTransitiveCrossProduct(t *testing.T) {
	// Direct imports are covered above; this walks the whole dependency graph
	// (go list -deps) so a transitive product dependency cannot hide either.
	out, err := exec.Command("go", "list", "-deps", "./...").Output()
	if err != nil {
		t.Fatalf("go list -deps ./...: %v", err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		for _, marker := range crossProduct {
			if strings.Contains(line, marker) {
				t.Errorf("dependency graph contains cross-product package %q", line)
			}
		}
	}
}

func TestBoundaryNoLocalReplace(t *testing.T) {
	// The module must build from go.sum alone: a local replace pointing at
	// sibling product source would silently break a fresh clone.
	out, err := exec.Command("go", "mod", "edit", "-json").Output()
	if err != nil {
		t.Fatalf("go mod edit -json: %v", err)
	}
	var mod struct {
		Replace []struct {
			Old struct{ Path string }
			New struct {
				Path    string
				Version string
			}
		}
	}
	if err := json.Unmarshal(out, &mod); err != nil {
		t.Fatalf("decode go.mod: %v", err)
	}
	for _, r := range mod.Replace {
		t.Errorf("go.mod carries replace %q => %q; idea-editor must have none (go.work is workspace-local and not committed)", r.Old.Path, r.New.Path)
	}
}

// The matcher rules in both directions: what must fail and what must stay
// allowed. Without these the gate could silently rot into a test that can
// never fail.
func TestViolationRules(t *testing.T) {
	const dom = modulePath + "/internal/domain/watch"
	const app = modulePath + "/internal/app/projectindex"
	const adp = modulePath + "/internal/adapters/localfs"
	const adpEvents = modulePath + "/internal/adapters/wailevents"

	mustFail := []struct{ path, scope, imp string }{
		{dom, "domain", "github.com/wailsapp/wails/v3/pkg/application"},
		{dom, "domain", "github.com/fsnotify/fsnotify"},
		{dom, "domain", "os"},
		{dom, "domain", "io/fs"},
		{dom, "domain", "github.com/example/idea-editor/internal/app/projectindex"},
		{dom, "domain", "github.com/example/idea-editor/internal/adapters/localfs"},
		{dom, "domain", "github.com/Ben-guanzhi/dbcore"},
		{app, "app", "github.com/fsnotify/fsnotify"},
		{app, "app", "github.com/example/idea-editor/internal/adapters/localfs"},
		{adp, "adapters", "github.com/example/idea-editor/internal/app/projectindex"},
		{adp, "adapters", adpEvents},
		{adp, "adapters", "github.com/Ben-guanzhi/host-sdk"},
	}
	for _, c := range mustFail {
		if violation(c.path, c.scope, c.imp) == "" {
			t.Errorf("violation(%s, %s, %s) = allowed, want rejected", c.path, c.scope, c.imp)
		}
	}

	mustPass := []struct{ path, scope, imp string }{
		// Path arithmetic is not IO: the watch rule may keep filepath.
		{dom, "domain", "path/filepath"},
		// Adapters exist to bind implementations.
		{adp, "adapters", "github.com/fsnotify/fsnotify"},
		{adpEvents, "adapters", "github.com/wailsapp/wails/v3/pkg/application"},
		// An adapter importing itself is not "another adapter".
		{adp, "adapters", adp},
		// Transport (root main) wires everything by design.
		{modulePath, "transport", "github.com/example/idea-editor/internal/app/projectindex"},
		{modulePath, "transport", "github.com/wailsapp/wails/v3/pkg/application"},
	}
	for _, c := range mustPass {
		if why := violation(c.path, c.scope, c.imp); why != "" {
			t.Errorf("violation(%s, %s, %s) = %q, want allowed", c.path, c.scope, c.imp, why)
		}
	}
}
