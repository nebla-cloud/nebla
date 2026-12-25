// Copyright (C) 2026 The Nebla contributors
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.

package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/ratelimit"
	"github.com/nebla-cloud/nebla/internal/realip"
	"golang.org/x/time/rate"
)

const (
	defaultAPIBurst = 100
	rateKey         = ctxKey(100)
)

// defaultAPIRate is 3600 requests per hour.
var defaultAPIRate = rate.Every(time.Hour / 3600)

// rlState is the per-request limit state; the strict auth step fills it in once the principal is known.
type rlState struct {
	s    *server
	w    http.ResponseWriter
	ip   string
	done bool
	// free spares an authenticated request its token (chunk PUTs); failed logins and anonymous requests still count by IP.
	free bool
}

// consume takes one token for key, writes the RateLimit headers, and returns 429 when empty.
func (st *rlState) consume(key string) error {
	if st == nil || st.done {
		return nil
	}
	st.done = true
	if st.free && !strings.HasPrefix(key, "ip:") {
		return nil
	}
	res := st.s.apiLimit.Reserve(key)
	h := st.w.Header()
	h.Set("RateLimit-Limit", strconv.Itoa(int(float64(st.s.apiLimit.Rate())*3600+0.5)))
	h.Set("RateLimit-Remaining", strconv.Itoa(res.Remaining))
	h.Set("RateLimit-Reset", strconv.Itoa(ceilSeconds(res.Reset)))
	if res.Allowed {
		return nil
	}
	h.Set("Retry-After", strconv.Itoa(max(ceilSeconds(res.RetryAfter), 1)))
	return apierr.New(http.StatusTooManyRequests, "rate_limit_exceeded", "too many requests")
}

func ceilSeconds(d time.Duration) int { return int((d + time.Second - 1) / time.Second) }

func rlFrom(ctx context.Context) *rlState {
	st, _ := ctx.Value(rateKey).(*rlState)
	return st
}

func (st *rlState) byIP() error {
	if st == nil {
		return nil
	}
	return st.consume("ip:" + st.ip)
}

func newAPILimiter(l *ratelimit.Limiter) *ratelimit.Limiter {
	if l == nil {
		return ratelimit.New(defaultAPIRate, defaultAPIBurst)
	}
	return l
}

// rateLimitMiddleware limits anonymous requests by IP; authenticate limits credentialed ones by principal.
func (s *server) rateLimitMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		st := &rlState{s: s, w: w, ip: realip.ClientIP(r, s.deps.Config.TrustedProxies), free: isChunkPut(r)}
		rw := &rlWriter{ResponseWriter: w, st: st}
		if r.Header.Get("Authorization") == "" {
			if _, cerr := r.Cookie(sessionCookie); cerr != nil {
				if err := st.byIP(); err != nil {
					s.responseError(rw, r, err)
					return
				}
			}
		}
		ctx := context.WithValue(r.Context(), rateKey, st)
		// Until the caller is known, audit entries have the IP but no person.
		ctx = audit.WithActor(ctx, audit.Actor{Kind: audit.KindSystem, Name: audit.SystemName, IP: st.ip})
		next.ServeHTTP(rw, r.WithContext(ctx))
	})
}

// rlWriter applies the IP limit on first write if nothing consumed a token yet.
type rlWriter struct {
	http.ResponseWriter
	st *rlState
}

func (w *rlWriter) WriteHeader(code int) {
	_ = w.st.byIP()
	w.ResponseWriter.WriteHeader(code)
}

func (w *rlWriter) Write(b []byte) (int, error) {
	_ = w.st.byIP()
	return w.ResponseWriter.Write(b)
}

func (w *rlWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
