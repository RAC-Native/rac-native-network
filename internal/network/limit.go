package network

import (
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

const maxBuckets = 50_000

// Limiter is a token bucket per caller.
type Limiter struct {
	Rate  float64 // per second
	Burst float64
	Now   func() time.Time

	mu      sync.Mutex
	buckets map[netip.Prefix]*bucket
	swept   time.Time
}

type bucket struct {
	left float64
	at   time.Time
}

func NewLimiter(rate, burst float64) *Limiter {
	return &Limiter{Rate: rate, Burst: burst, Now: time.Now, buckets: map[netip.Prefix]*bucket{}}
}

func (l *Limiter) Allow(who netip.Prefix) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.Now()
	if len(l.buckets) >= maxBuckets || now.Sub(l.swept) > time.Minute { // a bucket that has refilled says nothing: forget it
		for k, b := range l.buckets {
			if b.left+now.Sub(b.at).Seconds()*l.Rate >= l.Burst {
				delete(l.buckets, k)
			}
		}
		if len(l.buckets) >= maxBuckets { // a flood from very many addresses: memory matters more than fairness
			clear(l.buckets)
		}
		l.swept = now
	}
	b := l.buckets[who]
	if b == nil {
		b = &bucket{left: l.Burst, at: now}
		l.buckets[who] = b
	}
	b.left = min(l.Burst, b.left+now.Sub(b.at).Seconds()*l.Rate)
	b.at = now
	if b.left < 1 {
		return false
	}
	b.left--
	return true
}

// owner groups the addresses one caller controls: an IPv4 address, or an IPv6 /64.
func owner(a netip.Addr) netip.Prefix {
	bits := 32
	if a.Is6() {
		bits = 64
	}
	p, _ := a.Prefix(bits)
	return p
}

// clientIP is the caller's address. X-Forwarded-For counts only when the connection comes from a trusted proxy, and then
// the last address in it that is not a trusted proxy is the caller: what a caller writes in the header itself is ignored.
func clientIP(r *http.Request, trusted []netip.Prefix) netip.Addr {
	ap, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}
	}
	ip := ap.Addr().Unmap().WithZone("")
	isTrusted := func(a netip.Addr) bool {
		for _, p := range trusted {
			if p.Contains(a) {
				return true
			}
		}
		return false
	}
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0 && isTrusted(ip); i-- {
		a, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			break
		}
		ip = a.Unmap().WithZone("")
	}
	return ip
}

// ParseProxies reads a comma-separated list of addresses and prefixes; "private" stands for the loopback and private ones.
func ParseProxies(s string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' }) {
		if f == "private" {
			for _, p := range []string{"127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "::1/128", "fc00::/7"} {
				out = append(out, netip.MustParsePrefix(p))
			}
			continue
		}
		if a, err := netip.ParseAddr(f); err == nil {
			out = append(out, netip.PrefixFrom(a, a.BitLen()))
			continue
		}
		p, err := netip.ParsePrefix(f)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}
