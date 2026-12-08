package routebuild

import (
	"go/ast"
	"go/parser"
	"go/token"
	"sort"
	"strconv"
	"testing"

	"github.com/yardbirdsax/twisty/internal/hostedauth"
)

// TestHostedPolicyCoversEveryRoute fails when a pattern is registered on the
// build mux without an explicit rule in hostedPolicy (default deny), or when a
// rule names a route that no longer exists.
func TestHostedPolicyCoversEveryRoute(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "server.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	registered := map[string]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || (sel.Sel.Name != "Handle" && sel.Sel.Name != "HandleFunc") {
			return true
		}
		lit, ok := call.Args[0].(*ast.BasicLit)
		if !ok {
			t.Errorf("mux pattern at %v must be a string literal", call.Pos())
			return true
		}
		p, _ := strconv.Unquote(lit.Value)
		registered[p] = true
		return true
	})
	if len(registered) == 0 {
		t.Fatal("found no mux registrations; the scan is broken")
	}
	var missing []string
	for p := range registered {
		if hostedPolicy[p] == hostedauth.RuleDeny {
			missing = append(missing, p)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("routes with no rule in hostedPolicy: %v", missing)
	}
	for p := range hostedPolicy {
		if _, auth := hostedauth.AuthRoutes[p]; !registered[p] && !auth {
			t.Errorf("hostedPolicy has a rule for unregistered route %q", p)
		}
	}
	for p, r := range hostedauth.AuthRoutes {
		if hostedPolicy[p] != r {
			t.Errorf("auth route %q lost its rule", p)
		}
	}
}

// TestHostedPublicSurface pins the public surface to the sign-in routes.
func TestHostedPublicSurface(t *testing.T) {
	var got []string
	for p, r := range hostedPolicy {
		if r == hostedauth.RulePublic {
			got = append(got, p)
		}
	}
	sort.Strings(got)
	want := []string{"GET /auth/callback", "GET /auth/login", "GET /login"}
	if len(got) != len(want) {
		t.Fatalf("public routes = %v, want %v", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("public routes = %v, want %v", got, want)
		}
	}
}
