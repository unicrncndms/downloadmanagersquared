package resolver

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAResolveForAPageThatIsNotAWebAddressFailsBeforeAnythingOpens(t *testing.T) {
	for _, page := range []string{
		"file:///C:/Windows/win.ini", "javascript:alert(1)", "chrome://settings", "about:blank",
		"data:text/html,x", "", "https://", "ftp://host.example/f", "//host.example/f",
	} {
		g := newRig(t)
		g.r.Request(req("d1", "wifi", page))
		g.sync()
		if got := g.said(); !strings.HasPrefix(got, "failed d1 wifi: ") {
			t.Errorf("%q: hooks said %q, want a failure", page, got)
		}
		if g.count("Target.createTarget") != 0 || g.count("Page.navigate") != 0 || g.starts != 0 {
			t.Errorf("%q: the browser was started or sent somewhere", page)
		}
	}
	// Loopback is a web address: it goes through the interface's proxy like any
	// (proxyBypassList <-loopback, browser_test.go), which decides what it reaches.
	g := newRig(t)
	g.r.Request(req("d1", "wifi", "http://127.0.0.1:8080/f"))
	if g.count("Target.createTarget") != 1 {
		t.Error("a loopback page was not opened through the proxy")
	}
}

func TestACaughtLinkThatIsNotAWebAddressIsNotReported(t *testing.T) {
	for _, u := range []string{"file:///C:/x.zip", "javascript:1", "blob:https://host.example/x", "ftp://cdn.example/f"} {
		g := newRig(t)
		recipeFor(g, "host.example", 1000)
		g.r.Request(req("d1", "wifi", "https://host.example/f"))
		g.load("tab1", "ctx1", "https://host.example/f")
		g.said()
		g.ev.Caught("tab1", Catch{URL: u})
		g.sync()
		if got := g.said(); !strings.HasPrefix(got, "failed d1 wifi") || strings.Contains(got, "resolved") {
			t.Errorf("%q: hooks said %q", u, got)
		}
	}
}

func TestCookiesForOtherHostsAreNotSet(t *testing.T) {
	t.Parallel()
	in := []Cookie{
		{Name: "ok", Domain: "host.example"},
		{Name: "dot", Domain: ".host.example"},
		{Name: "parent", Domain: ".example.com"},
		{Name: "url", URL: "https://host.example/"},
		{Name: "tld", Domain: ".com"},
		{Name: "tld2", Domain: "com"},
		{Name: "other", Domain: "evil.example"},
		{Name: "sub", Domain: "a.host.example"},
		{Name: "lookalike", Domain: "xhost.example"},
		{Name: "none"},
	}
	var got []string
	for _, c := range cookiesFor("host.example", in) {
		got = append(got, c.Name)
	}
	if strings.Join(got, ",") != "ok,dot,url" {
		t.Errorf("kept %v", got)
	}
	got = nil
	for _, c := range cookiesFor("www.example.com", in[2:3]) {
		got = append(got, c.Name)
	}
	if strings.Join(got, ",") != "parent" {
		t.Errorf("a parent domain's cookie was dropped: %v", got)
	}
}

// What the page script says goes through onMessage; none of it may panic,
// open a recipe or grow memory without bound.
func TestOnMessageIgnoresWhatItDoesNotExpect(t *testing.T) {
	g := newRig(t)
	g.r.Request(req("d1", "wifi", "https://host.example/f"))
	g.load("tab1", "ctx1", "https://host.example/f")
	g.said()
	big := strings.Repeat("x", 10<<20)
	for _, payload := range []string{
		"", "not json", "null", "[]", `{"resolver":false,"type":"skip"}`, `{"type":"skip"}`,
		`{"resolver":true,"type":"skip","index":` + strings.Repeat("9", 40) + `}`,
		`{"resolver":true,"type":"clicked","index":-1}`,
		`{"resolver":true,"type":"notFound","index":9223372036854775807}`,
		`{"resolver":true,"type":"notFound","index":-9223372036854775808}`,
		`{"resolver":true,"type":"notReady","index":2000000000,"kind":"a\u0000b\r\nc"}`,
		`{"resolver":true,"type":"nope"}`,
		`{"resolver":true,"type":"recorded","step":{"text":"` + big + `"}}`,
	} {
		for _, tab := range []string{"tab1", "tab-of-no-job", ""} {
			g.r.onMessageLocked(tab, payload)
		}
	}
	g.sync()
	if got := g.said(); strings.Contains(got, "resolved") {
		t.Errorf("hooks said %q", got)
	}
}

func (r *Resolver) onMessageLocked(tab, payload string) {
	r.lock()
	defer r.unlock()
	r.onMessage(tab, payload)
}

func TestRecordedStepsAreCappedBeforeTheyReachTheRecipe(t *testing.T) {
	g := newRig(t)
	g.r.Request(req("d1", "wifi", "https://host.example/f"))
	g.load("tab1", "ctx1", "https://host.example/f")
	g.said()
	// A step of 10 MB text, and one that fits but is over the field limit.
	g.msg("tab1", map[string]any{"type": "recorded", "step": map[string]any{"tag": "a", "text": strings.Repeat("x", 10<<20)}})
	g.msg("tab1", map[string]any{"type": "recorded", "step": map[string]any{"tag": "a", "text": strings.Repeat("x", maxField+1)}})
	for i := 0; i < 100_000; i++ {
		b, _ := json.Marshal(map[string]any{"resolver": true, "type": "recorded", "step": map[string]any{"tag": "a", "id": fmt.Sprint(i)}})
		g.ev.Message("tab1", string(b))
	}
	g.sync()
	g.r.lock()
	n := len(g.r.byTab["tab1"].recorded)
	g.r.unlock()
	if n != maxSteps {
		t.Fatalf("%d steps kept, want the cap %d", n, maxSteps)
	}
	g.ev.Caught("tab1", Catch{URL: "https://cdn.example/f.zip"})
	g.sync()
	if rec := g.r.Recipes.Get(RecipeKey("host.example", true)); rec == nil || len(rec.Steps) != maxSteps {
		t.Fatalf("recipe %+v", rec)
	}
}

func TestRecordedInReplayModeIsIgnored(t *testing.T) {
	g := newRig(t)
	recipeFor(g, "host.example", 1000)
	g.r.Request(req("d1", "wifi", "https://host.example/f"))
	g.load("tab1", "ctx1", "https://host.example/f")
	g.msg("tab1", map[string]any{"type": "recorded", "step": map[string]any{"tag": "a"}})
	g.r.lock()
	n := len(g.r.byTab["tab1"].recorded)
	g.r.unlock()
	if n != 0 {
		t.Fatalf("%d steps recorded in a replay", n)
	}
}

// A selector from a recipe goes into the page script as data (JSON in
// __dmsDeliver(...)), never as code: a hostile one stays inside a string.
func TestAReplayedSelectorIsDataNotCode(t *testing.T) {
	g := newRig(t)
	hostile := `"));alert(1);//` + "\u2028" + `'</script>`
	g.r.Recipes.Set(RecipeKey("host.example", true), &Recipe{DownloadWait: 5000, Steps: []Step{{Tag: "button", Selector: hostile, Wait: 1000}}})
	g.r.Request(req("d1", "wifi", "https://host.example/f"))
	g.load("tab1", "ctx1", "https://host.example/f")
	e := g.f.last("Runtime.evaluate")
	js, _ := e.params["expression"].(string)
	arg := strings.TrimSuffix(strings.TrimPrefix(js, "__dmsDeliver("), ")")
	var m map[string]any
	if json.Unmarshal([]byte(arg), &m) != nil {
		t.Fatalf("the argument is not one JSON value: %s", js)
	}
	if s, _ := m["step"].(map[string]any); s["selector"] != hostile {
		t.Fatalf("the selector did not arrive as it was: %v", m)
	}
}

func TestARecipeFileWithNullOrHugeEntriesOpensClean(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "recipes.json")
	os.WriteFile(path, []byte(`{"null.example":null,"good.example":{"steps":[{"tag":"a","wait":5}],"downloadWait":1,"from":"Firefox"},
	"huge.example":{"steps":[{"tag":"a","wait":4611686018427387904}],"downloadWait":1},"":{"steps":[]},"a/b":{"steps":[]}}`), 0o600)
	r, err := OpenRecipes(path)
	if err != nil {
		t.Fatal(err)
	}
	if h := strings.Join(r.Hosts(), ","); h != "good.example" {
		t.Errorf("hosts %q, want only good.example", h)
	}
	if r.Get("null.example") != nil {
		t.Error("a null entry is a recipe")
	}
	if len(r.All()) != 1 {
		t.Errorf("All has %d entries", len(r.All()))
	}
}

func TestSetRefusesWhatIsHostileOrHuge(t *testing.T) {
	t.Parallel()
	r, _ := OpenRecipes("")
	many := make([]Step, 10_000)
	for _, c := range []struct {
		name, host string
		rec        *Recipe
	}{
		{"10^6 steps", "h.example", &Recipe{Steps: make([]Step, 1_000_000)}},
		{"many steps", "h.example", &Recipe{Steps: many}},
		{"wait 2^62", "h.example", &Recipe{Steps: []Step{{Tag: "a", Wait: 1 << 62}}}},
		{"download wait 2^62", "h.example", &Recipe{DownloadWait: 1 << 62}},
		{"negative wait", "h.example", &Recipe{Steps: []Step{{Tag: "a", Wait: -1}}}},
		{"1 MiB selector", "h.example", &Recipe{Steps: []Step{{Tag: "a", Selector: strings.Repeat("x", 1<<20)}}}},
		{"empty host", "", &Recipe{}},
		{"host with a slash", "h.example/x", &Recipe{}},
		{"host with a newline", "h.example\n", &Recipe{}},
		{"host with an embedded tilde", "h~chromium.example", &Recipe{}},
		{"host with two suffixes", "h.example~chromium~chromium", &Recipe{}},
		{"suffix without a host", "~chromium", &Recipe{}},
	} {
		if err := r.Set(c.host, c.rec); err == nil {
			t.Errorf("%s: kept", c.name)
		}
	}
	if len(r.All()) != 0 {
		t.Error("something was kept")
	}
	if err := r.Set("h.example", &Recipe{Steps: []Step{{Tag: "a", Text: "Free download", Wait: 3000}}, DownloadWait: 10000}); err != nil {
		t.Errorf("a real recipe: %v", err)
	}
}

// The file must stay under what OpenRecipes reads: a caller that adds recipes
// until it is over would make the engine start with none.
func TestRecipesStayWithinWhatTheNextStartReads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recipes.json")
	r, err := OpenRecipes(path)
	if err != nil {
		t.Fatal(err)
	}
	step := Step{Tag: "a", ID: strings.Repeat("i", maxField), Text: strings.Repeat("x", maxField), Selector: strings.Repeat("y", maxField)}
	rec := &Recipe{Steps: make([]Step, 2*maxSteps)} // the biggest a recipe may be: a few Sets fill the file
	for i := range rec.Steps {
		rec.Steps[i] = step
	}
	var refused error
	for i := 0; i < 100 && refused == nil; i++ {
		refused = r.Set(fmt.Sprintf("h%d.test", i), rec)
	}
	if refused == nil {
		t.Fatal("recipes grew without a limit")
	}
	if _, err := OpenRecipes(path); err != nil {
		t.Fatalf("the file the store wrote can't be read back: %v", err)
	}
}
