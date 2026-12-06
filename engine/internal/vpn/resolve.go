package vpn

import (
	"log"
	"time"
)

const (
	resolveSwitchInterval = 10 * time.Minute
	resolveHostCooldown   = 30 * time.Minute
)

type resolveStreak struct {
	failures int
	switched time.Time
}

// ResolveOutcome records the result against the start that served the page.
// It returns whether the link needs another resolve after this path comes up.
func (t *Tunnels) ResolveOutcome(path string, gen int, host string, success, failure bool, now time.Time) (retry bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	te := t.tunnels[path]
	if te == nil || te.slot <= 1 || te.prov != provider(t.pia) {
		return false
	}
	if t.upLocked(path) == nil || te.gen != gen {
		return true
	}
	if host == "" {
		return false
	}
	streak := te.resolveFailures[host]
	if success {
		streak.failures = 0
		if now.Sub(streak.switched) >= resolveHostCooldown {
			delete(te.resolveFailures, host)
		} else {
			te.resolveFailures[host] = streak
		}
		return false
	}
	if !failure {
		return false
	}
	if te.resolveFailures == nil {
		te.resolveFailures = make(map[string]resolveStreak)
	}
	streak.failures++
	te.resolveFailures[host] = streak
	if streak.failures < 2 || now.Sub(te.lastResolveSwitch) < resolveSwitchInterval ||
		now.Sub(streak.switched) < resolveHostCooldown || !t.canRotateLocked(te) {
		return false
	}
	te.resolveFailures[host] = resolveStreak{switched: now}
	te.lastResolveSwitch = now
	te.resolveSwitchNote = "Switched server: resolves failed twice for " + host
	log.Printf("tunnel for %s: %s", te.logID(), te.resolveSwitchNote)
	te.failedServer, te.retryAt = te.server, time.Time{}
	t.stopLocked(te)
	return true
}

// A switch must leave a VPN path for running downloads and have an alternative
// server to try. The restart reserves its pick after the old device closes.
func (t *Tunnels) canRotateLocked(te *entry) bool {
	otherUp := false
	for path, other := range t.tunnels {
		if other != te && t.upLocked(path) != nil {
			otherUp = true
			break
		}
	}
	if !otherUp {
		return false
	}
	for _, region := range te.account.regions {
		if _, ok := t.pia.freeServerLocked(te, region, te.server); ok {
			return true
		}
	}
	return false
}

// ResolvePathWanted reports whether a path waiting to resolve again still
// has a usable interface and a configured tunnel.
func (t *Tunnels) ResolvePathWanted(path string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	te := t.tunnels[path]
	return te != nil && t.ifaces[te.ifaceID].Usable && t.ifaces[te.ifaceID].Binding != nil
}
