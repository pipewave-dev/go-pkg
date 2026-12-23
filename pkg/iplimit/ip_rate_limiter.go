// Package iplimit provides a per-client-IP request throttle shared by the
// endpoints that are reachable without an admin API key.
//
// It lives in pkg/ rather than next to a single caller because two unrelated
// packages need exactly this behaviour: the websocket mediator's
// POST /issue-tmp-token (the sole mint point for anonymous InstanceIDs) and
// the REST device-registration endpoints (each request triggers one
// synchronous inspect_token webhook to the customer's backend, so an
// unthrottled endpoint is an amplification vector against that backend).
package iplimit

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// entryTTL: entries idle longer than this are pruned opportunistically so the
// map doesn't grow unbounded as distinct client IPs come and go.
const entryTTL = 10 * time.Minute

// Limiter throttles requests per client IP.
//
// It is independent of any per-session limiter applied once a session exists
// (core/service/websocket/rate-limiter): this one bounds traffic from callers
// that have not authenticated yet, or whose authentication is itself the
// expensive operation being protected.
type Limiter struct {
	mu       sync.Mutex
	limiters map[string]*entry
	rateVal  rate.Limit
	burst    int
}

type entry struct {
	limiter  *rate.Limiter
	lastSeen time.Time
}

// New builds a Limiter allowing r requests/second per IP with the given burst.
func New(r rate.Limit, burst int) *Limiter {
	return &Limiter{
		limiters: make(map[string]*entry),
		rateVal:  r,
		burst:    burst,
	}
}

// Allow reports whether a request from ip may proceed now.
func (l *Limiter) Allow(ip string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := time.Now()
	e, ok := l.limiters[ip]
	if !ok {
		e = &entry{limiter: rate.NewLimiter(l.rateVal, l.burst)}
		l.limiters[ip] = e
	}
	e.lastSeen = now

	// Opportunistic cleanup instead of a background goroutine: bound map growth
	// without needing lifecycle management for a ticker.
	if len(l.limiters)%256 == 0 {
		for k, v := range l.limiters {
			if now.Sub(v.lastSeen) > entryTTL {
				delete(l.limiters, k)
			}
		}
	}

	return e.limiter.Allow()
}

// ClientIP extracts the request's client IP, preferring the configured proxy
// header (e.g. X-Forwarded-For, first entry) and falling back to RemoteAddr.
func ClientIP(r *http.Request, ipHeader string) string {
	if ipHeader != "" {
		if v := r.Header.Get(ipHeader); v != "" {
			first, _, _ := strings.Cut(v, ",")
			return strings.TrimSpace(first)
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
