// Package vpn runs WireGuard tunnels over physical interfaces, from
// its provider's config (an imported .conf, or PIA), with its forwarded port
// and the SOCKS proxy that resolves landing pages through it.
//
// The engine drives it with Tick once a second, passing the interfaces as they
// are, and reads back what is up (Up) and what to show (Status, PIA). It never
// calls back into the engine.
package vpn

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"os"
	"sync"
	"time"

	"downloadmanagersquared/engine/internal/download"
	"downloadmanagersquared/engine/internal/netif"
	"downloadmanagersquared/engine/internal/pia"
	"downloadmanagersquared/engine/internal/socks"
	"downloadmanagersquared/engine/internal/tunnel"
)

const (
	tunnelRetry      = 30 * time.Second // the longest wait after a tunnel fails to start or loses its server
	tunnelFirstRetry = 5 * time.Second  // the first: the network may be back soon
	tunnelGrace      = 30 * time.Second // for a new tunnel's first handshake
)

var errNotUp = errors.New("the VPN tunnel is not up")

// Iface is an interface as the engine sees it at a Tick.
type Iface struct {
	ID      string
	Name    string         // for messages; "" if not known
	Binding *netif.Binding // nil if it isn't connected
	Usable  bool           // present and enabled: its tunnel may run
	// PIARegion is the PIA region of its tunnel, "" for the one PIA's own
	// setting picks. Interfaces in different regions get different exit IPs.
	PIARegion  string
	PIATunnels int // zero means one
}

// Options set up Tunnels.
type Options struct {
	Dir       string                // the engine's folder: tunnels\ and pia.dat
	PIA       pia.API               // zero: pia.Default
	PIARegion string                // the region the user picked, "" = the lowest latency
	PIARules  pia.Rules             // regions to avoid and to prefer
	GatewayOK func(netip.Addr) bool // where NAT-PMP may be sent; nil: private and CGNAT addresses
}

// Problem is a saved config or login that couldn't be read at Load and was set aside.
type Problem struct {
	Iface string // the interface whose .conf it was; "" for the PIA login
	Err   error
}

// Tunnels are the VPN tunnels of every interface. An interface with an
// imported config uses it; PIA, once signed in, serves the interfaces without one.
type Tunnels struct {
	dir      string
	ctx      context.Context // cancelled by Close; every job takes it
	cancel   context.CancelFunc
	jobs     sync.WaitGroup
	retiring sync.WaitGroup // devices and proxies already detached from their paths

	importMu sync.Mutex // one Import at a time: its key check and its save must not interleave

	// The providers. Their state is under mu.
	imported *imported
	pia      *piaProvider

	mu       sync.Mutex
	tunnels  map[string]*entry // by path ID
	ifaces   map[string]Iface  // as of the last Tick
	extraGen int               // unique across removal and recreation of extra paths
}

// provider is where a tunnel's config comes from. Its methods are called with
// Tunnels.mu held, except config.
type provider interface {
	name() string // as Status shows it: "conf" or "pia"
	// ready is whether te may start now. A provider that says no either waits
	// for the user or has put the reason in te.err.
	ready(te *entry) bool
	// config is the config for a new start of te's tunnel through b, and the
	// forwarder of that start, given its running tunnel. Called without the lock.
	config(ctx context.Context, te *entry, b *netif.Binding) (tunnel.Config, func(*tunnel.Tunnel) forwarder, error)
	lostHint() string // added to the error when the server stops answering
	// typedPort is the port the user typed in for te's tunnel, 0 if none.
	typedPort(te *entry) int
}

// forwarder keeps a port forwarded to one start of a tunnel. It is dropped with
// that start. Its methods are called with Tunnels.mu held.
type forwarder interface {
	// forward starts the work due at now, in the background.
	forward(now time.Time)
	// port is the forwarded port (0: none) and whether peers can reach it at
	// now: "reachable", "outgoing", or "" while not known yet.
	port(now time.Time) (int, string)
}

// entry is the tunnel configured for one interface.
type entry struct {
	id           string
	ifaceID      string
	slot         int
	cancel       context.CancelFunc // the start in flight
	stopping     bool
	account      *account // PIA account captured at start
	server       string   // actual PIA server
	serverRegion string   // actual PIA region ID, while its server is reserved
	failedServer string   // last failed or lost server
	prov         provider
	cfg          tunnel.Config // a .conf's, or PIA's latest
	socks        *socks.Server // landing pages resolved through the tunnel
	t            *tunnel.Tunnel
	on           *netif.Binding // what t runs over
	client       *http.Client
	fw           forwarder // this start's
	up           bool
	extraCheck   chan struct{} // closed when an extra tunnel's health check finishes
	gen          int           // counts starts: torrent sockets of an older one are on a dead stack
	starting     bool
	started      time.Time
	retryAt      time.Time
	fails        int // starts in a row that failed or lost the server
	err          string
	region       string // the PIA region its latest start asked for
	got          string // under AutoRegion: the region it was given
	// regionName is the name of the PIA region its latest start is in.
	regionName        string
	resolveFailures   map[string]resolveStreak
	lastResolveSwitch time.Time
	resolveSwitchNote string
}

// stopLocked takes te's tunnel down, returning the device for the caller to
// close once the lock is released (nil if it wasn't running).
func (te *entry) stopLocked() *tunnel.Tunnel {
	tn := te.t
	te.t, te.on, te.client, te.fw, te.up = nil, nil, nil, nil, false
	return tn
}

func New(o Options) *Tunnels {
	if o.PIA.TokenURL == "" {
		o.PIA = pia.Default
	}
	if o.GatewayOK == nil {
		o.GatewayOK = privateGateway
	}
	ctx, cancel := context.WithCancel(context.Background())
	t := &Tunnels{
		dir: o.Dir, ctx: ctx, cancel: cancel,
		tunnels: map[string]*entry{}, ifaces: map[string]Iface{},
	}
	t.imported = &imported{t: t, gatewayOK: o.GatewayOK, ports: map[string]int{}}
	t.pia = &piaProvider{t: t, api: o.PIA, region: o.PIARegion, rules: o.PIARules, servers: map[*entry]pia.Server{}}
	return t
}

// Load reads the saved configs and the PIA login. What can't be read is set
// aside (renamed .broken) and returned, for the engine to tell the user.
func (t *Tunnels) Load() []Problem {
	problems := t.imported.load()
	if err := t.pia.load(); err != nil {
		problems = append(problems, Problem{Err: err})
	}
	return problems
}

func setAside(path string) {
	if err := os.Rename(path, path+".broken"); err != nil {
		log.Printf("setting aside %s: %v", path, err)
	}
}

// Tick follows the interfaces as they are now: it starts, stops and restarts
// tunnels, and keeps their ports forwarded. Slow work runs in the background.
func (t *Tunnels) Tick(now time.Time, ifaces []Iface) {
	t.mu.Lock()
	t.ifaces = make(map[string]Iface, len(ifaces))
	for _, i := range ifaces {
		t.ifaces[i.ID] = i
	}
	t.syncLocked(now)
	t.mu.Unlock()
	t.forward(now)
}

// Wait waits for the background work started so far. For tests: call it
// between Ticks, never alongside one.
func (t *Tunnels) Wait() { t.jobs.Wait() }

// Close takes every tunnel and proxy down. Work still running finds its tunnel
// gone and drops its result.
func (t *Tunnels) Close() {
	t.mu.Lock()
	t.cancel() // under mu: an add checks t.ctx under mu, so none lands after this snapshot
	for _, te := range t.tunnels {
		t.removeEntryLocked(te)
	}
	t.mu.Unlock()
	t.retiring.Wait()
}

// goJob runs f as background work, which takes t.ctx.
func (t *Tunnels) goJob(f func()) {
	t.jobs.Add(1)
	go func() {
		defer t.jobs.Done()
		f()
	}()
}

// goRetire closes detached resources without making Tick wait for them.
// The caller holds mu, so Close cannot begin waiting during submission.
func (t *Tunnels) goRetire(f func()) {
	t.retiring.Add(1)
	t.goJob(func() {
		defer t.retiring.Done()
		f()
	})
}

// addEntry installs an imported config and retires the interface's PIA slots.
func (t *Tunnels) addEntry(te *entry) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.ctx.Err() != nil {
		return errors.New("the VPN tunnels are closed")
	}
	for _, old := range t.tunnels {
		if old.ifaceID == te.ifaceID {
			t.removeEntryLocked(old)
		}
	}
	t.tunnels[te.id] = te
	return nil
}

// socksPath sends a resolve's connections through one tunnel path.
func (t *Tunnels) socksPath(te *entry) socks.Path {
	return socks.Via(func() (socks.Route, error) {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.upLocked(te.id) != te {
			return socks.Route{}, errNotUp
		}
		return socks.Route{Dial: te.t.DialContext, Lookup: te.t.LookupIP}, nil
	}, nil)
}

func (t *Tunnels) removeEntryLocked(te *entry) {
	delete(t.tunnels, te.id)
	if te.prov == provider(t.pia) {
		for server, mark := range t.pia.uncertain {
			if mark.owner == te {
				delete(t.pia.uncertain, server)
			}
		}
	}
	t.stopLocked(te)
	if te.socks != nil {
		srv := te.socks
		te.socks = nil
		t.goRetire(func() { srv.Close() })
	}
}

// stopLocked detaches a device immediately. Its reservation stays held
// until the close completes, or until a start still in flight has retired.
func (t *Tunnels) stopLocked(te *entry) {
	if te.cancel != nil {
		te.cancel()
	}
	if tn := te.stopLocked(); tn != nil {
		te.stopping = true
		check := te.extraCheck
		t.goRetire(func() {
			if check != nil {
				<-check
			}
			tn.Close()
			t.mu.Lock()
			delete(t.pia.servers, te)
			te.stopping = false
			t.mu.Unlock()
		})
	}
}

func (t *Tunnels) sync(now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.syncLocked(now)
}

// syncLocked reconciles starts and stops. Extra devices check their own
// handshakes outside the tick.
func (t *Tunnels) syncLocked(now time.Time) {
	if t.ctx.Err() != nil {
		return
	}
	for server, mark := range t.pia.uncertain {
		if !now.Before(mark.expires) {
			delete(t.pia.uncertain, server)
		}
	}
	t.pia.addWanted()
	for _, te := range t.tunnels {
		ifc := t.ifaces[te.ifaceID]
		usable := ifc.Usable && ifc.Binding != nil
		moved := te.prov == provider(t.pia) && te.region != t.pia.regionForLocked(te.ifaceID)
		if moved {
			te.retryAt = time.Time{}
			te.failedServer = ""
		}
		if te.starting && (!usable || te.on != ifc.Binding || moved) {
			te.cancel()
		}
		if te.t != nil {
			if te.slot == 1 {
				var idle bool
				te.up, idle = te.t.Status()
				if te.up && idle {
					te.t.Shake()
				}
			}
			if te.up {
				te.fails = 0
			}
			lost := !te.up && now.Sub(te.started) > tunnelGrace
			if !usable || te.on != ifc.Binding || lost || moved {
				if lost {
					te.err, te.retryAt = "the VPN server doesn't answer"+te.prov.lostHint(), now.Add(te.nextRetry())
					te.failedServer = te.server
				}
				t.stopLocked(te)
			} else if te.slot > 1 && te.extraCheck == nil {
				if up, idle, ok := te.t.StatusCached(); ok { // no goroutine while the reading is fresh
					te.up = up
					if up && idle {
						te.t.Shake()
					}
				} else {
					t.checkExtraLocked(te, te.t)
				}
			}
		}
	}
	// Let first tunnels claim servers before offering any extras.
	for _, te := range t.tunnels {
		if te.slot == 1 {
			t.startLocked(te, now)
		}
	}
	if !t.pia.firstNeedsServerLocked() {
		for _, te := range t.tunnels {
			if te.slot > 1 {
				t.startLocked(te, now)
			}
		}
	}
}

func (t *Tunnels) startLocked(te *entry, now time.Time) {
	ifc := t.ifaces[te.ifaceID]
	if !ifc.Usable || ifc.Binding == nil || te.t != nil || te.starting || te.stopping ||
		now.Before(te.retryAt) || !te.prov.ready(te) {
		return
	}
	ctx, cancel := context.WithCancel(t.ctx)
	te.starting, te.on, te.cancel = true, ifc.Binding, cancel
	if te.prov == provider(t.pia) {
		te.account, te.region = t.pia.acct, t.pia.regionForLocked(te.ifaceID)
	}
	t.goJob(func() {
		defer cancel()
		t.startTunnel(ctx, te, ifc.Binding)
	})
}

func (t *Tunnels) startTunnel(ctx context.Context, te *entry, b *netif.Binding) {
	var tn *tunnel.Tunnel
	err := t.ensureProxy(te)
	var cfg tunnel.Config
	var newFw func(*tunnel.Tunnel) forwarder
	if err == nil && ctx.Err() == nil {
		cfg, newFw, err = te.prov.config(ctx, te, b)
	}
	if err == nil && ctx.Err() == nil {
		tn, err = tunnel.Start(ctx, cfg, func(v6 bool) (net.PacketConn, error) {
			if v6 {
				return b.ListenPacket6(0) // an IPv6 endpoint, over the interface's IPv6
			}
			return b.ListenPacket(0)
		}, b.LookupIP)
	}
	if tn != nil {
		tn.Shake()
	}
	t.mu.Lock()
	if ctx.Err() != nil || t.tunnels[te.id] != te {
		t.mu.Unlock()
		if tn != nil {
			tn.Close()
		}
		t.mu.Lock()
	} else if err == nil {
		te.cfg = cfg
		te.t, te.started, te.err = tn, time.Now(), ""
		if te.slot == 1 {
			te.gen++
		} else {
			t.extraGen++
			te.gen = t.extraGen
		}
		te.client = netif.NewHTTPClient(netif.GuardedDial(tn.LookupIP, tn.DialContext))
		if newFw != nil {
			te.fw = newFw(tn)
		}
		t.goJob(func() { t.watchUp(te, tn) })
	} else {
		log.Printf("tunnel for %s: %v", te.logID(), err)
		te.err, te.retryAt = download.UserText(err), time.Now().Add(te.nextRetry())
		if srv := t.pia.servers[te]; srv.CN != "" {
			te.failedServer = srv.CN
		}
	}
	if te.t == nil {
		delete(t.pia.servers, te)
	}
	te.starting, te.cancel = false, nil
	t.mu.Unlock()
}

func (te *entry) logID() string {
	if te.slot == 1 {
		return te.ifaceID
	}
	return te.id
}

func (t *Tunnels) ensureProxy(te *entry) error {
	t.mu.Lock()
	has := te.socks != nil
	t.mu.Unlock()
	if has {
		return nil
	}
	srv, err := socks.Listen(t.socksPath(te))
	if err != nil {
		return fmt.Errorf("start the VPN SOCKS proxy: %w", err)
	}
	t.mu.Lock()
	if t.tunnels[te.id] == te && t.ctx.Err() == nil {
		te.socks = srv
		srv = nil
	}
	t.mu.Unlock()
	if srv != nil {
		srv.Close()
	}
	return nil
}

// checkExtraLocked starts one asynchronous health check for an extra device.
func (t *Tunnels) checkExtraLocked(te *entry, tn *tunnel.Tunnel) {
	done := make(chan struct{})
	te.extraCheck = done
	t.goJob(func() {
		up, idle := tn.Status()
		if up && idle {
			tn.Shake()
		}
		t.mu.Lock()
		if te.t == tn {
			te.up = up
		}
		te.extraCheck = nil
		close(done)
		t.mu.Unlock()
	})
}

// nextRetry counts a failure and is how long to wait before the start after it:
// 5 s, doubling to 30 s, with jitter so tunnels that failed together don't retry together.
func (te *entry) nextRetry() time.Duration {
	d := min(tunnelFirstRetry<<min(te.fails, 3), tunnelRetry)
	te.fails++
	return time.Duration(float64(d) * (0.8 + 0.4*jitter()))
}

var jitter = rand.Float64

// watchUp polls tn every 200 ms for its first 3 s, so a tunnel is usable as
// soon as it has shaken hands, not at the next Tick.
func (t *Tunnels) watchUp(te *entry, tn *tunnel.Tunnel) {
	for range 15 {
		select {
		case <-time.After(200 * time.Millisecond):
		case <-t.ctx.Done():
			return
		}
		if tn.Up() {
			t.mu.Lock()
			if te.t == tn {
				te.up, te.fails = true, 0
			}
			t.mu.Unlock()
			if te.slot == 1 {
				t.forward(time.Now()) // as the Tick that saw it up would
			}
			return
		}
	}
}

// forward keeps the ports of the tunnels that are up forwarded. A port the
// user typed in wins: its tunnel's forwarder isn't asked.
func (t *Tunnels) forward(now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for id, te := range t.tunnels {
		if te.fw == nil || t.upLocked(id) == nil || t.typedPortLocked(te) != 0 {
			continue
		}
		te.fw.forward(now)
	}
}

// upLocked is the running tunnel of an interface, nil unless it is up and the
// interface is usable.
func (t *Tunnels) upLocked(pathID string) *entry {
	te := t.tunnels[pathID]
	if te == nil || te.t == nil || !te.up || !t.ifaces[te.ifaceID].Usable || t.ifaces[te.ifaceID].Binding != te.on {
		return nil
	}
	return te
}

// Tunnel is a tunnel that was up when Up returned it. If it goes down later,
// its dials fail.
type Tunnel struct {
	Gen          int // its start: sockets of an older one are on a dead stack
	Port         int // where torrent peers come in: forwarded, typed in, or 0 (any)
	Client       *http.Client
	Dial         func(ctx context.Context, network, addr string) (net.Conn, error)
	LookupIP     func(ctx context.Context, host string) ([]net.IP, error)
	Listen       func(port int) (net.Listener, error)
	ListenPacket func(port int) (net.PacketConn, error)
}

// Up is the tunnel of an interface, if it is up and the interface usable.
func (t *Tunnels) Up(pathID string) (Tunnel, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	te := t.upLocked(pathID)
	if te == nil {
		return Tunnel{}, false
	}
	tn := te.t
	port, _ := t.portLocked(te, time.Now())
	u := Tunnel{Gen: te.gen, Port: port, Client: te.client, Dial: tn.DialContext, LookupIP: tn.LookupIP}
	if te.slot == 1 {
		u.Listen, u.ListenPacket = tn.Listen, tn.ListenPacket
	}
	return u, true
}

// UpPaths returns the path IDs of all usable tunnels at one moment.
func (t *Tunnels) UpPaths() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	var ids []string
	for id := range t.tunnels {
		if t.upLocked(id) != nil {
			ids = append(ids, id)
		}
	}
	return ids
}

// Status is a tunnel as the settings page shows it.
type Status struct {
	ID            string
	Slot          int
	Server        string // PIA server name
	Iface         string
	State         string // "up", "connecting", "down" (retrying), "off" (its interface isn't used)
	Err           string
	Provider      string // "conf" or "pia"
	Address       string // inside the tunnel; "" if not known
	Incoming      string // "reachable", "forwarded" (typed in, unchecked), "outgoing", "" (not known yet)
	ForwardedPort int    // typed in by the user
	SocksPort     int
	Region        string // PIA: the name of the region its tunnel is in, once known
	Note          string // a local-config warning or the reason for an extra's latest server switch
	Gen           int    // the running start, or zero when down
}

// Status is every configured tunnel as of now.
func (t *Tunnels) Status(now time.Time) []Status {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []Status
	for _, te := range t.tunnels {
		out = append(out, t.statusLocked(te, now))
	}
	return out
}

// StatusFor returns the status of one path.
func (t *Tunnels) StatusFor(pathID string, now time.Time) (Status, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	te := t.tunnels[pathID]
	if te == nil {
		return Status{}, false
	}
	return t.statusLocked(te, now), true
}

func (t *Tunnels) statusLocked(te *entry, now time.Time) Status {
	state := "connecting"
	switch {
	case t.upLocked(te.id) != nil:
		state = "up"
	case !t.ifaces[te.ifaceID].Usable:
		state = "off"
	case te.err != "" && te.t == nil:
		state = "down"
	}
	s := Status{
		ID: te.id, Slot: te.slot, Iface: te.ifaceID, State: state, Err: te.err, Provider: te.prov.name(),
		ForwardedPort: t.typedPortLocked(te), Region: te.regionName, Server: te.server,
		Note: te.cfg.LocalNote(),
	}
	if te.socks != nil {
		s.SocksPort = te.socks.Port()
	}
	if te.cfg.Address.IsValid() {
		s.Address = te.cfg.Address.String()
	}
	if state == "up" {
		s.Gen = te.gen
		_, s.Incoming = t.portLocked(te, now)
	}
	if te.resolveSwitchNote != "" {
		s.Note = te.resolveSwitchNote
	}
	return s
}

// typedPortLocked is the port the user typed in for te's tunnel, 0 if none.
func (t *Tunnels) typedPortLocked(te *entry) int { return te.prov.typedPort(te) }

// portLocked is the port a running tunnel's torrent listener uses, and whether
// peers reach it: the one typed in (which the engine can't check), else its
// forwarder's.
func (t *Tunnels) portLocked(te *entry, now time.Time) (int, string) {
	if p := t.typedPortLocked(te); p != 0 {
		return p, "forwarded"
	}
	if te.fw != nil {
		return te.fw.port(now)
	}
	return 0, ""
}
