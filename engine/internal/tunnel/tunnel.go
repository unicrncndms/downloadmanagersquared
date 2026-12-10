// Package tunnel runs a WireGuard tunnel in userspace (wireguard-go on a gVisor
// network stack). Its encrypted UDP goes out through a socket the caller
// supplies, so a tunnel is carried by exactly one interface; what goes inside
// it comes from the tunnel's own Dial, Listen and ListenPacket.
package tunnel

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/curve25519"
	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/netstack"

	"downloadmanagersquared/engine/internal/dnscache"
)

// Config is a WireGuard config with one peer, IPv4 only inside. Its endpoint
// may be IPv6.
type Config struct {
	PrivateKey   [32]byte
	Address      netip.Addr   // the tunnel's address
	DNS          []netip.Addr // resolvers inside the tunnel
	MTU          int
	PublicKey    [32]byte // the peer's
	PresharedKey *[32]byte
	Endpoint     string // host:port, empty for a peer that connects to us
	AllowedIPs   []netip.Prefix
	Keepalive    int // seconds, 0 = none
}

// LocalNote says, for the settings page, when the config points at this
// computer or its LAN: its endpoint (a WireGuard server on the user's own LAN
// is a real setup, so it is kept and only shown) or a DNS server. "" if not.
// shortcut: a host name that resolves to a local address is not noticed (no
// lookup here), and a DNS server in 10/8 or 172.16/12 is taken as the VPN's
// own, as providers use those inside the tunnel; upgrade if either bites.
func (c Config) LocalNote() string {
	local := func(a netip.Addr) bool { return a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsPrivate() }
	host, _, _ := net.SplitHostPort(c.Endpoint)
	if a, err := netip.ParseAddr(host); err == nil && local(a.Unmap()) || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return "The endpoint " + host + " is on this computer or your network, not the internet."
	}
	for _, d := range c.DNS {
		if d.IsLoopback() || d.IsLinkLocalUnicast() || d.Is4() && d.As4()[0] == 192 && d.As4()[1] == 168 {
			return "The DNS server " + d.String() + " is on this computer or your network, not in the tunnel."
		}
	}
	return ""
}

// amneziaKeys are the [Interface] settings AmneziaWG adds to disguise its
// packets. A server expecting them never answers plain WireGuard, so a config
// with them is refused rather than imported as a tunnel that never comes up.
var amneziaKeys = map[string]bool{
	"jc": true, "jmin": true, "jmax": true,
	"s1": true, "s2": true, "s3": true, "s4": true,
	"h1": true, "h2": true, "h3": true, "h4": true,
	"i1": true, "i2": true, "i3": true, "i4": true, "i5": true,
}

// ErrNoDNS refuses a config without an IPv4 DNS server: its tunnel couldn't
// resolve a name, and lookups never fall back to the bare connection.
var ErrNoDNS = errors.New("the config has no DNS server: add a DNS = line with an IPv4 resolver " +
	"(your VPN provider's, or a public one). IPv6 DNS servers aren't used")

// maxConf and maxAllowedIPs bound what a config may hold: a real one is under
// 2 KiB with a handful of prefixes, and more would only cost memory.
const (
	maxConf       = 64 << 10
	maxAllowedIPs = 1024
)

// ParseConf reads a WireGuard .conf file. IPv6 addresses are left out. A config
// that is complete but for an IPv4 DNS server comes back with ErrNoDNS, so one
// saved before that was required can still be shown.
func ParseConf(text string) (Config, error) {
	if len(text) > maxConf {
		return Config{}, fmt.Errorf("the config is over %d KiB: not a WireGuard config", maxConf>>10)
	}
	cfg := Config{MTU: 1420}
	var section string
	var haveKey, havePeer, haveAddr bool
	sc := bufio.NewScanner(strings.NewReader(text))
	n := 0
	for sc.Scan() {
		n++
		line := strings.TrimSpace(sc.Text())
		if i := strings.IndexAny(line, "#;"); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") {
			section = strings.ToLower(strings.Trim(line, "[] "))
			if section == "peer" {
				if havePeer {
					return Config{}, errors.New("only one [Peer] is supported")
				}
				havePeer = true
			}
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			return Config{}, fmt.Errorf("line %d: no = sign", n) // the line may hold a key, so not its text
		}
		k, v = strings.ToLower(strings.TrimSpace(k)), strings.TrimSpace(v)
		if section == "interface" && amneziaKeys[k] {
			return Config{}, errors.New("this is an AmneziaWG config (obfuscated WireGuard), which DMS² can't use: " +
				"have your VPN provider make a plain WireGuard config instead")
		}
		var err error
		switch section + "." + k {
		case "interface.privatekey":
			cfg.PrivateKey, err = parseKey(v)
			haveKey = err == nil
		case "interface.address":
			for _, a := range list(v) {
				p, perr := netip.ParsePrefix(a)
				if perr != nil {
					addr, aerr := netip.ParseAddr(a)
					if aerr != nil {
						return Config{}, fmt.Errorf("address %q: %w", a, perr)
					}
					p = netip.PrefixFrom(addr, addr.BitLen())
				}
				if p.Addr().Is4() && !haveAddr {
					cfg.Address, haveAddr = p.Addr(), true
				}
			}
		case "interface.dns":
			for _, a := range list(v) {
				if addr, err := netip.ParseAddr(a); err == nil && addr.Is4() {
					cfg.DNS = append(cfg.DNS, addr)
				} // search domains and IPv6 resolvers are ignored
			}
		case "interface.mtu":
			cfg.MTU, err = strconv.Atoi(v)
			if err == nil && (cfg.MTU < 576 || cfg.MTU > 9000) {
				err = fmt.Errorf("%d is outside 576 to 9000", cfg.MTU)
			}
		case "peer.publickey":
			cfg.PublicKey, err = parseKey(v)
		case "peer.presharedkey":
			var psk [32]byte
			psk, err = parseKey(v)
			if err == nil && psk == [32]byte{} {
				err = errors.New("an all-zero key is no key: WireGuard would run without one") // it reads zero as none
			}
			cfg.PresharedKey = &psk
		case "peer.endpoint":
			if _, _, err = net.SplitHostPort(v); err == nil {
				cfg.Endpoint = v
			}
		case "peer.allowedips":
			for _, a := range list(v) {
				p, perr := netip.ParsePrefix(a)
				if perr != nil { // a bare address is that one host
					addr, aerr := netip.ParseAddr(a)
					if aerr != nil {
						return Config{}, fmt.Errorf("allowed IPs %q: %w", a, perr)
					}
					p = netip.PrefixFrom(addr, addr.BitLen())
				}
				if p.Addr().Is4() {
					if len(cfg.AllowedIPs) >= maxAllowedIPs {
						return Config{}, fmt.Errorf("more than %d allowed IPs", maxAllowedIPs)
					}
					cfg.AllowedIPs = append(cfg.AllowedIPs, p)
				}
			}
		case "peer.persistentkeepalive":
			if v != "off" {
				cfg.Keepalive, err = strconv.Atoi(v)
			}
		}
		if err != nil {
			return Config{}, fmt.Errorf("%s: %w", k, err)
		}
	}
	if err := sc.Err(); err != nil { // a line over the scanner's limit
		return Config{}, fmt.Errorf("reading the config: %w", err)
	}
	switch {
	case !haveKey:
		return Config{}, errors.New("no PrivateKey")
	case !haveAddr:
		return Config{}, errors.New("no IPv4 Address")
	case !havePeer || cfg.PublicKey == [32]byte{}:
		return Config{}, errors.New("no [Peer] with a PublicKey")
	case len(cfg.DNS) == 0:
		return cfg, ErrNoDNS
	}
	return cfg, nil
}

func list(v string) []string {
	var out []string
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func parseKey(s string) ([32]byte, error) {
	var k [32]byte
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(b) != 32 {
		return k, errors.New("not a WireGuard key")
	}
	copy(k[:], b)
	return k, nil
}

// GenerateKey makes a WireGuard key pair, base64 as in a .conf file.
func GenerateKey() (priv, pub string, err error) {
	var k [32]byte
	if _, err := rand.Read(k[:]); err != nil {
		return "", "", err
	}
	k[0] &= 248
	k[31] = (k[31] & 127) | 64
	p, err := curve25519.X25519(k[:], curve25519.Basepoint)
	if err != nil {
		return "", "", err
	}
	return base64.StdEncoding.EncodeToString(k[:]), base64.StdEncoding.EncodeToString(p), nil
}

// Tunnel is one running WireGuard tunnel.
type Tunnel struct {
	dev   *device.Device
	tnet  *netstack.Net
	cfg   Config
	bind  *packetBind
	names dnscache.Cache // hosts looked up inside the tunnel

	hsMu   sync.Mutex
	hsAt   time.Time              // when hs was read from the device
	hs     time.Time              // last handshake, zero: none yet
	hsRead bool                   // hs holds a reading
	ipcGet func() (string, error) // dev.IpcGet; a test counts calls
}

// How long a handshake reading is reused. A reading that shows no handshake
// is kept less long, so the first handshake is seen within a second.
const (
	hsKeep   = 5 * time.Second
	hsKeepNo = time.Second
)

// Start brings a tunnel up. listen opens the UDP socket its encrypted packets
// go through, an IPv6 one for an IPv6 endpoint; lookup resolves the
// endpoint's host name, outside the tunnel (nil if the endpoint is an
// address), and its first address is used. ctx cancels that lookup.
func Start(ctx context.Context, cfg Config, listen func(v6 bool) (net.PacketConn, error), lookup func(ctx context.Context, host string) ([]net.IP, error)) (*Tunnel, error) {
	if len(cfg.DNS) == 0 {
		return nil, ErrNoDNS
	}
	endpoint, v6 := "", false
	if cfg.Endpoint != "" {
		host, port, _ := net.SplitHostPort(cfg.Endpoint)
		ip, err := netip.ParseAddr(host)
		if err != nil {
			if lookup == nil {
				return nil, fmt.Errorf("can't resolve the endpoint %s", host)
			}
			lctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			ips, lerr := lookup(lctx, host)
			cancel()
			if lerr != nil || len(ips) == 0 {
				return nil, fmt.Errorf("resolving the endpoint %s: %v", host, lerr)
			}
			ip, _ = netip.AddrFromSlice(ips[0]) // IPv4 first where the interface has it
		}
		ip = ip.Unmap()
		endpoint, v6 = net.JoinHostPort(ip.String(), port), ip.Is6()
	}
	tdev, tnet, err := netstack.CreateNetTUN([]netip.Addr{cfg.Address}, cfg.DNS, cfg.MTU)
	if err != nil {
		return nil, err
	}
	bind := &packetBind{listen: func() (net.PacketConn, error) { return listen(v6) }}
	dev := device.NewDevice(tdev, bind, device.NewLogger(device.LogLevelSilent, ""))
	var uapi strings.Builder
	fmt.Fprintf(&uapi, "private_key=%s\npublic_key=%s\n", hex.EncodeToString(cfg.PrivateKey[:]), hex.EncodeToString(cfg.PublicKey[:]))
	if cfg.PresharedKey != nil {
		fmt.Fprintf(&uapi, "preshared_key=%s\n", hex.EncodeToString(cfg.PresharedKey[:]))
	}
	if endpoint != "" {
		fmt.Fprintf(&uapi, "endpoint=%s\n", endpoint)
	}
	if cfg.Keepalive > 0 {
		fmt.Fprintf(&uapi, "persistent_keepalive_interval=%d\n", cfg.Keepalive)
	}
	for _, p := range cfg.AllowedIPs {
		fmt.Fprintf(&uapi, "allowed_ip=%s\n", p)
	}
	if err := dev.IpcSet(uapi.String()); err != nil {
		dev.Close()
		return nil, err
	}
	if err := dev.Up(); err != nil {
		dev.Close()
		return nil, err
	}
	return &Tunnel{dev: dev, tnet: tnet, cfg: cfg, bind: bind, ipcGet: dev.IpcGet}, nil
}

// Close takes the tunnel down.
func (t *Tunnel) Close() { t.dev.Close() }

// LocalAddr is the outer socket's address.
func (t *Tunnel) LocalAddr() net.Addr { return t.bind.localAddr() }

// Address is the tunnel's own address, which the other side sees.
func (t *Tunnel) Address() net.IP { return net.IP(t.cfg.Address.AsSlice()) }

// DialContext connects through the tunnel, resolving names with its DNS.
func (t *Tunnel) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	switch network {
	case "tcp", "tcp4":
		network = "tcp4"
	case "udp", "udp4":
		network = "udp4"
	default:
		return nil, fmt.Errorf("tunnel: no %s", network)
	}
	return t.tnet.DialContext(ctx, network, addr)
}

// LookupIP resolves host to IPv4 addresses with the tunnel's DNS.
func (t *Tunnel) LookupIP(ctx context.Context, host string) ([]net.IP, error) {
	if ip := net.ParseIP(host); ip != nil {
		return []net.IP{ip}, nil
	}
	// A miss asks the tunnel's DNS and nothing else, never the bare connection.
	return t.names.Lookup(ctx, host, func(ctx context.Context) ([]net.IP, error) {
		addrs, err := t.tnet.LookupContextHost(ctx, host)
		if err != nil {
			return nil, err
		}
		var out []net.IP
		for _, a := range addrs {
			if ip := net.ParseIP(a); ip != nil && ip.To4() != nil {
				out = append(out, ip)
			}
		}
		if len(out) == 0 {
			return nil, errors.New("no IPv4 address for " + host)
		}
		return out, nil
	})
}

// ListenPacket opens a UDP socket inside the tunnel on port (0: any).
func (t *Tunnel) ListenPacket(port int) (net.PacketConn, error) {
	c, err := t.tnet.ListenUDP(&net.UDPAddr{IP: t.Address(), Port: port})
	if err != nil {
		return nil, err // not c: a nil *gonet.UDPConn in the interface is not nil
	}
	return c, nil
}

// Listen takes TCP connections inside the tunnel on port.
func (t *Tunnel) Listen(port int) (net.Listener, error) {
	l, err := t.tnet.ListenTCP(&net.TCPAddr{IP: t.Address(), Port: port})
	if err != nil {
		return nil, err // not l: a nil *gonet.TCPListener in the interface is not nil, and closing it panics
	}
	return l, nil
}

// upWithin is how recent a handshake must be for the tunnel to count as up.
// WireGuard shakes hands again every two minutes while packets flow, and a
// keepalive keeps them flowing.
const upWithin = 3*time.Minute + 20*time.Second

// idleAfter is the handshake age at which Idle is true: WireGuard's own
// re-handshake age (two minutes) with a margin.
var idleAfter = 2*time.Minute + 10*time.Second

// handshake is the time of the last handshake (ok false: none yet), read from
// the device at most once per hsKeep. A reading that is already idle is never
// reused, so a fresh handshake after a Shake shows at the next call.
func (t *Tunnel) handshake(cachedOnly bool) (at time.Time, ok, fresh bool) {
	t.hsMu.Lock()
	defer t.hsMu.Unlock()
	keep := hsKeep
	if t.hs.IsZero() {
		keep = hsKeepNo
	}
	if t.hsRead && time.Since(t.hsAt) < keep && (t.hs.IsZero() || time.Since(t.hs) <= idleAfter) {
		return t.hs, !t.hs.IsZero(), true
	}
	if cachedOnly {
		return time.Time{}, false, false
	}
	t.hsRead, t.hs = false, time.Time{}
	s, err := t.ipcGet()
	if err != nil {
		return time.Time{}, false, true
	}
	for _, line := range strings.Split(s, "\n") {
		if v, found := strings.CutPrefix(line, "last_handshake_time_sec="); found {
			if sec, _ := strconv.ParseInt(v, 10, 64); sec > 0 {
				t.hs = time.Unix(sec, 0)
			}
			break
		}
	}
	t.hsRead, t.hsAt = true, time.Now()
	return t.hs, !t.hs.IsZero(), true
}

func (t *Tunnel) status(cachedOnly bool) (up, idle, fresh bool) {
	at, ok, fresh := t.handshake(cachedOnly)
	if !ok {
		return false, false, fresh
	}
	age := time.Since(at)
	return age < upWithin, age > idleAfter, fresh
}

// Status is Up and Idle from one reading of the device.
func (t *Tunnel) Status() (up, idle bool) {
	up, idle, _ = t.status(false)
	return
}

// StatusCached is Status without asking the device: ok false when the last
// reading is too old to use.
func (t *Tunnel) StatusCached() (up, idle, ok bool) { return t.status(true) }

// Up is whether the tunnel shook hands with its server lately.
func (t *Tunnel) Up() bool {
	up, _ := t.Status()
	return up
}

// Idle is whether the last handshake is old enough that Up soon turns false
// unless something sends a packet: WireGuard shakes hands only to send one.
func (t *Tunnel) Idle() bool {
	_, idle := t.Status()
	return idle
}

// AddPeer lets one more peer in, for a tunnel that is the server side.
func (t *Tunnel) AddPeer(pub string, allowed netip.Prefix) error {
	k, err := parseKey(pub)
	if err != nil {
		return err
	}
	return t.dev.IpcSet(fmt.Sprintf("public_key=%s\nreplace_allowed_ips=true\nallowed_ip=%s\n", hex.EncodeToString(k[:]), allowed))
}

// Shake makes the tunnel shake hands now, so Up soon tells whether its server answers.
func (t *Tunnel) Shake() {
	c, err := t.tnet.DialUDP(nil, &net.UDPAddr{IP: net.IPv4(192, 0, 2, 1), Port: 9})
	if err != nil {
		return
	}
	c.Write([]byte{0}) // to TEST-NET: never answered, but it starts the handshake
	c.Close()
}

// packetBind carries WireGuard's UDP over one socket the caller opens.
type packetBind struct {
	listen func() (net.PacketConn, error)
	mu     sync.Mutex
	pc     net.PacketConn
}

// endpoint is a peer's address. ua is the same address as WriteTo takes, so
// Send does not convert it for every packet.
type endpoint struct {
	ap netip.AddrPort
	ua *net.UDPAddr
}

func (e endpoint) ClearSrc()           {}
func (e endpoint) SrcToString() string { return "" }
func (e endpoint) DstToString() string { return e.ap.String() }
func (e endpoint) DstToBytes() []byte {
	b, _ := e.ap.MarshalBinary()
	return b
}
func (e endpoint) DstIP() netip.Addr { return e.ap.Addr() }
func (e endpoint) SrcIP() netip.Addr { return netip.Addr{} }

func (b *packetBind) Open(uint16) ([]conn.ReceiveFunc, uint16, error) {
	pc, err := b.listen()
	if err != nil {
		return nil, 0, err
	}
	b.mu.Lock()
	b.pc = pc
	b.mu.Unlock()
	// WireGuard runs one goroutine per receive func, so these need no lock. The
	// peer is one address: its boxed endpoint is reused while the source is the same.
	var last netip.AddrPort
	var boxed conn.Endpoint
	recv := func(packets [][]byte, sizes []int, eps []conn.Endpoint) (int, error) {
		for {
			n, from, err := pc.ReadFrom(packets[0])
			if err != nil {
				return 0, err
			}
			ua, ok := from.(*net.UDPAddr)
			if !ok {
				continue
			}
			ap := ua.AddrPort()
			ap = netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
			if boxed == nil || ap != last {
				last, boxed = ap, endpoint{ap: ap, ua: ua}
			}
			sizes[0], eps[0] = n, boxed
			return 1, nil
		}
	}
	port := 0
	if a, ok := pc.LocalAddr().(*net.UDPAddr); ok {
		port = a.Port
	}
	return []conn.ReceiveFunc{recv}, uint16(port), nil
}

func (b *packetBind) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pc == nil {
		return nil
	}
	err := b.pc.Close()
	b.pc = nil
	return err
}

func (b *packetBind) localAddr() net.Addr {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pc == nil {
		return nil
	}
	return b.pc.LocalAddr()
}

func (b *packetBind) SetMark(uint32) error { return nil }
func (b *packetBind) BatchSize() int       { return 1 }

func (b *packetBind) ParseEndpoint(s string) (conn.Endpoint, error) {
	ap, err := netip.ParseAddrPort(s)
	if err != nil {
		return nil, err
	}
	return endpoint{ap: ap, ua: net.UDPAddrFromAddrPort(ap)}, nil
}

func (b *packetBind) Send(bufs [][]byte, ep conn.Endpoint) error {
	b.mu.Lock()
	pc := b.pc
	b.mu.Unlock()
	if pc == nil {
		return net.ErrClosed
	}
	to := ep.(endpoint).ua
	for _, buf := range bufs {
		if _, err := pc.WriteTo(buf, to); err != nil {
			return err
		}
	}
	return nil
}
