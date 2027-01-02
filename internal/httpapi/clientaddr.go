package httpapi

import (
	"log"
	"net/http"
	"net/netip"
	"strings"
	"sync"
)

// clientAddr identifies a visitor for per-address limits: an IPv4 address or
// an IPv6 /64, which is what one home gets.
type clientAddr = netip.Prefix

// isShared reports the zero clientAddr. It stands for everybody whose own
// address is unknown: a request came from the proxy's address and did not name
// a client. Its limits are looser.
func isShared(addr clientAddr) bool { return addr == clientAddr{} }

const ipv6HomeBits = 64

// clientAddrs finds out where a request came from. A header is believed only
// if it is configured and the connection comes from a trusted proxy: anybody
// else could write whatever they like in it.
type clientAddrs struct {
	header  string // e.g. CF-Connecting-IP; empty = no header is trusted
	proxies []netip.Prefix

	hint sync.Once
}

// loopbackProxies trusts a proxy or tunnel running on the same computer.
func loopbackProxies() []netip.Prefix {
	return []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}
}

func (c *clientAddrs) of(r *http.Request) clientAddr {
	peer, ok := c.peer(r)
	if !ok {
		return clientAddr{}
	}
	if !c.isProxy(peer) {
		return home(peer)
	}
	if c.header == "" {
		c.hintAboutHeader(r)
		return clientAddr{}
	}
	// Each proxy appends the address it saw, so only the last one was
	// written by ours; the client may have sent the rest.
	values := r.Header.Values(c.header)
	if len(values) == 0 {
		return clientAddr{}
	}
	last := values[len(values)-1]
	last = strings.TrimSpace(last[strings.LastIndexByte(last, ',')+1:])
	ip, err := netip.ParseAddr(last)
	if err != nil || c.isProxy(ip.Unmap()) {
		return clientAddr{}
	}
	return home(ip.Unmap())
}

// https reports whether the client's browser reached us over HTTPS, directly
// or through a trusted proxy.
func (c *clientAddrs) https(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	peer, ok := c.peer(r)
	return ok && c.header != "" && c.isProxy(peer) && r.Header.Get("X-Forwarded-Proto") == "https"
}

func (*clientAddrs) peer(r *http.Request) (ip netip.Addr, ok bool) {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	return peer.Addr().Unmap(), err == nil
}

func (c *clientAddrs) isProxy(ip netip.Addr) bool {
	for _, p := range c.proxies {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// hintAboutHeader tells the owner, once, about a tunnel they did not configure.
func (c *clientAddrs) hintAboutHeader(r *http.Request) {
	for _, name := range []string{"CF-Connecting-IP", "X-Forwarded-For"} {
		if r.Header.Get(name) != "" {
			c.hint.Do(func() {
				log.Printf("запросы приходят через прокси: чтобы лимиты считались по адресам игроков, "+
					"запустите сервер с -client-ip-header %s", name)
			})
			return
		}
	}
}

// home is the network of one household.
func home(ip netip.Addr) clientAddr {
	bits := ip.BitLen()
	if ip.Is6() {
		bits = ipv6HomeBits
	}
	p, err := ip.WithZone("").Prefix(bits)
	if err != nil {
		return clientAddr{}
	}
	return p
}
