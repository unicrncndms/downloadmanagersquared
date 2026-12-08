package resolver

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// rig is a Resolver over a fake browser and a fake clock.
type rig struct {
	t      *testing.T
	r      *Resolver
	f      *fakeBrowser
	d      *Driver
	ev     Events
	starts int

	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer
	n      int // pages opened
	log    []string
}

type fakeTimer struct {
	at   time.Time
	f    func()
	dead bool
}

type fakeHandle struct{ done chan struct{} }

func (h *fakeHandle) Done() <-chan struct{} { return h.done }
func (h *fakeHandle) Close() {
	select {
	case <-h.done:
	default:
		close(h.done)
	}
}

func newRig(t *testing.T) *rig {
	g := &rig{t: t, now: time.Unix(1_700_000_000, 0)}
	g.f = &fakeBrowser{}
	ctxN := 0
	g.f.reply = func(m string, p map[string]any) (string, error) {
		switch m {
		case "Target.createBrowserContext":
			ctxN++
			return fmt.Sprintf(`{"browserContextId":"ctx%d"}`, ctxN), nil
		case "Target.createTarget":
			g.mu.Lock()
			g.n++
			id := fmt.Sprintf("tab%d", g.n)
			g.mu.Unlock()
			// The browser attaches it at once, as a real one does.
			g.d.event(ev("Target.attachedToTarget", "", map[string]any{"sessionId": "s-" + id, "targetInfo": map[string]any{"targetId": id, "type": "page", "browserContextId": p["browserContextId"]}}))
			return `{"targetId":"` + id + `"}`, nil
		case "Page.getFrameTree":
			return `{"frameTree":{"frame":{"id":"F"}}}`, nil
		case "Page.createIsolatedWorld":
			return `{"executionContextId":1}`, nil
		case "Browser.getWindowForTarget":
			return `{"windowId":1}`, nil
		}
		return "", nil
	}
	recipes, err := OpenRecipes(filepath.Join(t.TempDir(), "recipes.json"))
	if err != nil {
		t.Fatal(err)
	}
	g.r = &Resolver{
		Recipes: recipes,
		Idle:    time.Minute,
		Hooks: Hooks{
			Resolved: func(id, iface, attempt, url, cookie, ref string) {
				g.say("resolved %s %s %s cookie=%s referer=%s", id, iface, url, cookie, ref)
			},
			Failed:        func(id, iface, attempt, why string) { g.say("failed %s %s: %s", id, iface, why) },
			LearnEnded:    func(id, iface string) { g.say("learnEnded %s %s", id, iface) },
			SetPageURL:    func(id, u string) { g.say("pageURL %s %s", id, u) },
			LearnStepBack: func(id, u string) { g.say("stepBack %s %s", id, u) },
			RecipeHosts:   func(h []string) { g.say("hosts %s", strings.Join(h, ",")) },
			Notify:        func(title, _ string) { g.say("notify %s", title) },
		},
		now: func() time.Time { g.mu.Lock(); defer g.mu.Unlock(); return g.now },
		after: func(d time.Duration, f func()) func() {
			g.mu.Lock()
			defer g.mu.Unlock()
			ft := &fakeTimer{at: g.now.Add(d), f: f}
			g.timers = append(g.timers, ft)
			return func() { g.mu.Lock(); ft.dead = true; g.mu.Unlock() }
		},
	}
	g.r.Start = func(ev Events) (*Driver, Browser, error) {
		g.starts++
		g.ev = ev
		g.d = newDriver(ev)
		g.d.b = g.f
		return g.d, &fakeHandle{done: make(chan struct{})}, nil
	}
	was := pageScript
	t.Cleanup(func() { pageScript = was })
	pageScript = func() (string, error) { return prelude, nil }
	return g
}

func (g *rig) say(format string, a ...any) {
	g.mu.Lock()
	g.log = append(g.log, fmt.Sprintf(format, a...))
	g.mu.Unlock()
}

// said returns and clears what the hooks said.
func (g *rig) said() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	s := strings.Join(g.log, "\n")
	g.log = nil
	return s
}

// advance moves the clock, firing what falls due, in order.
func (g *rig) advance(d time.Duration) {
	g.mu.Lock()
	end := g.now.Add(d)
	g.mu.Unlock()
	for {
		g.mu.Lock()
		sort.SliceStable(g.timers, func(i, j int) bool { return g.timers[i].at.Before(g.timers[j].at) })
		var next *fakeTimer
		for _, ft := range g.timers {
			if !ft.dead && !ft.at.After(end) {
				next = ft
				break
			}
		}
		if next == nil {
			g.now = end
			g.mu.Unlock()
			return
		}
		next.dead = true
		if next.at.After(g.now) {
			g.now = next.at
		}
		g.mu.Unlock()
		next.f()
	}
}

// load attaches tab (once) and fires its navigation and load to url.
func (g *rig) load(tab, ctx, url string) {
	if g.d.session(tab) == "" {
		g.d.event(ev("Target.attachedToTarget", "", map[string]any{"sessionId": "s-" + tab, "targetInfo": map[string]any{"targetId": tab, "type": "page", "browserContextId": ctx}}))
	}
	g.d.event(ev("Page.frameNavigated", "s-"+tab, map[string]any{"frame": map[string]any{"id": "F", "url": url}}))
	g.d.event(ev("Page.loadEventFired", "s-"+tab, map[string]any{}))
	g.sync()
}

func (g *rig) msg(tab string, m map[string]any) {
	m["resolver"] = true
	b, _ := json.Marshal(m)
	g.ev.Message(tab, string(b))
	g.sync()
}

// sent is the last message the page script got, "" if none.
func (g *rig) sent() map[string]any {
	e := g.f.last("Runtime.evaluate")
	if e == nil {
		return nil
	}
	js, _ := e.params["expression"].(string)
	if !strings.HasPrefix(js, "__dmsDeliver(") {
		return nil
	}
	var m map[string]any
	json.Unmarshal([]byte(strings.TrimSuffix(strings.TrimPrefix(js, "__dmsDeliver("), ")")), &m)
	return m
}

func (g *rig) count(method string) int {
	g.f.mu.Lock()
	defer g.f.mu.Unlock()
	n := 0
	for _, c := range g.f.calls {
		if c.method == method {
			n++
		}
	}
	return n
}

func (g *rig) want(t *testing.T, want string) {
	t.Helper()
	if got := g.said(); got != want {
		t.Fatalf("hooks said:\n%s\nwant:\n%s", got, want)
	}
}

func req(id, iface, page string) Request {
	return Request{ID: id, Iface: iface, IfaceName: "Wi-Fi", PageURL: page, SocksPort: 4001}
}

func TestAFirstVisitRecordsTheRecipeAndReportsTheLink(t *testing.T) {
	g := newRig(t)
	firefox := &Recipe{From: "Firefox", Steps: []Step{{ID: "firefox"}}}
	if err := g.r.Recipes.Set("host.example", firefox); err != nil {
		t.Fatal(err)
	}
	g.r.Request(Request{ID: "d1", Iface: "wifi", IfaceName: "Wi-Fi", PageURL: "https://host.example/file/1", SocksPort: 4001,
		Cookies: []Cookie{{Name: "login", Value: "me", Domain: "host.example"}}, Pages: []string{"https://host.example/", "https://host.example/file/1"}})
	if c := g.f.last("Target.createTarget"); c.params["windowState"] != "normal" || c.params["url"] != "about:blank" {
		t.Fatalf("record opens shown, blank until attached: %v", c.params)
	}
	if c := g.f.last("Page.navigate"); c == nil || c.session != "s-tab1" || c.params["url"] != "https://host.example/file/1" {
		t.Fatal("the attached page was not sent to the landing page")
	}
	if c := g.f.last("Storage.setCookies"); c == nil || c.params["browserContextId"] != "ctx1" {
		t.Fatal("the user's login was not copied in")
	}
	g.want(t, "notify Show DMS² how to get the link")
	g.load("tab1", "ctx1", "https://host.example/file/1")
	if m := g.sent(); m["cmd"] != "record" || fmt.Sprint(m["pages"]) != "[https://host.example/ https://host.example/file/1]" || m["n"] != float64(1) {
		t.Fatalf("record message %v", m)
	}
	g.advance(3 * time.Second)
	g.msg("tab1", map[string]any{"type": "recorded", "step": map[string]any{"tag": "button", "text": "Free download"}})
	g.advance(30 * time.Second)
	g.msg("tab1", map[string]any{"type": "recorded", "step": map[string]any{"tag": "a", "id": "go"}})
	g.advance(10 * time.Second)
	g.ev.Caught("tab1", Catch{URL: "https://cdn.example/f.zip", Cookie: "s=1"})
	g.sync()
	g.want(t, "hosts host.example,host.example~chromium\nstepBack d1 https://host.example/file/1\nresolved d1 wifi https://cdn.example/f.zip cookie=s=1 referer=https://host.example/file/1")
	rec := g.r.Recipes.Get(RecipeKey("host.example", true))
	if rec == nil || len(rec.Steps) != 2 || rec.Steps[0].Wait != 3000 || rec.Steps[1].Wait != 30000 || rec.DownloadWait != 10000 {
		t.Fatalf("recipe %+v", rec)
	}
	if g.r.Recipes.Get("host.example") != firefox {
		t.Fatal("Chromium recording replaced the Firefox recipe")
	}
	if g.f.last("Target.closeTarget") == nil || g.f.last("Target.disposeBrowserContext") == nil {
		t.Fatal("the window and the context were left")
	}
	g.advance(2 * time.Minute)
	if g.d != nil && g.r.b != nil {
		t.Fatal("the browser stayed after Idle")
	}
}

// Without the browser's accent the record bar gets the default colours (the
// page script can't draw it without them); a page script that can't start
// recording leaves no recipe, so the next connection records again.
func TestRecordingWithoutAnAccentAndWithABrokenPageScript(t *testing.T) {
	g := newRig(t)
	g.r.Request(req("d1", "wifi", "https://host.example/f"))
	before := g.count("Runtime.evaluate")
	g.load("tab1", "ctx1", "about:blank") // the window's first page: nothing to drive
	if g.count("Runtime.evaluate") != before {
		t.Fatal("the page script was put into about:blank")
	}
	g.load("tab1", "ctx1", "https://host.example/f")
	tok, _ := g.sent()["tokens"].(map[string]any)
	if light, _ := tok["light"].(map[string]any); light["accent"] != "#1d4ed8" {
		t.Fatalf("record tokens %v, want the default accent", g.sent()["tokens"])
	}

	g2 := newRig(t)
	inner := g2.f.reply
	g2.f.reply = func(m string, p map[string]any) (string, error) {
		if js, _ := p["expression"].(string); m == "Runtime.evaluate" && strings.Contains(js, `"cmd":"record"`) {
			return `{"exceptionDetails":{"text":"Uncaught","exception":{"description":"TypeError: x"}}}`, nil
		}
		return inner(m, p)
	}
	g2.r.Request(req("d1", "wifi", "https://host.example/f"))
	g2.load("tab1", "ctx1", "https://host.example/f")
	g2.ev.Caught("tab1", Catch{URL: "https://cdn.example/f.zip"})
	g2.sync()
	if !strings.Contains(g2.said(), "resolved d1") {
		t.Fatal("the link was lost")
	}
	if rec := g2.r.Recipes.Get(RecipeKey("host.example", true)); rec != nil {
		t.Fatalf("saved %+v from a recording that never watched", rec)
	}
}

func recipeFor(g *rig, host string, waits ...int64) {
	rec := &Recipe{DownloadWait: 5000}
	for i, w := range waits {
		rec.Steps = append(rec.Steps, Step{Tag: "button", ID: fmt.Sprintf("b%d", i), Wait: w})
	}
	g.r.Recipes.Set(RecipeKey(host, true), rec)
}

func TestAReplayClicksStepByStepMinimizedAndKeepsTheWaitsItSaw(t *testing.T) {
	g := newRig(t)
	firefox := &Recipe{From: "Firefox", Steps: []Step{{ID: "different", Wait: 9000}}, DownloadWait: 8000}
	if err := g.r.Recipes.Set("host.example", firefox); err != nil {
		t.Fatal(err)
	}
	recipeFor(g, "host.example", 1000, 2000)
	g.r.Request(req("d1", "wifi", "https://host.example/f"))
	if c := g.f.last("Target.createTarget"); c.params["left"] != float64(hidden.Left) && c.params["left"] != hidden.Left {
		t.Fatalf("replay opens off the screen: %v", c.params)
	}
	g.load("tab1", "ctx1", "https://host.example/f")
	if m := g.sent(); m["cmd"] != "replay" || m["index"] != float64(0) || m["budget"] != float64(17000) {
		t.Fatalf("first step %v", m)
	}
	g.advance(1500 * time.Millisecond)
	g.msg("tab1", map[string]any{"type": "clicked", "index": 0})
	g.load("tab1", "ctx1", "https://host.example/f/2") // the click navigated
	if m := g.sent(); m["index"] != float64(1) {
		t.Fatalf("second step after the load: %v", m)
	}
	g.advance(2500 * time.Millisecond)
	g.msg("tab1", map[string]any{"type": "clicked", "index": 1})
	g.msg("tab1", map[string]any{"type": "effect", "kind": "nextStep", "index": 1})
	g.advance(4 * time.Second)
	g.ev.Caught("tab1", Catch{URL: "https://cdn/f.zip"})
	g.sync()
	g.want(t, "resolved d1 wifi https://cdn/f.zip cookie= referer=https://host.example/f/2")
	rec := g.r.Recipes.Get(RecipeKey("host.example", true))
	if rec.Steps[0].Wait != 1500 || rec.Steps[1].Wait != 2500 || rec.DownloadWait != 4000 {
		t.Fatalf("measured waits %+v", rec)
	}
	if got := g.r.Recipes.Get("host.example"); got != firefox || got.Steps[0].Wait != 9000 || got.DownloadWait != 8000 {
		t.Fatalf("Firefox recipe changed: %+v", got)
	}
}

func TestAStepOutOfTimeGetsTheWindowShownOnceThenAsksForHelp(t *testing.T) {
	g := newRig(t)
	recipeFor(g, "host.example", 1000)
	g.r.Request(req("d1", "wifi", "https://host.example/f"))
	g.load("tab1", "ctx1", "https://host.example/f")
	activations := g.count("Target.activateTarget")
	g.advance(18*time.Second + time.Millisecond) // budget(1000) + 1 s
	if g.count("Browser.setWindowBounds") == 0 || g.count("Target.activateTarget") != activations {
		t.Fatal("no second chance shown without focus")
	}
	if m := g.sent(); m["cmd"] != "replay" {
		t.Fatalf("the step was not sent again: %v", m)
	}
	g.advance(18*time.Second + time.Millisecond)
	if m := g.sent(); m["cmd"] != "record" {
		t.Fatalf("no switch to record: %v", m)
	}
	g.want(t, "notify DMS² needs a hand")
}

func TestACaptchaShowsTheWindowAndHoldsTheBudgetUntilSolved(t *testing.T) {
	g := newRig(t)
	recipeFor(g, "host.example", 1000)
	g.r.Request(req("d1", "wifi", "https://host.example/f"))
	g.load("tab1", "ctx1", "https://host.example/f")
	g.msg("tab1", map[string]any{"type": "captcha"})
	g.want(t, "notify DMS² needs you to solve a captcha")
	if g.count("Target.activateTarget") != 1 {
		t.Fatal("the captcha window was not brought to front")
	}
	if !g.d.captcha["tab1"] {
		t.Fatal("the captcha's page still blocks media and fonts")
	}
	g.advance(3 * time.Minute) // far past the step's budget
	if m := g.sent(); m["cmd"] != "replay" {
		t.Fatalf("the budget ran during the captcha: %v", m)
	}
	g.msg("tab1", map[string]any{"type": "notFound", "index": 0}) // the step's element is behind the captcha
	if m := g.sent(); m["cmd"] != "replay" {
		t.Fatalf("a step not found behind the captcha ended the replay: %v", m)
	}
	minimizes := g.count("Browser.setWindowBounds")
	g.msg("tab1", map[string]any{"type": "captchaDone"})
	if g.count("Browser.setWindowBounds") != minimizes+1 {
		t.Fatal("not minimized after the captcha")
	}
	if g.d.captcha["tab1"] {
		t.Fatal("media and fonts still fetched after the captcha")
	}
	if g.said() != "" {
		t.Fatal("something ended during the captcha")
	}
	g.advance(4 * time.Minute) // past the 5 minutes since the captcha came
	if s := g.said(); strings.Contains(s, "captcha wasn't solved") {
		t.Fatalf("the captcha idle timer outlived the captcha: %s", s)
	}
}

// A challenge page that reloads itself while a person solves it: the window
// is raised once and never moved, sized or minimized under them, and there is one
// notification. Only a page that reports no captcha in time counts as solved.
func TestACaptchaThatReloadsIsLeftAlone(t *testing.T) {
	// Recording: the window is the person's from the start.
	g := newRig(t)
	g.r.Request(req("d1", "wifi", "https://host.example/f"))
	g.load("tab1", "ctx1", "https://host.example/f")
	g.said()
	bounds, raised := g.count("Browser.setWindowBounds"), g.count("Target.activateTarget")
	for range 3 {
		g.msg("tab1", map[string]any{"type": "captcha"})
		g.load("tab1", "ctx1", "https://host.example/f")
		g.advance(6 * time.Second)
	}
	if g.count("Browser.setWindowBounds") != bounds || g.count("Target.activateTarget") != raised+1 {
		t.Fatal("the record window was not raised once without changing its bounds")
	}
	if s := g.said(); strings.Count(s, "solve a captcha") != 1 {
		t.Fatalf("notifications: %q, want one", s)
	}

	// Replaying: shown once for the captcha, then left alone until a page has none.
	g = newRig(t)
	recipeFor(g, "host.example", 1000)
	g.r.Request(req("d1", "wifi", "https://host.example/f"))
	g.load("tab1", "ctx1", "https://host.example/f")
	g.msg("tab1", map[string]any{"type": "captcha"})
	bounds = g.count("Browser.setWindowBounds")
	for range 3 {
		g.load("tab1", "ctx1", "https://host.example/f")
		g.advance(6 * time.Second)
		g.msg("tab1", map[string]any{"type": "captcha"})
	}
	if g.count("Browser.setWindowBounds") != bounds || g.count("Target.activateTarget") != 1 {
		t.Fatal("the captcha window was moved or minimized while the challenge reloaded")
	}
	g.load("tab1", "ctx1", "https://host.example/g")
	g.advance(16 * time.Second)
	if g.count("Browser.setWindowBounds") != bounds+1 {
		t.Fatal("not minimized once a page came without a captcha")
	}
}

func TestAClickThatOpensAnAdTabClosesItAndOneOnTheSameSiteIsFollowed(t *testing.T) {
	g := newRig(t)
	recipeFor(g, "host.example", 1000, 1000)
	g.r.Request(req("d1", "wifi", "https://host.example/f"))
	g.load("tab1", "ctx1", "https://host.example/f")
	g.msg("tab1", map[string]any{"type": "clicked", "index": 0})
	g.ev.Opened("ad", "tab1", "https://ads.example.net/x")
	g.sync()
	g.advance(popupGrace + time.Millisecond)
	if c := g.f.last("Target.closeTarget"); c == nil || c.params["targetId"] != "ad" {
		t.Fatal("the ad tab stayed")
	}
	g.ev.Closed("ad")
	g.sync()
	g.ev.Opened("tab2", "tab1", "https://dl.host.example/next")
	g.sync()
	g.load("tab2", "ctx1", "https://dl.host.example/next")
	if m := g.sent(); m["index"] != float64(1) {
		t.Fatalf("the job did not follow the same-site tab: %v", m)
	}
	g.ev.Caught("tab2", Catch{URL: "https://cdn/f"})
	g.sync()
	if s := g.said(); !strings.HasPrefix(s, "resolved d1 wifi https://cdn/f") {
		t.Fatalf("hooks %s", s)
	}
}

func TestAClickWithNoEffectIsRetriedThenTheRecipeIsRecordedAgainFromThatStep(t *testing.T) {
	g := newRig(t)
	recipeFor(g, "host.example", 1000, 1000)
	g.r.Request(req("d1", "wifi", "https://host.example/f"))
	g.load("tab1", "ctx1", "https://host.example/f")
	for i := 0; i < maxClicks; i++ {
		g.msg("tab1", map[string]any{"type": "clicked", "index": 0})
		g.advance(effectWait)
	}
	if m := g.sent(); m["cmd"] != "record" {
		t.Fatalf("no switch to record: %v", m)
	}
	g.want(t, "notify DMS² needs a hand")
	g.msg("tab1", map[string]any{"type": "recorded", "step": map[string]any{"tag": "a", "id": "new"}})
	g.ev.Caught("tab1", Catch{URL: "https://cdn/f"})
	g.sync()
	g.said()
	rec := g.r.Recipes.Get(RecipeKey("host.example", true))
	if len(rec.Steps) != 1 || rec.Steps[0].ID != "new" {
		t.Fatalf("recipe after recording from step 0: %+v", rec.Steps)
	}
}

func TestALearnJobSavesTheRecipeAndReportsNoLink(t *testing.T) {
	g := newRig(t)
	g.r.Request(Request{ID: "d1", Iface: "wifi", PageURL: "https://host.example/f", SocksPort: 4001, Learn: true})
	g.load("tab1", "ctx1", "https://host.example/f")
	g.msg("tab1", map[string]any{"type": "recorded", "step": map[string]any{"tag": "a"}})
	g.ev.Caught("tab1", Catch{URL: "https://cdn/f"})
	g.sync()
	g.want(t, "notify Show DMS² how to get the link\nhosts host.example~chromium\nstepBack d1 https://host.example/f\nlearnEnded d1 wifi")
	starts := g.starts
	g.r.Request(Request{ID: "d2", Iface: "wifi", PageURL: "https://host.example/g", SocksPort: 4001, Learn: true})
	g.want(t, "learnEnded d2 wifi")
	if g.starts != starts || g.count("Target.createTarget") != 1 {
		t.Fatal("a learn job for a host with a recipe opened something")
	}
}

func TestARealResolveDuringALearnJobMakesItReportItsLink(t *testing.T) {
	g := newRig(t)
	g.r.Request(Request{ID: "d1", Iface: "wifi", PageURL: "https://host.example/f", SocksPort: 4001, Learn: true})
	g.r.Request(req("d1", "wifi", "https://host.example/f"))
	g.load("tab1", "ctx1", "https://host.example/f")
	g.ev.Caught("tab1", Catch{URL: "https://cdn/f"})
	g.sync()
	if s := g.said(); !strings.Contains(s, "resolved d1 wifi https://cdn/f") || strings.Contains(s, "learnEnded") {
		t.Fatalf("hooks %s", s)
	}
}

func TestAnIdleRecordingAndAClosedWindowFail(t *testing.T) {
	g := newRig(t)
	g.r.Request(req("d1", "wifi", "https://host.example/f"))
	g.said()
	g.advance(recordIdle)
	g.want(t, "failed d1 wifi: nobody clicked through the page in time")

	g.r.Request(req("d2", "wifi", "https://other.example/f"))
	g.said()
	tab := fmt.Sprintf("tab%d", g.n)
	g.ev.Closed(tab)
	g.sync()
	g.want(t, "failed d2 wifi: the resolver window was closed")
}

func TestAtMostEightWindowsPerHostTheRestWait(t *testing.T) {
	g := newRig(t)
	recipeFor(g, "host.example", 1000)
	for _, iface := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i"} {
		g.r.Request(req("d1", iface, "https://host.example/f"))
	}
	if n := g.count("Target.createTarget"); n != 8 {
		t.Fatalf("%d windows for one host", n)
	}
	g.ev.Caught("tab1", Catch{URL: "https://cdn/1"})
	g.sync()
	if n := g.count("Target.createTarget"); n != 9 {
		t.Fatal("the waiting job did not start when a window ended")
	}
}

// d1 records and its first click is on another host: the recipe is for that
// host, and d2, which waited for d1 on the old host, must still start.
func TestAWaitingJobStartsWhenTheRecordingMovedToAnotherHost(t *testing.T) {
	g := newRig(t)
	g.r.Request(req("d1", "a", "https://host.example/f"))
	g.r.Request(req("d2", "b", "https://host.example/g"))
	if n := g.count("Target.createTarget"); n != 1 {
		t.Fatalf("%d windows, want 1: d2 waits", n)
	}
	g.said()
	g.load("tab1", "ctx1", "https://files.example/page")
	g.msg("tab1", map[string]any{"type": "recorded", "step": map[string]any{"tag": "a", "id": "go"}})
	g.ev.Caught("tab1", Catch{URL: "https://cdn/f"})
	g.sync()
	if n := g.count("Target.createTarget"); n != 2 {
		t.Fatalf("%d windows, want d2's started", n)
	}
}

// A click that worked ends its step's budget: a slow next page is not a step
// that failed.
func TestASlowPageAfterAWorkingClickDoesNotRunOutTheStepsBudget(t *testing.T) {
	g := newRig(t)
	recipeFor(g, "host.example", 0, 0)
	g.r.Request(req("d1", "wifi", "https://host.example/f"))
	g.load("tab1", "ctx1", "https://host.example/f")
	g.msg("tab1", map[string]any{"type": "clicked", "index": 0})
	g.msg("tab1", map[string]any{"type": "effect", "kind": "navigation", "index": 0})
	g.advance(budget(0) + 5*time.Second) // past step 0's budget, the new page not loaded yet
	g.r.mu.Lock()
	j := g.r.jobs[0]
	mode, minimized := j.mode, j.minimized
	g.r.mu.Unlock()
	if mode != "replay" || !minimized {
		t.Fatalf("mode %s, minimized %v: the finished step's budget ran out", mode, minimized)
	}
}

// A cancelled download's jobs close their windows without a word, and a job
// waiting on the same host takes the place.
func TestCancelEndsADownloadsJobsQuietly(t *testing.T) {
	g := newRig(t)
	recipeFor(g, "host.example", 1000)
	for _, iface := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		g.r.Request(req("d1", iface, "https://host.example/f"))
	}
	g.r.Request(req("d2", "a", "https://host.example/g")) // waits: eight windows for the host
	if n := g.count("Target.createTarget"); n != 8 {
		t.Fatalf("%d windows, want 8", n)
	}
	g.said()
	g.r.Cancel("d1")
	g.sync()
	if n := g.count("Target.closeTarget"); n != 8 {
		t.Fatalf("%d windows closed, want d1's eight", n)
	}
	if n := g.count("Target.createTarget"); n != 9 {
		t.Fatal("the waiting job did not start")
	}
	g.advance(10 * time.Minute)
	if s := g.said(); strings.Contains(s, "d1") {
		t.Fatalf("a hook fired for the cancelled download: %s", s)
	}
}

func TestADeadBrowserFailsItsJobsAndTheNextResolveStartsANewOne(t *testing.T) {
	g := newRig(t)
	g.r.Request(req("d1", "wifi", "https://host.example/f"))
	g.said()
	g.r.mu.Lock()
	h := g.r.b.(*fakeHandle)
	g.r.mu.Unlock()
	h.Close()
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if s := g.said(); s != "" {
			if s != "failed d1 wifi: the resolver browser closed" {
				t.Fatalf("hooks %s", s)
			}
			g.r.Request(req("d2", "wifi", "https://host.example/g"))
			if g.starts != 2 {
				t.Fatal("no new browser")
			}
			return
		}
	}
	t.Fatal("the job did not fail")
}

func TestADeadBrowserLeavesAWaitingJobRunningInANewOne(t *testing.T) {
	g := newRig(t)
	g.r.Request(req("d1", "wifi", "https://host.example/f"))
	g.r.Request(req("d2", "wifi", "https://host.example/g")) // waits for d1's recording
	g.said()
	g.r.mu.Lock()
	h := g.r.b.(*fakeHandle)
	g.r.mu.Unlock()
	h.Close()
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if s := g.said(); s != "" {
			if !strings.Contains(s, "failed d1 wifi: the resolver browser closed") || strings.Contains(s, "failed d2") {
				t.Fatalf("hooks %s", s)
			}
			g.r.mu.Lock()
			defer g.r.mu.Unlock()
			if g.starts != 2 || len(g.r.jobs) != 1 || g.r.jobs[0].id != "d2" || g.r.jobs[0].mode != "record" {
				t.Fatalf("starts %d, jobs %v: want d2 recording in a new browser", g.starts, g.r.jobs)
			}
			return
		}
	}
	t.Fatal("the job did not fail")
}

func TestTheRulesAgreeWithTheExtension(t *testing.T) {
	t.Parallel()
	if budget(0) != 15*time.Second || budget(1000) != 17*time.Second {
		t.Error("budget")
	}
	r := &Recipe{Steps: []Step{{Wait: 1000}, {Wait: 0}}, DownloadWait: 2000}
	if got := replayTimeout(r); got != 17*time.Second+15*time.Second+19*time.Second+time.Minute {
		t.Errorf("replayTimeout %v", got)
	}
	old := &Recipe{Steps: []Step{{ID: "a"}, {ID: "b"}, {ID: "c"}}}
	if got := recorded(old, 1, []Step{{ID: "x"}}, 7, time.UnixMilli(5)); len(got.Steps) != 2 || got.Steps[0].ID != "a" || got.Steps[1].ID != "x" || got.DownloadWait != 7 || got.Learned != 5 {
		t.Errorf("recorded %+v", got)
	}
	if got := withMeasuredWaits(r, map[int]int64{1: 300}, 0, false); got.Steps[0].Wait != 1000 || got.Steps[1].Wait != 300 || got.DownloadWait != 2000 || r.Steps[1].Wait != 0 {
		t.Errorf("withMeasuredWaits %+v (old %+v)", got, r)
	}
	if afterClick(map[string]bool{"newTab": true}, 0, 1) != "done" || afterClick(nil, time.Second, 1) != "wait" ||
		afterClick(nil, effectWait, 4) != "retry" || afterClick(nil, effectWait, 5) != "giveUp" {
		t.Error("afterClick")
	}
	if popupVerdict("a.com", "a.com", 0, false) != "keep" || popupVerdict("a.com", "b.com", time.Second, false) != "wait" ||
		popupVerdict("a.com", "b.com", popupGrace, false) != "close" || popupVerdict("a.com", "b.com", 0, true) != "keep" {
		t.Error("popupVerdict")
	}
	if siteOf("https://dl.host.example/x") != "host.example" || siteOf("bad url\x00") != "" {
		t.Error("siteOf")
	}
	if siteOf("https://evil.co.uk/") == siteOf("https://good.co.uk/") || siteOf("https://x.github.io/") == siteOf("https://y.github.io/") ||
		siteOf("https://www.good.co.uk/") != siteOf("https://cdn.good.co.uk/") || siteOf("http://10.0.0.1/") == siteOf("http://192.168.0.1/") ||
		siteOf("https://EVIL.CO.UK/") == siteOf("https://GOOD.CO.UK/") || siteOf("https://A.Good.co.uk/") != "good.co.uk" {
		t.Error("siteOf under a public suffix or an IP")
	}
}

func TestARecipeThatCantBeWrittenIsSaidSo(t *testing.T) {
	g := newRig(t)
	// The recipes' folder is a file, so every save fails.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "blocker"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	g.r.Recipes, _ = OpenRecipes(filepath.Join(dir, "recipes.json"))
	g.r.Recipes.path = filepath.Join(dir, "blocker", "recipes.json")
	g.r.Request(Request{ID: "d1", Iface: "wifi", IfaceName: "Wi-Fi", PageURL: "https://host.example/file/1", SocksPort: 4001,
		Pages: []string{"https://host.example/", "https://host.example/file/1"}})
	g.load("tab1", "ctx1", "https://host.example/file/1")
	g.advance(3 * time.Second)
	g.msg("tab1", map[string]any{"type": "recorded", "step": map[string]any{"tag": "button", "text": "Free download"}})
	g.advance(10 * time.Second)
	g.ev.Caught("tab1", Catch{URL: "https://cdn.example/f.zip", Cookie: "s=1"})
	g.sync()
	if got := g.said(); !strings.Contains(got, "notify DMS² could not save the clicks") {
		t.Fatalf("no word that the clicks were not saved:\n%s", got)
	}
	if g.r.Recipes.Get(RecipeKey("host.example", true)) == nil {
		t.Fatal("the recipe works until restart, so it is kept in memory")
	}
}

func TestRecipeFamiliesAreIndependentAcrossReopens(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "r.json")
	reopen := func() *Recipes {
		t.Helper()
		r, err := OpenRecipes(path)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	set := func(r *Recipes, key string, rec *Recipe) {
		t.Helper()
		if err := r.Set(key, rec); err != nil {
			t.Fatal(err)
		}
	}
	for _, forgotten := range []string{"h", "h~chromium"} {
		r := reopen()
		set(r, "h", &Recipe{From: "Firefox", Steps: []Step{{ID: "ff", Wait: 9}}})
		set(r, "h~chromium", &Recipe{From: "Google Chrome", Steps: []Step{{ID: "chrome", Wait: 12}}})
		r = reopen()
		if ff, chrome := r.Get("h"), r.Get("h~chromium"); ff == nil || chrome == nil || ff.Steps[0].ID != "ff" || chrome.Steps[0].ID != "chrome" {
			t.Fatalf("reopened Firefox %+v, Chromium %+v", ff, chrome)
		}
		set(r, forgotten, nil)
		r = reopen()
		if got := r.Hosts(); len(got) != 1 || got[0] == forgotten {
			t.Fatalf("forget %q left keys %v", forgotten, got)
		}
	}
}

func TestLegacyRecipesMoveOnlyWhenTheyHaveNoChromiumTwin(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "recipes.json")
	if err := os.WriteFile(path, []byte(`{
		"firefox.test":{"from":"Mozilla Firefox Developer Edition"},
		"librewolf.test":{"from":"librewolf"},
		"floorp.test":{"from":"Floorp Browser"},
		"waterfox.test":{"from":"Waterfox.exe"},
		"zen.test":{"from":"Zen Browser"},
		"chrome.test":{"from":"Google Chrome"},
		"edge.test":{"from":"Microsoft Edge"},
		"unknown.test":{},
		"both.test":{"from":"Chrome","learned":1},
		"both.test~chromium":{"from":"Edge","learned":2},
		"invalid-twin.test":{"from":"Chromium","learned":3},
		"invalid-twin.test~chromium":null
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := OpenRecipes(path)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"both.test", "both.test~chromium", "chrome.test~chromium", "edge.test~chromium",
		"firefox.test", "floorp.test", "invalid-twin.test~chromium", "librewolf.test", "unknown.test~chromium", "waterfox.test", "zen.test"}
	if got := r.Hosts(); !slices.Equal(got, want) {
		t.Fatalf("migrated keys %v, want %v", got, want)
	}
	if r.Get("both.test").Learned != 1 || r.Get("both.test~chromium").Learned != 2 || r.Get("invalid-twin.test~chromium").Learned != 3 {
		t.Fatal("migration lost a recipe or overwrote its Chromium twin")
	}
	if err := r.Set("chrome.test~chromium", nil); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenRecipes(path)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Get("chrome.test~chromium") != nil || reopened.Get("edge.test~chromium") == nil {
		t.Fatal("forget after migration did not persist independently")
	}
}

// sync waits until the events fired so far have been handled.
func (g *rig) sync() {
	g.r.mu.Lock()
	q := g.r.q
	g.r.mu.Unlock()
	if q == nil {
		return
	}
	done := make(chan struct{})
	q.post(func() { close(done) })
	<-done
}

func TestTheRecordBarGetsTheDownloadsPagesOnTheSite(t *testing.T) {
	g := newRig(t)
	g.r.Request(Request{ID: "d1", Iface: "wifi", IfaceName: "Wi-Fi", PageURL: "https://host.example/list", SocksPort: 4001,
		Pages: []string{"https://www.google.com/", "https://host.example/list", "https://host.example/item"}})
	g.load("tab1", "ctx1", "https://host.example/list")
	if m := g.sent(); m["cmd"] != "record" || fmt.Sprint(m["pages"]) != "[https://host.example/list https://host.example/item]" {
		t.Fatalf("record message %v", m)
	}
}

// A step whose button is found but not clickable yet (disabled until the page
// is ready) gets readyWait, not its recorded wait's budget (ankergames in Chrome).
func TestAFoundButtonGetsTimeToBecomeClickable(t *testing.T) {
	g := newRig(t)
	recipeFor(g, "host.example", 20)
	g.r.Request(req("d1", "wifi", "https://host.example/f"))
	g.load("tab1", "ctx1", "https://host.example/f")
	g.msg("tab1", map[string]any{"type": "notReady", "index": 0, "kind": "disabled"})
	g.advance(time.Minute) // far past budget(20 ms)
	if m := g.sent(); m["cmd"] != "replay" {
		t.Fatalf("gave up on a button the page was still readying: %v", m)
	}
}

// A step's text keeps the words that say which button it is, not a file's name.
func TestStepTextLeavesOutFileNames(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"Free Download":                      "Free Download",
		"Mafia.Definitive.Edition.part1.rar": "x.rar",
		"Download big file.iso (4.2 GB)":     "Download big x.iso (4.2 GB)",
	} {
		if got := stepText(in); got != want {
			t.Errorf("stepText(%q) = %q, want %q", in, got, want)
		}
	}
}

// A notFound for a step other than the current one (stale, or forged by the
// page) is ignored: a negative index used to move the replay before its first
// step, and sendStep indexed the recipe there and panicked the engine.
func TestANotFoundForAnotherStepIsIgnored(t *testing.T) {
	g := newRig(t)
	recipeFor(g, "host.example", 1000)
	g.r.Request(req("d1", "wifi", "https://host.example/f"))
	g.load("tab1", "ctx1", "https://host.example/f")
	for _, i := range []int{-5, -1, 7, 1 << 40} {
		g.msg("tab1", map[string]any{"type": "notFound", "index": i})
	}
	if m := g.sent(); m["cmd"] != "replay" {
		t.Fatalf("a forged notFound moved the replay: %v", m)
	}
	if g.said() != "" {
		t.Fatal("a forged notFound ended the job")
	}
}
