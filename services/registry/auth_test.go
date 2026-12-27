package main

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// registeredRoutes reads every pattern the registry registers on its router.
func registeredRoutes(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var routes []string
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) != 2 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || (sel.Sel.Name != "HandleFunc" && sel.Sel.Name != "Handle") {
				return true
			}
			if lit, ok := call.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
				pattern, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatal(err)
				}
				routes = append(routes, pattern)
			}
			return true
		})
	}
	return routes
}

var pathValue = regexp.MustCompile(`\{[^}]+\}`)

// servedWithoutToken reports whether the middleware passes a request that
// carries no Authorization header, and checks that it otherwise answers 401.
func servedWithoutToken(t *testing.T, method, path string) bool {
	t.Helper()
	a := &Authenticator{logger: discardLogger()}
	served := false
	h := a.Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served = true }))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	if !served && rec.Code != http.StatusUnauthorized {
		t.Errorf("%s %s: refused with %d, want 401", method, path, rec.Code)
	}
	return served
}

func TestMiddleware_TokenRequiredUnlessRouteListedPublic(t *testing.T) {
	routes := registeredRoutes(t)
	for _, pattern := range publicRoutes {
		if !slices.Contains(routes, pattern) {
			t.Errorf("public route %q is not registered", pattern)
		}
	}
	for _, pattern := range routes {
		method, path, ok := strings.Cut(pattern, " ")
		if !ok {
			t.Errorf("route %q is registered without a method", pattern)
			continue
		}
		path = pathValue.ReplaceAllString(path, "x1")
		want := slices.Contains(publicRoutes, pattern)
		if got := servedWithoutToken(t, method, path); got != want {
			t.Errorf("%s: served without a token = %v, want %v", pattern, got, want)
		}
	}
}

func TestMiddleware_PublicRouteIsPublicForItsMethodOnly(t *testing.T) {
	router := http.NewServeMux()
	for _, pattern := range registeredRoutes(t) {
		router.Handle(pattern, http.NotFoundHandler())
	}
	methods := []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}
	for _, pattern := range publicRoutes {
		_, path, _ := strings.Cut(pattern, " ")
		if path == "/health" {
			continue // the health probe is answered whatever the method
		}
		path = pathValue.ReplaceAllString(path, "x1")
		for _, method := range methods {
			// Another method on the same path may reach a different listed route.
			_, routed := router.Handler(httptest.NewRequest(method, path, nil))
			want := slices.Contains(publicRoutes, routed)
			if got := servedWithoutToken(t, method, path); got != want {
				t.Errorf("%s %s: served without a token = %v, want %v", method, path, got, want)
			}
		}
	}
}

func TestCallerFromContext(t *testing.T) {
	if got := callerFromContext(context.Background()); got != "" {
		t.Errorf("empty ctx: got %q, want empty", got)
	}
	ctx := context.WithValue(context.Background(), ctxKeyPartnerID, "p-123")
	if got := callerFromContext(ctx); got != "p-123" {
		t.Errorf("stamped ctx: got %q, want p-123", got)
	}
}

func TestCollectiveSlugFromContext(t *testing.T) {
	if got := collectiveSlugFromContext(context.Background()); got != "" {
		t.Errorf("empty ctx: got %q, want empty", got)
	}
	ctx := context.WithValue(context.Background(), ctxKeyCollectiveSlug, "c0")
	if got := collectiveSlugFromContext(ctx); got != "c0" {
		t.Errorf("stamped ctx: got %q, want c0", got)
	}
}

// TestMiddleware_HealthBypass verifies /health is served without auth.
func TestMiddleware_HealthBypass(t *testing.T) {
	a := &Authenticator{logger: discardLogger()}
	served := false
	h := a.Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served = true }))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if !served {
		t.Error("/health should bypass auth")
	}
}

// TestMiddleware_PublicPathNoHeader verifies public paths pass without a token.
func TestMiddleware_PublicPathNoHeader(t *testing.T) {
	a := &Authenticator{logger: discardLogger()}
	served := false
	h := a.Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served = true }))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/marketplace.json", nil))
	if !served {
		t.Error("public marketplace path should pass without Authorization header")
	}
}

// TestMiddleware_MissingHeaderNonPublic verifies a missing header on a protected path → 401.
func TestMiddleware_MissingHeaderNonPublic(t *testing.T) {
	a := &Authenticator{logger: discardLogger()}
	served := false
	h := a.Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served = true }))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/agents", nil))
	if served || rec.Code != http.StatusUnauthorized {
		t.Errorf("missing header on protected path: served=%v code=%d, want 401+unserved", served, rec.Code)
	}
}
