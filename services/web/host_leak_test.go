package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"
)

// TestNoStaticHostLeak guards the recurring "c0 host shows up on c1" bug — the
// invite link (#216), the inbound webhook URL (#274), and the /about page were
// each a per-collective surface that read a server-wide scalar field holding the
// PRIMARY (c0) host/issuer instead of the request-scoped value.
//
// Per-collective output must go through the request helpers:
//
//	publicBaseURL    → publicBaseFor(r)
//	gatewayPublicURL → gatewayBaseFor(r)
//	issuer           → issuerFor(r)
//
// The scalar fields are legitimate ONLY in:
//   - collective_resolver.go — defines the helpers + the dev fallback.
//   - auth_oidc.go — the live OIDC flow: scalar as default, then per-request override.
//
// Any new selector access to these fields elsewhere fails here, pointing the
// author at the right helper — so there is no 4th instance to chase. Uses the AST
// (selector expressions only), so comments and field declarations don't trip it.
func TestNoStaticHostLeak(t *testing.T) {
	allow := map[string]bool{
		"collective_resolver.go": true,
		"auth_oidc.go":           true,
	}
	wantHelper := map[string]string{
		"publicBaseURL":    "publicBaseFor(r)",
		"gatewayPublicURL": "gatewayBaseFor(r)",
		"issuer":           "issuerFor(r)",
	}

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}
	fset := token.NewFileSet()
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || allow[name] {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if helper, bad := wantHelper[sel.Sel.Name]; bad {
				pos := fset.Position(sel.Pos())
				t.Errorf("%s:%d accesses the static primary-host field %q — render per-collective via %s instead (host-leak guard, #216/#274; see collective_resolver.go)",
					name, pos.Line, sel.Sel.Name, helper)
			}
			return true
		})
	}
}

// TestNoCollectiveIDFromQuery guards the public-page host-leak regression: a
// browser-facing web handler must never read the tenant from a client-supplied
// "collective_id" query/form param. The collective is the request host's,
// resolved by resolveCollective — reading it from the request would let a visitor
// view another tenant on the same host (the c0-on-c1 family, #216/#274). Web is
// the only browser-facing Go service; the gateway inbound-webhook and registry
// service APIs legitimately take the slug as a param and are out of scope here.
//
// Flags Query().Get / FormValue / PostFormValue with a literal "collective_id".
// Writing the slug onward (url.QueryEscape("collective_id")) is fine — web
// resolved it from the host first.
func TestNoCollectiveIDFromQuery(t *testing.T) {
	reader := map[string]bool{"Get": true, "FormValue": true, "PostFormValue": true}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}
	fset := token.NewFileSet()
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || !reader[sel.Sel.Name] || len(call.Args) != 1 {
				return true
			}
			lit, ok := call.Args[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING || lit.Value != `"collective_id"` {
				return true
			}
			pos := fset.Position(call.Pos())
			t.Errorf("%s:%d reads the tenant from a client-supplied \"collective_id\" param — resolve from the request host via collectiveCfgFrom(r.Context()).Slug instead (host-leak guard, #216/#274)",
				name, pos.Line)
			return true
		})
	}
}
