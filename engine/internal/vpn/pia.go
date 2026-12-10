package vpn

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"downloadmanagersquared/engine/internal/atomicfile"
	"downloadmanagersquared/engine/internal/netif"
	"downloadmanagersquared/engine/internal/paths"
	"downloadmanagersquared/engine/internal/pia"
	"downloadmanagersquared/engine/internal/tunnel"
	"downloadmanagersquared/engine/internal/winutil"
)

const (
	piaTokenLife       = 20 * time.Hour // PIA's tokens last 24
	piaRegionsLife     = 6 * time.Hour
	piaUnconfirmedLife = 2 * time.Minute
)

type unconfirmedRegistration struct {
	owner   *entry
	expires time.Time
}

// piaProvider is PIA, the provider of every interface's tunnel that has no
// imported config, once the user signs in. It makes a new config (and key) at
// each start, and forwards a port through its API.
type piaProvider struct {
	t             *Tunnels
	api           pia.API
	region        string                                                                 // the one the user picked, "" = the lowest latency
	rules         pia.Rules                                                              // the user's avoid and prefer lists, under t.mu
	acct          *account                                                               // nil: not signed in
	servers       map[*entry]pia.Server                                                  // held through start and device retirement, even after removal
	uncertain     map[string]unconfirmedRegistration                                     // by server CN
	legacyLatency sync.Mutex                                                             // slot 1's shared region measurements
	latencies     func(context.Context, []pia.Region, pia.Dial) map[string]time.Duration // nil: api.Latencies; a test stubs it
	extraLatency  sync.Mutex                                                             // share fallback measurements without blocking slot 1
	logins        sync.Mutex                                                             // one login at a time, so starts that come together share its token
}

// account is a PIA login and what it has learned.
type account struct {
	login          piaLogin
	refused        bool // the login was refused: wait for the user to save it again
	err            string
	token          string
	tokenAt        time.Time
	regions        []pia.Region
	regionsAt      time.Time
	region         pia.Region               // the one in use
	latency        map[string]time.Duration // each region's, for spreading tunnels (AutoRegion)
	latencyAt      time.Time
	extraLatencies map[string]latencySample
}

// AutoRegion is an interface's PIA region when its tunnel takes the nearest
// one no other tunnel is in (pia.Spread), so each gets its own exit IP.
const AutoRegion = "auto"

// piaLogin is what pia.dat holds, encrypted with DPAPI.
type piaLogin struct {
	User string `json:"user"`
	Pass string `json:"pass"`
}

// PIAView is PIA as the settings page shows it; never the login itself.
type PIAView struct {
	Configured bool   `json:"configured"`
	State      string `json:"state"` // "off", "connecting", "ok", "login-failed", "error"
	Error      string `json:"error,omitempty"`
	Region     string `json:"region,omitempty"`
}

func (*piaProvider) name() string         { return "pia" }
func (*piaProvider) typedPort(*entry) int { return 0 }  // PIA forwards its own
func (*piaProvider) lostHint() string     { return "" } // a new key each start: nothing to expire

// ready: with no login, or one PIA refused, PIA waits for the user. PIA's
// servers have IPv4 endpoints only, so an interface without IPv4 gets none.
func (p *piaProvider) ready(te *entry) bool {
	if te == nil { // whether to add tunnels at all
		return p.acct != nil && !p.acct.refused
	}
	if b := p.t.ifaces[te.ifaceID].Binding; b != nil && !b.Has4() {
		te.err = errPIANeedsIPv4
		return false
	}
	return p.acct != nil && !p.acct.refused
}

const errPIANeedsIPv4 = "PIA needs IPv4"

func (p *piaProvider) file() string { return filepath.Join(p.t.dir, "pia.dat") }

// load reads the saved login. One that can't be read is set aside.
func (p *piaProvider) load() error {
	b, err := os.ReadFile(p.file())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	var l piaLogin
	if err == nil {
		var plain []byte
		if plain, err = winutil.Unprotect(b); err == nil {
			err = json.Unmarshal(plain, &l)
		}
	}
	if err == nil && l.User == "" {
		err = errors.New("no user name")
	}
	if err != nil {
		log.Printf("PIA login unreadable, set aside: %v", err)
		setAside(p.file())
		return err
	}
	p.t.mu.Lock()
	p.acct = &account{login: l}
	p.t.mu.Unlock()
	return nil
}

// wantedLocked is the effective slot count after provider precedence.
func (p *piaProvider) wantedLocked(ifaceID string, i Iface) int {
	if p.acct == nil {
		return 0
	}
	if te := p.t.tunnels[paths.Tunnel(ifaceID)]; te != nil && te.prov != provider(p) {
		return 0
	}
	return paths.TunnelCount(i.PIATunnels)
}

// addWanted reconciles the configured slots. Only their individual start
// jobs open proxies or contact PIA.
func (p *piaProvider) addWanted() {
	t := p.t
	for _, te := range p.oursLocked() {
		i, present := t.ifaces[te.ifaceID]
		if !present || te.slot > p.wantedLocked(te.ifaceID, i) {
			t.removeEntryLocked(te)
		}
	}
	if !p.ready(nil) {
		return
	}
	for id, i := range t.ifaces {
		// Preserve the first tunnel's existing discovery behavior. Extra slots
		// are configured even while their interface is off.
		for slot := 1; slot <= p.wantedLocked(id, i); slot++ {
			if slot == 1 && (!i.Usable || i.Binding == nil) {
				continue
			}
			pathID := paths.TunnelSlot(id, slot)
			if t.tunnels[pathID] == nil {
				t.tunnels[pathID] = &entry{id: pathID, ifaceID: id, slot: slot, prov: p}
			}
		}
	}
}

func (p *piaProvider) firstNeedsServerLocked() bool {
	for _, te := range p.oursLocked() {
		if te.slot == 1 && te.starting && p.servers[te].CN == "" {
			return true
		}
	}
	return false
}

// ours are the interfaces with a PIA tunnel.
func (p *piaProvider) oursLocked() []*entry {
	var out []*entry
	for _, te := range p.t.tunnels {
		if te.prov == provider(p) {
			out = append(out, te)
		}
	}
	return out
}

// SetPIA saves a new login (or with user "" forgets PIA), and gives every
// interface without a .conf of its own a PIA tunnel.
func (t *Tunnels) SetPIA(user, pass string) error {
	p := t.pia
	t.importMu.Lock()
	defer t.importMu.Unlock()
	if user == "" {
		if err := os.Remove(p.file()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		t.mu.Lock()
		p.acct = nil
		for _, te := range p.oursLocked() {
			t.removeEntryLocked(te)
		}
		t.mu.Unlock()
		return nil
	}
	plain, _ := json.Marshal(piaLogin{user, pass})
	sealed, err := winutil.Protect(plain)
	if err != nil {
		return err
	}
	if err := atomicfile.Write(p.file(), sealed, 0o600); err != nil {
		return err
	}
	t.mu.Lock()
	p.acct = &account{login: piaLogin{user, pass}}
	for _, te := range p.oursLocked() {
		te.retryAt = time.Time{} // try the new login at once
		te.failedServer = ""
		if te.cancel != nil {
			te.cancel()
		}
	}
	t.mu.Unlock()
	t.sync(time.Now())
	return nil
}

// SetPIARegion picks PIA's region ("" = the lowest latency) and makes the PIA
// tunnels connect again.
func (t *Tunnels) SetPIARegion(region string) {
	p := t.pia
	t.mu.Lock()
	p.region = region
	if p.acct != nil {
		p.acct.region = pia.Region{}
	}
	for _, te := range p.oursLocked() {
		if t.ifaces[te.ifaceID].PIARegion != "" {
			continue // a region of its own: this setting isn't its
		}
		t.stopLocked(te)
		te.retryAt = time.Time{}
		te.failedServer = ""
	}
	t.mu.Unlock()
}

// SetPIARules sets which regions a tunnel that picks its own avoids or prefers.
// Tunnels already connected stay where they are: it counts at their next connect.
func (t *Tunnels) SetPIARules(r pia.Rules) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.pia.rules = r
	if t.pia.acct != nil {
		t.pia.acct.region = pia.Region{} // the region the first tunnel measured fastest is chosen again
	}
}

// pickRegion is the region for a tunnel that picks its own, in the order of the
// rules: a preferred region with a free place first, else any allowed one.
// pick chooses from one set of regions; preferred says it is the preferred set,
// which the pick may refuse (ok false) to let the allowed regions have a go.
func pickRegion(ru pia.Rules, regions []pia.Region, pick func(set []pia.Region, preferred bool) (pia.Region, bool)) (pia.Region, bool) {
	if pref := ru.Preferred(regions); len(pref) > 0 {
		if r, ok := pick(pref, true); ok {
			return r, true
		}
	}
	return pick(ru.Allowed(regions), false)
}

// config registers a new key for one interface, through that interface.
func (p *piaProvider) config(ctx context.Context, te *entry, b *netif.Binding) (tunnel.Config, func(*tunnel.Tunnel) forwarder, error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	a, regionID := te.account, te.region
	if a == nil {
		return tunnel.Config{}, nil, errors.New("PIA isn't set up")
	}
	var token string
	var region pia.Region
	var srv pia.Server
	var err error
	if te.slot == 1 {
		token, region, err = p.session(ctx, a, regionID, b, te)
		if err == nil {
			srv, err = p.reserveServer(ctx, te, region)
		}
	} else {
		token, srv, err = p.extraServer(ctx, a, te, b)
	}
	if err != nil {
		return tunnel.Config{}, nil, err
	}
	fwRegion := regionID
	if regionID == AutoRegion {
		fwRegion = region.ID
	}
	priv, pub, err := tunnel.GenerateKey()
	if err != nil {
		return tunnel.Config{}, nil, err
	}
	if ctx.Err() != nil {
		return tunnel.Config{}, nil, ctx.Err()
	}
	// Keep the reservation until an in-flight registration returns, even if
	// reconciliation removes the entry. AddKey has its own HTTP deadline.
	k, err := p.api.AddKey(context.WithoutCancel(ctx), b.DialContext, srv, token, pub)
	p.t.mu.Lock()
	if err == nil {
		delete(p.uncertain, srv.CN)
	} else {
		var uncertain *pia.UnconfirmedRegistration
		if p.t.tunnels[te.id] == te && errors.As(err, &uncertain) {
			// A pending registration can still take over a server after our
			// HTTP request has ended. Only this path may retry that server.
			if p.uncertain == nil {
				p.uncertain = make(map[string]unconfirmedRegistration)
			}
			p.uncertain[srv.CN] = unconfirmedRegistration{owner: te, expires: time.Now().Add(piaUnconfirmedLife)}
		}
		if te.slot == 1 && a.token == token {
			a.token = "" // maybe it expired early: log in again next time
		}
	}
	p.t.mu.Unlock()
	if err != nil {
		return tunnel.Config{}, nil, err
	}
	cfg, err := tunnel.ParseConf(k.Conf(priv, srv))
	if err != nil || te.slot > 1 {
		return cfg, nil, err
	}
	// PIA's README puts port forwarding on the server's address inside the
	// tunnel; its scripts use the server's own. Try both.
	var gws []pia.Server
	if k.ServerVIP != "" {
		gws = append(gws, pia.Server{IP: k.ServerVIP, CN: srv.CN})
	}
	gws = append(gws, srv)
	return cfg, func(tn *tunnel.Tunnel) forwarder {
		return &piaForwarder{p: p, id: te.ifaceID, tn: tn, b: b, region: fwRegion, forwards: region.PortForward, gateways: gws}
	}, nil
}

// regionForLocked is the PIA region an interface's tunnel uses: its own, else
// PIA's setting ("" = the lowest latency).
func (p *piaProvider) regionForLocked(ifaceID string) string {
	if r := p.t.ifaces[ifaceID].PIARegion; r != "" {
		return r
	}
	return p.region
}

// reserveServer picks a server of region for te that no other running tunnel
// holds. PIA gives an account one peer IP per server and routes it to the
// newest key, so a second tunnel on a server takes it from the first, which
// then reconnects and takes it back: neither keeps its peers. With every
// server held, te waits instead, retrying, until one is free or the user picks
// another region for its interface. Apart, each tunnel gets its own exit IP.
func (p *piaProvider) reserveServer(ctx context.Context, te *entry, region pia.Region) (pia.Server, error) {
	servers := region.WG()
	if len(servers) == 0 {
		return pia.Server{}, errors.New("PIA's region has no WireGuard server")
	}
	p.t.mu.Lock()
	defer p.t.mu.Unlock()
	if ctx.Err() != nil {
		return pia.Server{}, ctx.Err()
	}
	te.regionName = region.Name
	if srv, ok := p.freeServerLocked(te, region, ""); ok {
		p.holdLocked(te, region, srv)
		return srv, nil
	}
	// A first tunnel can reclaim a server from an extra, but must wait for
	// that device or registration to retire before registering its own key.
	for _, srv := range servers {
		if p.unconfirmedForOtherPathLocked(srv.CN, te) {
			continue
		}
		if other := p.holderLocked(srv); other != nil && other.slot > 1 && p.t.tunnels[other.id] == other {
			other.err = "A first VPN tunnel needs this PIA server. Trying another server."
			other.failedServer = srv.CN
			other.retryAt = time.Now().Add(tunnelRetry)
			p.t.stopLocked(other)
			return pia.Server{}, errors.New("waiting for an extra VPN tunnel to release a PIA server in " + region.Name)
		}
	}
	for _, srv := range servers {
		if p.unconfirmedForOtherPathLocked(srv.CN, te) {
			return pia.Server{}, errors.New("PIA did not confirm an earlier key registration in " + region.Name + ". Pick another region for this connection")
		}
	}
	taken := "PIA's only server in " + region.Name + " carries another connection's tunnel"
	if len(servers) > 1 {
		taken = fmt.Sprintf("PIA's %d servers in %s carry other connections' tunnels", len(servers), region.Name)
	}
	return pia.Server{}, errors.New(taken + ", and a server carries one tunnel at a time. Pick another region for this connection")
}

func (p *piaProvider) holderLocked(srv pia.Server) *entry {
	for te, held := range p.servers {
		// CN is the server identity published by PIA.
		if held.CN == srv.CN {
			return te
		}
	}
	return nil
}

func (p *piaProvider) freeServerLocked(te *entry, region pia.Region, skip string) (pia.Server, bool) {
	for _, s := range region.WG() {
		if s.CN != skip && !p.unconfirmedForOtherPathLocked(s.CN, te) && p.holderLocked(s) == nil {
			return s, true
		}
	}
	return pia.Server{}, false
}

func (p *piaProvider) unconfirmedForOtherPathLocked(server string, te *entry) bool {
	owner := p.uncertain[server].owner
	return owner != nil && owner != te
}

func (p *piaProvider) holdLocked(te *entry, region pia.Region, srv pia.Server) {
	p.servers[te] = srv
	te.regionName, te.server, te.serverRegion = region.Name, srv.CN, region.ID
}

type latencySample struct {
	binding *netif.Binding
	at      time.Time
	values  map[string]time.Duration
	empties int // empty results in a row, for the backoff
}

// emptyLife is how long an empty latency result is kept after its nth miss in
// a row: 5 s, 15 s, 60 s, then 5 min. A line that answers nothing is not
// probed (about 100 SYNs) again and again.
func emptyLife(empties int) time.Duration {
	steps := [...]time.Duration{tunnelFirstRetry, 15 * time.Second, time.Minute, 5 * time.Minute}
	return steps[min(max(empties, 1), len(steps))-1]
}

func (p *piaProvider) measureExtras(ctx context.Context, a *account, regions []pia.Region, ifaceID string, b *netif.Binding) map[string]time.Duration {
	p.extraLatency.Lock()
	defer p.extraLatency.Unlock()
	if ctx.Err() != nil {
		return nil
	}
	sample := a.extraLatencies[ifaceID]
	life := piaRegionsLife
	if len(sample.values) == 0 {
		life = emptyLife(sample.empties) // share a failed probe across the burst, then try again, ever later
	}
	if sample.binding != b || time.Since(sample.at) > life {
		empties := 0 // a new binding starts over
		if sample.binding == b {
			empties = sample.empties
		}
		measure := p.latencies
		if measure == nil {
			measure = p.api.Latencies
		}
		values := measure(ctx, regions, b.DialContext)
		if len(values) == 0 {
			empties++
		} else {
			empties = 0
		}
		sample = latencySample{binding: b, at: time.Now(), values: values, empties: empties}
		if a.extraLatencies == nil {
			a.extraLatencies = make(map[string]latencySample)
		}
		a.extraLatencies[ifaceID] = sample
	}
	return sample.values
}

// pickExtraRegion is the region for an extra tunnel among those with a free
// server. Latency only ranks them: a line whose probes all time out (a slow
// tether, many probes at once) must still get a server, so with no answer it
// takes the first free region, one no tunnel is in first under AutoRegion.
func pickExtraRegion(eligible []pia.Region, lat map[string]time.Duration, taken map[string]bool, auto bool) (pia.Region, bool) {
	var unused []pia.Region
	for _, r := range eligible {
		if !taken[r.ID] {
			unused = append(unused, r)
		}
	}
	if auto {
		if r, ok := pia.Nearest(unused, lat); ok {
			return r, true
		}
	}
	if r, ok := pia.Nearest(eligible, lat); ok {
		return r, true
	}
	if auto && len(unused) > 0 {
		return unused[0], true
	}
	if len(eligible) > 0 {
		return eligible[0], true
	}
	return pia.Region{}, false
}

var errFirstNeedsServer = errors.New("waiting for first VPN tunnels to reserve their PIA servers")

func (p *piaProvider) extraServer(ctx context.Context, a *account, te *entry, b *netif.Binding) (string, pia.Server, error) {
	token, regions, err := p.tokenAndRegions(ctx, a, b, false)
	if err != nil {
		return "", pia.Server{}, err
	}
	p.t.mu.Lock()
	if err := ctx.Err(); err != nil {
		p.t.mu.Unlock()
		return "", pia.Server{}, err
	}
	if p.firstNeedsServerLocked() {
		p.t.mu.Unlock()
		return "", pia.Server{}, errFirstNeedsServer
	}
	requested, skip := te.region, te.failedServer
	if requested == "" {
		requested = a.region.ID
	}
	for _, region := range regions {
		if region.ID == requested {
			if srv, ok := p.freeServerLocked(te, region, skip); ok {
				p.holdLocked(te, region, srv)
				te.failedServer = ""
				p.t.mu.Unlock()
				return token, srv, nil
			}
			break
		}
	}
	p.t.mu.Unlock()

	lat := p.measureExtras(ctx, a, regions, te.ifaceID, b)
	p.t.mu.Lock()
	defer p.t.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", pia.Server{}, err
	}
	if p.firstNeedsServerLocked() {
		return "", pia.Server{}, errFirstNeedsServer
	}
	var eligible []pia.Region
	for _, r := range regions {
		if _, ok := p.freeServerLocked(te, r, skip); ok {
			eligible = append(eligible, r)
		}
	}
	taken := make(map[string]bool)
	for other := range p.servers {
		taken[other.serverRegion] = true
	}
	auto := requested == AutoRegion
	if region, ok := pickRegion(p.rules, eligible, func(set []pia.Region, preferred bool) (pia.Region, bool) {
		r, ok := pickExtraRegion(set, lat, taken, auto)
		return r, ok && !(preferred && auto && taken[r.ID]) // every preferred region in use: an unused one beats a shared one
	}); ok {
		srv, _ := p.freeServerLocked(te, region, skip)
		p.holdLocked(te, region, srv)
		te.failedServer = ""
		return token, srv, nil
	}
	// Give a failed server a chance again on the next backed-off attempt.
	te.failedServer = ""
	if len(eligible) == 0 {
		return "", pia.Server{}, errors.New("no free PIA server for this VPN tunnel. Retrying")
	}
	return "", pia.Server{}, errors.New("no free PIA region answered for this VPN tunnel. Retrying")
}

const (
	pfRebind = 15 * time.Minute // PIA drops a port not bound again within this
	pfRetry  = time.Minute
	pfShown  = 20 * time.Minute // a bind older than this no longer counts as reachable
)

// piaForwarder is PIA's port forwarding for one start of a tunnel.
type piaForwarder struct {
	p        *piaProvider
	id       string
	tn       *tunnel.Tunnel
	b        *netif.Binding
	region   string       // the region its tunnel asked for
	forwards bool         // the region forwards ports
	gateways []pia.Server // where port forwarding answers inside the tunnel, best first
	sig      *pia.Signature
	fport    int // forwarded to the tunnel, 0 if none
	boundAt  time.Time
	tried    time.Time
	err      string
	busy     bool
}

// forward gets a port in a forwarding region, and binds it again every 15 minutes.
func (f *piaForwarder) forward(now time.Time) {
	if !f.forwards || f.busy {
		return
	}
	due := f.boundAt.IsZero() || now.Sub(f.boundAt) >= pfRebind
	if f.err != "" {
		due = now.Sub(f.tried) >= pfRetry
	}
	if !due {
		return
	}
	f.busy = true
	a, regionID := f.p.acct, f.region
	f.p.t.goJob(func() {
		err := f.bind(now, a, regionID)
		f.p.t.mu.Lock()
		defer f.p.t.mu.Unlock()
		f.busy, f.tried = false, now
		if err != nil {
			log.Printf("PIA port forwarding on %s: %v", f.id, err)
			f.err = err.Error()
		} else {
			f.err, f.boundAt = "", now
		}
	})
}

func (f *piaForwarder) port(now time.Time) (int, string) {
	switch {
	case !f.forwards:
		return f.fport, "outgoing"
	case f.fport != 0 && now.Sub(f.boundAt) < pfShown:
		return f.fport, "reachable"
	case f.err != "":
		return f.fport, "outgoing"
	}
	return f.fport, ""
}

// bind gets a signature if it has none (or it is about to expire), and binds its port.
func (f *piaForwarder) bind(now time.Time, a *account, regionID string) error {
	if a == nil {
		return errors.New("PIA isn't set up")
	}
	ctx, cancel := context.WithTimeout(f.p.t.ctx, 30*time.Second)
	defer cancel()
	f.p.t.mu.Lock()
	sig, gws := f.sig, f.gateways
	f.p.t.mu.Unlock()
	var lastErr error
	for _, gw := range gws {
		if sig == nil || now.After(sig.Expires.Add(-24*time.Hour)) {
			token, _, err := f.p.session(ctx, a, regionID, f.b, nil)
			if err != nil {
				return err
			}
			s, err := f.p.api.Signature(ctx, f.tn.DialContext, gw, token)
			if err != nil {
				lastErr = err
				continue
			}
			sig = &s
		}
		if err := f.p.api.BindPort(ctx, f.tn.DialContext, gw, *sig); err != nil {
			lastErr = err
			continue
		}
		f.p.t.mu.Lock()
		f.sig, f.fport = sig, sig.Port
		f.gateways = []pia.Server{gw} // the one that answers
		f.p.t.mu.Unlock()
		return nil
	}
	return lastErr
}

// login gets a token for a's login, unless a concurrent start has just got one:
// the token is kept on the account before the lock is released.
func (p *piaProvider) login(ctx context.Context, a *account, b *netif.Binding, login piaLogin, reportRefusal bool) (string, time.Time, error) {
	p.logins.Lock()
	defer p.logins.Unlock()
	t := p.t
	t.mu.Lock()
	token, tokenAt := a.token, a.tokenAt
	t.mu.Unlock()
	if token != "" && time.Since(tokenAt) <= piaTokenLife {
		return token, tokenAt, nil
	}
	tok, err := p.api.Token(ctx, b.HTTPClient(), login.User, login.Pass)
	now := time.Now()
	t.mu.Lock()
	defer t.mu.Unlock()
	if reportRefusal && errors.Is(err, pia.ErrLogin) && p.acct == a {
		a.refused, a.err = true, "PIA refused the username or password. Enter them again in settings."
	}
	if err != nil {
		return "", time.Time{}, err
	}
	if p.acct == a {
		a.token, a.tokenAt = tok, now
	}
	return tok, now, nil
}

// session is a valid token and the region to use, logging in and reading
// the server list when needed. te is the tunnel it is for, which AutoRegion
// keeps apart from the others (nil: none, for a token only).
func (p *piaProvider) tokenAndRegions(ctx context.Context, a *account, b *netif.Binding, reportRefusal bool) (string, []pia.Region, error) {
	t := p.t
	t.mu.Lock()
	token, tokenAt := a.token, a.tokenAt
	regions, regionsAt, login := a.regions, a.regionsAt, a.login
	t.mu.Unlock()
	now := time.Now()
	if token == "" || now.Sub(tokenAt) > piaTokenLife {
		var err error
		if token, _, err = p.login(ctx, a, b, login, reportRefusal); err != nil {
			return "", nil, err
		}
	}
	if regions == nil || now.Sub(regionsAt) > piaRegionsLife {
		r, err := p.api.Regions(ctx, b.HTTPClient())
		if err != nil {
			return "", nil, err
		}
		regions = r
		t.mu.Lock()
		if p.acct == a && !now.Before(a.regionsAt) {
			a.regions, a.regionsAt = regions, now
		}
		t.mu.Unlock()
	}
	return token, regions, nil
}

func (p *piaProvider) session(ctx context.Context, a *account, regionID string, b *netif.Binding, te *entry) (string, pia.Region, error) {
	token, regions, err := p.tokenAndRegions(ctx, a, b, true)
	if err != nil {
		return "", pia.Region{}, err
	}
	t := p.t
	t.mu.Lock()
	picked := a.region.ID
	t.mu.Unlock()
	find := func(id string) (region pia.Region) {
		for _, r := range regions {
			if r.ID == id {
				region = r
			}
		}
		return
	}
	region := find(regionID)
	if regionID == AutoRegion {
		r, err := p.spread(ctx, a, regions, b, te)
		if err != nil {
			return "", pia.Region{}, err
		}
		region = r
	}
	if region.ID == "" && regionID == "" {
		// Every interface uses the region the first one measured fastest.
		region = find(picked)
	}
	if region.ID == "" { // "" or gone: the lowest latency
		// Under the latency lock, so interfaces starting together probe once:
		// the later ones find the first one's pick stored.
		p.legacyLatency.Lock()
		t.mu.Lock()
		picked = a.region.ID
		t.mu.Unlock()
		if region = find(picked); region.ID == "" {
			t.mu.Lock()
			ru := p.rules
			t.mu.Unlock()
			var ferr error
			r, ok := pickRegion(ru, regions, func(set []pia.Region, _ bool) (pia.Region, bool) {
				r, err := p.api.Fastest(ctx, set, b.DialContext)
				ferr = err
				return r, err == nil
			})
			if !ok {
				p.legacyLatency.Unlock()
				if ferr == nil {
					ferr = errors.New("every PIA region is avoided")
				}
				return "", pia.Region{}, ferr
			}
			region = r
		}
		t.mu.Lock()
		if ctx.Err() == nil && p.acct == a {
			a.region = region
		}
		t.mu.Unlock()
		p.legacyLatency.Unlock()
	}
	t.mu.Lock()
	if ctx.Err() == nil && p.acct == a {
		a.err = ""
		if regionID == p.region {
			a.region = region
		}
	}
	t.mu.Unlock()
	return token, region, nil
}

// spread is the region for te under AutoRegion: the nearest (port forwarding
// first) that no other running PIA tunnel is in. Latencies are measured once
// per server list, under the latency lock so tunnels starting together probe once.
func (p *piaProvider) spread(ctx context.Context, a *account, regions []pia.Region, b *netif.Binding, te *entry) (pia.Region, error) {
	p.legacyLatency.Lock()
	defer p.legacyLatency.Unlock()
	p.t.mu.Lock()
	lat, at := a.latency, a.latencyAt
	p.t.mu.Unlock()
	if lat == nil || time.Since(at) > piaRegionsLife {
		lat = p.api.Latencies(ctx, regions, b.DialContext)
		if len(lat) > 0 { // an empty measurement (busy line) is not kept: the next start measures again
			p.t.mu.Lock()
			a.latency, a.latencyAt = lat, time.Now()
			p.t.mu.Unlock()
		}
	}
	p.t.mu.Lock()
	defer p.t.mu.Unlock()
	taken := map[string]bool{}
	for _, o := range p.oursLocked() {
		if o != te && o.slot == 1 && o.got != "" && (o.t != nil || o.starting) {
			taken[o.got] = true
		}
	}
	r, ok := pickRegion(p.rules, regions, func(set []pia.Region, preferred bool) (pia.Region, bool) {
		r, ok := pia.Spread(set, lat, taken)
		return r, ok && !(preferred && taken[r.ID]) // every preferred region in use: an unused one beats a shared one
	})
	if !ok {
		return pia.Region{}, errors.New("no PIA region answered")
	}
	if te != nil {
		te.got = r.ID // held while it starts, so the next tunnel takes another
	}
	return r, nil
}

// PIARegions lists PIA's regions for the settings page, through b, with how
// quickly each answers ("ms", left out where it didn't) and where it is.
func (t *Tunnels) PIARegions(b *netif.Binding) ([]map[string]any, error) {
	ctx, cancel := context.WithTimeout(t.ctx, 20*time.Second)
	defer cancel()
	regions, err := t.pia.api.Regions(ctx, b.HTTPClient())
	if err != nil {
		return nil, err
	}
	lat := t.pia.api.Latencies(ctx, regions, b.DialContext)
	out := []map[string]any{}
	for _, r := range regions {
		m := map[string]any{"id": r.ID, "name": r.Name, "portForward": r.PortForward, "country": r.Country}
		if ms, ok := lat[r.ID]; ok {
			m["ms"] = ms.Milliseconds()
		}
		out = append(out, m)
	}
	return out, nil
}

// PIA is PIA's account as the settings page shows it.
func (t *Tunnels) PIA() PIAView {
	t.mu.Lock()
	defer t.mu.Unlock()
	a := t.pia.acct
	if a == nil {
		return PIAView{State: "off"}
	}
	v := PIAView{Configured: true, State: "connecting", Error: a.err, Region: a.region.Name}
	switch {
	case a.refused:
		v.State = "login-failed"
	case a.err != "":
		v.State = "error"
	default:
		for _, te := range t.pia.oursLocked() {
			if t.upLocked(te.id) != nil {
				v.State = "ok"
			}
		}
	}
	return v
}
