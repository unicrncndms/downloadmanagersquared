package engine

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"downloadmanagersquared/engine/internal/resolver"
)

// addPaused adds an HTTP download with a landing page from x's browser, paused
// so it touches no network.
func addPaused(t *testing.T, e *Engine, x *fakeExtension) string {
	t.Helper()
	raw, _ := json.Marshal(AddRequest{URL: "https://files.test/a.iso", PageURL: "https://site.test/get/a"})
	res, err := e.Call(x.conn, "add", raw)
	if err != nil {
		t.Fatal(err)
	}
	id := res.(map[string]string)["id"]
	if err := e.queue.Pause(id); err != nil {
		t.Fatal(err)
	}
	return id
}

func recordOffered(t *testing.T, e *Engine, id string) bool {
	t.Helper()
	e.updateSnapshot(0)
	for _, s := range e.Snapshot().Downloads {
		if s.ID == id {
			return s.Actions.RecordRecipe
		}
	}
	t.Fatalf("%s is not listed", id)
	return false
}

func call(t *testing.T, e *Engine, x *fakeExtension, method string, params any) {
	t.Helper()
	raw, _ := json.Marshal(params)
	if _, err := e.Call(x.conn, method, raw); err != nil {
		t.Fatalf("%s: %v", method, err)
	}
}

func TestRecordRecipeIsOfferedOnlyWhenTheResolverFamilyHasNoRecipe(t *testing.T) {
	t.Parallel()
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	e.own = &fakeOwn{}
	firefox := fakeBrowserExe(t, "firefox.exe")
	ff := connectExtension(t, e, firefox, "Firefox UA")
	id := addPaused(t, e, ff)
	no := false
	chrome := connectExtensionWith(t, e, helloParams{Browser: fakeBrowserExe(t, "chrome.exe"), Resolves: &no})
	chromeID := addPaused(t, e, chrome)
	chromiumKey := "site.test~chromium"

	if !recordOffered(t, e, id) || !recordOffered(t, e, chromeID) {
		t.Fatal("not offered for a site without a recipe")
	}
	call(t, e, ff, "setRecipe", recipeParams{Host: "site.test", Recipe: &resolver.Recipe{Learned: 1}})
	if recordOffered(t, e, id) {
		t.Fatal("still offered once the site has a recipe")
	}
	if !recordOffered(t, e, chromeID) {
		t.Fatal("a Firefox recipe prevented Chromium from learning")
	}
	call(t, e, chrome, "setRecipe", recipeParams{Host: chromiumKey, Recipe: &resolver.Recipe{Learned: 2}})
	if recordOffered(t, e, chromeID) {
		t.Fatal("still offered for Chromium once its recipe exists")
	}
	call(t, e, ff, "forgetRecipe", recipeParams{Host: "site.test"})
	if !recordOffered(t, e, id) || recordOffered(t, e, chromeID) {
		t.Fatal("forgetting Firefox's recipe did not leave learning offered only for Firefox")
	}
	e.Disconnected(ff.conn)
	if recordOffered(t, e, id) {
		t.Fatal("offered with the browser's extension not connected")
	}
}

// One store for every browser: a recipe a browser sends is kept with its name,
// every client hears of the change.
func TestRecipesAreKeptByTheEngineForEveryBrowser(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	e, err := open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	ff := connectExtension(t, e, fakeBrowserExe(t, "firefox.exe"), "")
	chrome := connectExtension(t, e, fakeBrowserExe(t, "chrome.exe"), "")

	call(t, e, ff, "setRecipe", recipeParams{Host: "a.test", Recipe: &resolver.Recipe{Steps: []resolver.Step{{Tag: "a", Text: "Go"}}, Learned: 100}})
	if !chrome.next("recipes", 2*time.Second) {
		t.Fatal("another browser didn't hear of the new recipe")
	}
	if r := e.recipes.Get("a.test"); r == nil || r.From != "firefox" {
		t.Fatalf("recipe %+v, want it marked as learned in firefox", r)
	}
	got, err := e.Call(nil, "recipes", nil)
	if err != nil || len(got.(map[string]*resolver.Recipe)) != 1 {
		t.Fatalf("recipes = %v, %v", got, err)
	}
	e.Shutdown()
	e2, err := open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e2.Shutdown()
	if e2.recipes.Get("a.test") == nil {
		t.Fatal("recipes lost across a restart")
	}
}

func TestRecordRecipeIsNotOfferedWhileAResolveRuns(t *testing.T) {
	t.Parallel()
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	firefox := fakeBrowserExe(t, "firefox.exe")
	ff := connectExtension(t, e, firefox, "")
	id := addPaused(t, e, ff)
	e.RequestResolve(id, "eth", "https://site.test/get/a", firefox)
	if recordOffered(t, e, id) {
		t.Fatal("offered while a resolve runs")
	}
	call(t, e, ff, "resolveFailed", resolvedParams{ID: id, Iface: "eth", Error: "x"})
	if !recordOffered(t, e, id) {
		t.Fatal("not offered once the resolve ended")
	}
}

func TestRecordRecipeSendsALearnResolveAndLeavesTheLinksAlone(t *testing.T) {
	t.Parallel()
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	firefox := fakeBrowserExe(t, "firefox.exe")
	ff := connectExtension(t, e, firefox, "")
	id := addPaused(t, e, ff)
	d, err := e.get(id)
	if err != nil {
		t.Fatal(err)
	}
	before := d.State().Links

	call(t, e, ff, "recordRecipe", idParams{ID: id})
	select {
	case raw := <-ff.resolves:
		var r resolveReq
		json.Unmarshal(raw, &r)
		if !r.Learn || r.ID != id || r.PageURL != "https://site.test/get/a" {
			t.Fatalf("resolve = %s, want a learn resolve of the landing page", raw)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the extension got no resolve")
	}
	if after := d.State().Links; !reflect.DeepEqual(before, after) {
		t.Fatalf("links changed: %v -> %v", before, after)
	}
	if len(e.resolves) != 0 {
		t.Fatal("a learn resolve is not a pending resolve")
	}
	if recordOffered(t, e, id) {
		t.Fatal("offered while the recording runs")
	}
	call(t, e, ff, "learnEnded", idParams{ID: id})
	if !recordOffered(t, e, id) {
		t.Fatal("not offered again after a recording that saved no recipe")
	}
}

func TestRecordRecipeNeedsTheBrowserRunning(t *testing.T) {
	t.Parallel()
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	ff := connectExtension(t, e, fakeBrowserExe(t, "firefox.exe"), "")
	id := addPaused(t, e, ff)
	e.Disconnected(ff.conn)
	raw, _ := json.Marshal(idParams{ID: id})
	if _, err := e.Call(ff.conn, "recordRecipe", raw); err == nil {
		t.Fatal("recordRecipe worked without the browser's extension")
	}
}

func TestStepBacksAreSharedByEveryBrowser(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	e, err := open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	ff := connectExtension(t, e, fakeBrowserExe(t, "firefox.exe"), "")
	chrome := connectExtension(t, e, fakeBrowserExe(t, "chrome.exe"), "")

	call(t, e, ff, "stepBacks", stepBacksParams{StepBacks: map[string]int{"a.test": 0}, Set: true})
	if !chrome.next("stepBacks", 2*time.Second) {
		t.Fatal("another browser didn't hear of the step-back")
	}
	// A browser's own from before only adds hosts the engine doesn't know.
	raw, _ := json.Marshal(stepBacksParams{StepBacks: map[string]int{"a.test": 1, "b.test": 2}})
	got, err := e.Call(chrome.conn, "stepBacks", raw)
	all, _ := got.(map[string]int)
	if err != nil || all["a.test"] != 0 || all["b.test"] != 2 {
		t.Fatalf("stepBacks = %v", all)
	}
	e.Shutdown()
	e2, err := open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e2.Shutdown()
	if n, ok := e2.stepBacks.m["b.test"]; !ok || n != 2 {
		t.Fatal("step-backs lost across a restart")
	}
}

// What the store writes, openStepBacks can read back: a caller can't grow the
// file past the read cap and so make the next start drop every learned site.
func TestStepBacksStayWithinWhatTheNextStartReads(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	e, err := open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	if _, err := e.addStepBacks(stepBacksParams{StepBacks: map[string]int{"keep.test": 1, "a b": 1, "": 1}}); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.stepBacks.m["a b"]; ok || len(e.stepBacks.m) != 1 {
		t.Fatalf("a key that is no host was kept: %v", e.stepBacks.m)
	}
	big := map[string]int{}
	for i := 0; len(big) < 20000; i++ {
		big[fmt.Sprintf("%s%d.test", strings.Repeat("a", 240), i)] = 1
	}
	if _, err := e.addStepBacks(stepBacksParams{StepBacks: big}); err == nil {
		t.Fatal("a store over the read cap was written")
	}
	if got := openStepBacks(dir); got.m["keep.test"] != 1 {
		t.Fatal("the learned sites are gone after the refused write")
	}
}

func TestRecordingCheckClearsRemovedDownload(t *testing.T) {
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	e.mu.Lock()
	e.ownLearning["removed"] = true
	e.mu.Unlock()
	if err := e.checkRecordingDownload("removed"); err == nil {
		t.Fatal("removed download accepted")
	}
	e.mu.Lock()
	_, kept := e.ownLearning["removed"]
	e.mu.Unlock()
	if kept {
		t.Fatal("removed download retained a recording")
	}
}

// setInterface keeps a map that is saved and sent to every client: an id that is
// no id, or the 257th connection, is refused.
func TestSetInterfaceRefusesWhatIsNoConnectionAndStopsGrowing(t *testing.T) {
	t.Parallel()
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	on := true
	for _, id := range []string{"", strings.Repeat("x", maxIfaceID+1)} {
		if _, err := e.setInterface(ifacePatch{ID: id, Enabled: &on}); err == nil {
			t.Fatalf("id of %d bytes was kept", len(id))
		}
	}
	var refused error
	for i := 0; i < maxIfaces+10 && refused == nil; i++ {
		_, refused = e.setInterface(ifacePatch{ID: fmt.Sprintf("{id-%d}", i), Enabled: &on})
	}
	if refused == nil {
		t.Fatal("the map grew without a limit")
	}
	e.mu.Lock()
	n := len(e.settings.Interfaces)
	e.mu.Unlock()
	if n > maxIfaces+len(e.ifaces)+1 {
		t.Fatalf("%d entries", n)
	}
}

// Two requests for new ids that both fit one place: only one is kept.
func TestSetInterfaceCapHoldsForRequestsAtOnce(t *testing.T) {
	t.Parallel()
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	on := true
	for i := 0; ; i++ {
		e.mu.Lock()
		n := len(e.settings.Interfaces)
		e.mu.Unlock()
		if n >= maxIfaces-1 {
			break
		}
		if _, err := e.setInterface(ifacePatch{ID: fmt.Sprintf("{fill-%d}", i), Enabled: &on}); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.setInterface(ifacePatch{ID: fmt.Sprintf("{race-%d}", i), Enabled: &on})
		}()
	}
	wg.Wait()
	e.mu.Lock()
	n := len(e.settings.Interfaces)
	e.mu.Unlock()
	if n > maxIfaces {
		t.Fatalf("%d entries, cap %d", n, maxIfaces)
	}
}
