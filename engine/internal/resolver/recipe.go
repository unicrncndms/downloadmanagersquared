package resolver

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"downloadmanagersquared/engine/internal/atomicfile"
	"downloadmanagersquared/engine/internal/winutil"

	"golang.org/x/net/publicsuffix"
)

// The rules of extension/lib/recipe.js, route.js and ready.js the loop needs.
// The Firefox resolver keeps its own copy; recipe_test.go has the extension's
// cases, so the two stay in step.

// Step is one remembered click, as resolver-content.js describes it, and the
// wait before it in ms (from the page load or the previous click).
type Step struct {
	Tag      string `json:"tag"`
	ID       string `json:"id"`
	Text     string `json:"text"`
	Selector string `json:"selector"`
	Wait     int64  `json:"wait"`
}

// Recipe is how to get a host's download link: the clicks, and the wait from
// the last one to the download.
type Recipe struct {
	Steps        []Step `json:"steps"`
	DownloadWait int64  `json:"downloadWait"`
	Learned      int64  `json:"learned"`        // ms since 1970
	From         string `json:"from,omitempty"` // the browser it was learned in, e.g. "Firefox"
}

const (
	budgetSlack = 15 * time.Second
	readyWait   = 2 * time.Minute // a found button has to become clickable (ready.js READY_WAIT)
	replaySlack = time.Minute
	recordIdle  = 5 * time.Minute // without a click, page load or captcha change
	maxWindows  = 8               // per page host (ADR 0010)

	effectWait = 2 * time.Second // a click has to show an effect
	maxClicks  = 5               // per step, before asking for help
	popupGrace = 4 * time.Second // a new tab on another site has to start a download
	// After a page load during a captcha, how long the new page has to report
	// the captcha again before it counts as solved: longer than the page
	// script's CAPTCHA_GRACE (12 s) and the time to put the script in.
	captchaSettle = 15 * time.Second
)

func ms(n int64) time.Duration { return time.Duration(n) * time.Millisecond }

// budget: how long a step may take at most, twice its wait plus 15 s.
func budget(wait int64) time.Duration { return 2*ms(wait) + budgetSlack }

// replayTimeout: how long a whole replay may take.
func replayTimeout(r *Recipe) time.Duration {
	if r == nil {
		return budget(0) + replaySlack
	}
	sum := budget(r.DownloadWait) + replaySlack
	for _, s := range r.Steps {
		sum += budget(s.Wait)
	}
	return sum
}

// recorded is the recipe a recording leaves: the old recipe's first
// recordFrom steps, then the recorded ones.
func recorded(old *Recipe, recordFrom int, steps []Step, downloadWait int64, now time.Time) *Recipe {
	var kept []Step
	if old != nil {
		kept = old.Steps[:min(recordFrom, len(old.Steps))]
	}
	return &Recipe{Steps: append(append([]Step{}, kept...), steps...), DownloadWait: downloadWait, Learned: now.UnixMilli()}
}

// withMeasuredWaits: after a successful replay, the waits seen this time
// replace the recorded ones (a step not in measured was skipped).
func withMeasuredWaits(r *Recipe, steps map[int]int64, download int64, haveDownload bool) *Recipe {
	out := *r
	out.Steps = append([]Step{}, r.Steps...)
	for i := range out.Steps {
		if w, ok := steps[i]; ok {
			out.Steps[i].Wait = w
		}
	}
	if haveDownload {
		out.DownloadWait = download
	}
	return &out
}

// afterClick: what to do some time after the clicks-th click of a step, given
// the effects seen since. "done", "wait", "retry" or "giveUp".
func afterClick(effects map[string]bool, since time.Duration, clicks int) string {
	if effects["navigation"] || effects["newTab"] || effects["download"] || effects["nextStep"] {
		return "done"
	}
	if since < effectWait {
		return "wait"
	}
	if clicks < maxClicks {
		return "retry"
	}
	return "giveUp"
}

// popupVerdict: a tab a click opened is kept on the same site or when it
// started a download, closed when on another site past the grace, else waited on.
func popupVerdict(openerSite, site string, age time.Duration, download bool) string {
	if download || site == openerSite {
		return "keep"
	}
	if age >= popupGrace {
		return "close"
	}
	return "wait"
}

func hostOf(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return ""
	}
	return p.Hostname()
}

// siteOf: "same site", the name under the host's public suffix (evil.co.uk and
// good.co.uk are two); an IP address or a bare suffix is its own site.
func siteOf(u string) string { return Site(hostOf(u)) }

// Site is a host's registrable domain (an IP stays itself): two hosts are the
// same site when their Sites are equal.
func Site(host string) string {
	host = strings.ToLower(host) // publicsuffix wants lower case: EVIL.CO.UK would be the site "CO.UK"
	if net.ParseIP(host) != nil {
		return host
	}
	if s, err := publicsuffix.EffectiveTLDPlusOne(host); err == nil {
		return s
	}
	return host
}

// isWebPage: an absolute http or https address with a host.
func isWebPage(u string) bool {
	p, err := url.Parse(u)
	return err == nil && (p.Scheme == "http" || p.Scheme == "https") && p.Hostname() != ""
}

// Limits on what a page script or a client may put into a recipe: real ones
// are a few steps of a few words (the page script keeps a text to 80 characters).
const (
	maxMessage = 64 << 10 // a page script message
	maxSteps   = 100
	maxField   = 1024
	maxWaitMS  = int64(time.Hour / time.Millisecond)
)

// fits: the step is small enough to keep.
func (s Step) fits() bool {
	return len(s.Tag) <= maxField && len(s.ID) <= maxField && len(s.Text) <= maxField && len(s.Selector) <= maxField &&
		s.Wait >= 0 && s.Wait <= maxWaitMS
}

const chromiumRecipeSuffix = "~chromium"

func validRecipeHost(host string) bool {
	return host != "" && len(host) <= 253 && !strings.ContainsAny(host, "/\\?#@ ~") && strings.IndexFunc(host, unicode.IsControl) < 0
}

// RecipeKey returns the key for a landing-page host in the resolver's family,
// or an empty key if the host cannot have a recipe.
func RecipeKey(host string, chromium bool) string {
	if !validRecipeHost(host) {
		return ""
	}
	if chromium {
		return host + chromiumRecipeSuffix
	}
	return host
}

// validRecipe: key names a host and optionally the Chromium family, and rec is within the limits.
func validRecipe(key string, rec *Recipe) error {
	if !validRecipeHost(strings.TrimSuffix(key, chromiumRecipeSuffix)) {
		return errors.New("not a host name")
	}
	if len(rec.Steps) > 2*maxSteps || rec.DownloadWait < 0 || rec.DownloadWait > maxWaitMS {
		return errors.New("the recipe is too big or has a wait out of range")
	}
	for _, s := range rec.Steps {
		if !s.fits() {
			return errors.New("a step is too big or has a wait out of range")
		}
	}
	return nil
}

func isHTTP(u string) bool { return strings.HasPrefix(u, "http:") || strings.HasPrefix(u, "https:") }

// Recipes are kept in one file. Firefox's resolver uses the landing-page host
// as its key, and the engine's browser uses the host plus the Chromium suffix.
// Safe for concurrent use.
type Recipes struct {
	path string
	mu   sync.Mutex
	by   map[string]*Recipe
}

// maxRecipesFile bounds what OpenRecipes reads: the data folder's recipes.json
// can be planted, and real recipes are a few KiB each.
const maxRecipesFile = 4 << 20

// OpenRecipes reads path; a missing file is no recipes, one over maxRecipesFile an error.
func OpenRecipes(path string) (*Recipes, error) {
	r := &Recipes{path: path, by: map[string]*Recipe{}}
	b, err := atomicfile.ReadCapped(path, maxRecipesFile)
	if errors.Is(err, fs.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &r.by); err != nil {
		return nil, err
	}
	for h, rec := range r.by { // a null or out-of-range entry is no recipe
		if rec == nil || validRecipe(h, rec) != nil {
			delete(r.by, h)
		}
	}
	// Move older Chromium recipes in memory. The next Set saves the new keys
	// along with the change, through the usual atomic write.
	for h, rec := range r.by {
		if strings.HasSuffix(h, chromiumRecipeSuffix) || winutil.IsFirefoxName(rec.From) {
			continue
		}
		key := RecipeKey(h, true)
		if r.by[key] == nil {
			r.by[key] = rec
			delete(r.by, h)
		}
	}
	return r, nil
}

// Get is the recipe at key, nil when there is none. The caller must not change it.
func (r *Recipes) Get(key string) *Recipe {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.by[key]
}

// ErrTooManyRecipes is Set refusing a recipe that would make the file bigger than OpenRecipes reads.
var ErrTooManyRecipes = errors.New("too many recipes")

// Set keeps the recipe at key, nil removes it.
func (r *Recipes) Set(key string, rec *Recipe) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	old, had := r.by[key]
	if rec == nil {
		delete(r.by, key)
	} else if err := validRecipe(key, rec); err != nil {
		return err
	} else {
		r.by[key] = rec
		// The file must stay readable: OpenRecipes refuses one over maxRecipesFile
		// and the engine would start without any recipe.
		if b, err := json.Marshal(r.by); err != nil || len(b) > maxRecipesFile {
			if had {
				r.by[key] = old
			} else {
				delete(r.by, key)
			}
			return ErrTooManyRecipes
		}
	}
	if r.path == "" {
		return nil
	}
	return atomicfile.WriteJSON(r.path, r.by)
}

// ValidRecipeKey is whether key names a host (and optionally the Chromium family).
func ValidRecipeKey(key string) bool {
	return validRecipeHost(strings.TrimSuffix(key, chromiumRecipeSuffix))
}

// All is a copy of every recipe, by key.
func (r *Recipes) All() map[string]*Recipe {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]*Recipe, len(r.by))
	for h, rec := range r.by {
		out[h] = rec
	}
	return out
}

// Hosts returns the sorted recipe keys.
func (r *Recipes) Hosts() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.by))
	for h := range r.by {
		out = append(out, h)
	}
	sort.Strings(out)
	return out
}
