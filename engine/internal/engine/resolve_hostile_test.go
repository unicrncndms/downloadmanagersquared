package engine

import (
	"encoding/json"
	"strings"
	"testing"

	"downloadmanagersquared/engine/internal/resolver"
)

// A client's setRecipe is stored on the engine's disk and sent to every page:
// a hostile host or a huge recipe is refused, a null recipe forgets, none panics.
func TestSetRecipeRefusesHostileHostsAndHugeRecipes(t *testing.T) {
	t.Parallel()
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	x := connectExtension(t, e, fakeBrowserExe(t, "firefox.exe"), "Firefox UA")
	for _, c := range []struct {
		name string
		p    recipeParams
	}{
		{"empty host", recipeParams{Host: "", Recipe: &resolver.Recipe{Learned: 1}}},
		{"host with a slash", recipeParams{Host: "a.test/x", Recipe: &resolver.Recipe{Learned: 1}}},
		{"10^6 steps", recipeParams{Host: "a.test", Recipe: &resolver.Recipe{Steps: make([]resolver.Step, 1_000_000)}}},
		{"wait 2^62", recipeParams{Host: "a.test", Recipe: &resolver.Recipe{Steps: []resolver.Step{{Tag: "a", Wait: 1 << 62}}}}},
		{"1 MiB selector", recipeParams{Host: "a.test", Recipe: &resolver.Recipe{Steps: []resolver.Step{{Tag: "a", Selector: strings.Repeat("x", 1<<20)}}}}},
	} {
		raw, _ := json.Marshal(c.p)
		if _, err := e.Call(x.conn, "setRecipe", raw); err == nil {
			t.Errorf("%s: kept", c.name)
		}
	}
	if n := len(e.recipes.All()); n != 0 {
		t.Fatalf("%d recipes kept", n)
	}
	// A null recipe is a forget, even for a host that has none.
	if _, err := e.Call(x.conn, "setRecipe", json.RawMessage(`{"host":"a.test","recipe":null}`)); err != nil {
		t.Errorf("null recipe: %v", err)
	}
	if _, err := e.Call(x.conn, "setRecipe", json.RawMessage(`null`)); err != nil && !strings.Contains(err.Error(), "not a host") {
		t.Logf("null params: %v", err)
	}
}
