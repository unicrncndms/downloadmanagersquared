package engine

import (
	"log"
	"net/url"
	"strings"
	"time"

	"downloadmanagersquared/engine/internal/paths"
)

// finishResolve handles the outcome from either browser. An attempt can only
// consume its own request. Older extensions can still deliver links.
func (e *Engine) finishResolve(p resolvedParams, own, failed bool) error {
	key := p.ID + "|" + p.Iface
	e.mu.Lock()
	req, pending := e.resolves[key]
	if p.Attempt != "" && (!pending || p.Attempt != req.Attempt || own != req.Own) ||
		p.Attempt == "" && pending && !own && req.Own {
		e.mu.Unlock()
		return nil
	}
	delete(e.resolves, key)
	e.mu.Unlock()

	d, err := e.get(p.ID)
	if err != nil {
		return err
	}
	if failed {
		log.Printf("resolve failed %s via %s: %s", p.ID, p.Iface, p.Error)
	} else {
		log.Printf("resolved %s via %s", p.ID, p.Iface)
	}
	if p.Attempt != "" && paths.TunnelSlotOf(p.Iface) > 1 {
		page, _ := url.Parse(req.PageURL)
		host := ""
		if page != nil {
			host = strings.ToLower(strings.TrimSuffix(page.Hostname(), "."))
		}
		e.queue.WithListed(d, func() {
			d.FinishExtraResolve(p.Iface, req.run, p.URL, p.Cookie, p.Referer, p.Error, failed, func() bool {
				return e.vpn.ResolveOutcome(p.Iface, req.tunnelGen, host, !failed, failed && exitResolveFailure(p.Error), time.Now())
			}, func() bool {
				return e.vpn.ResolvePathWanted(p.Iface)
			})
		})
	} else if failed {
		d.ResolveFailed(p.Iface, p.Error)
	} else {
		d.SetResolved(p.Iface, p.URL, p.Cookie, p.Referer)
	}
	return nil
}

// The two resolvers report these when a page opened but yielded no usable link.
// Browser shutdown and setup errors are outside that set.
func exitResolveFailure(why string) bool {
	switch why {
	case "the resolver window was closed", "timed out", "nobody clicked through the page in time",
		"the captcha wasn't solved in time", "the site's link is not a web address",
		"the site started a download that is not a web address":
		return true
	}
	return false
}
