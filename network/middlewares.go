package network

import (
	"crypto/subtle"
	"fmt"
	"log"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultRateLimit       = 15
	defaultRateLimitWindow = time.Minute
	maxTrackedClients      = 10000
	clientExpiry           = 15 * time.Minute
	cleanupInterval        = 5 * time.Minute
)

type GeneralMiddleWare func(handler http.Handler) http.HandlerFunc

type loggingResponseWriter struct {
	http.ResponseWriter
	statusCode int
	written    bool
}

type rateLimitClient struct {
	tokens       float64
	lastRefill   time.Time
	lastSeen     time.Time
	blockedUntil time.Time
}

// RateLimiterConfig configures request rate limiting.
type RateLimiterConfig struct {
	RequestsLimit int
	Window        time.Duration
	KeyFunc       func(*http.Request) string
	BlockDuration time.Duration
}

// WriteHeader records the response status before forwarding it.
func (lrw *loggingResponseWriter) WriteHeader(code int) {
	if lrw.written {
		return
	}

	lrw.statusCode = code
	lrw.written = true
	lrw.ResponseWriter.WriteHeader(code)
}

// Write records an implicit 200 OK when the handler writes without
// explicitly calling WriteHeader.
func (lrw *loggingResponseWriter) Write(p []byte) (int, error) {
	if !lrw.written {
		lrw.WriteHeader(http.StatusOK)
	}

	return lrw.ResponseWriter.Write(p)
}

// Flush forwards flushing to the underlying ResponseWriter.
func (lrw *loggingResponseWriter) Flush() {
	if !lrw.written {
		lrw.WriteHeader(http.StatusOK)
	}

	if flusher, ok := lrw.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// Unwrap exposes the underlying ResponseWriter to http.ResponseController.
func (lrw *loggingResponseWriter) Unwrap() http.ResponseWriter {
	return lrw.ResponseWriter
}

// extractClientIP returns the client's IP address.
//
// Forwarding headers are only considered when the direct connection
// comes from a configured trusted proxy. Trusted proxy CIDRs should
// be supplied when calling this function.
func extractClientIP(
	r *http.Request,
	trustProxy bool,
	trustedProxies ...*net.IPNet,
) string {
	parseRemoteIP := func(addr string) net.IP {
		host, _, err := net.SplitHostPort(addr)
		if err != nil {
			host = strings.TrimSpace(addr)
		}

		return net.ParseIP(host)
	}

	remoteIP := parseRemoteIP(r.RemoteAddr)
	if remoteIP == nil {
		return strings.TrimSpace(r.RemoteAddr)
	}

	if !trustProxy || len(trustedProxies) == 0 {
		return remoteIP.String()
	}

	isTrusted := func(ip net.IP) bool {
		for _, network := range trustedProxies {
			if network != nil && network.Contains(ip) {
				return true
			}
		}

		return false
	}

	// Never trust forwarding headers from an untrusted direct peer.
	if !isTrusted(remoteIP) {
		return remoteIP.String()
	}

	xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For"))
	if xff == "" {
		return remoteIP.String()
	}

	parts := strings.Split(xff, ",")

	// Walk from the nearest proxy towards the original client.
	for i := len(parts) - 1; i >= 0; i-- {
		ip := net.ParseIP(strings.TrimSpace(parts[i]))
		if ip == nil {
			return remoteIP.String()
		}

		if !isTrusted(ip) {
			return ip.String()
		}
	}

	return remoteIP.String()
}

// parseTrustedProxies parses individual IP addresses and CIDR ranges.
func parseTrustedProxies(raw []string) ([]*net.IPNet, error) {
	var networks []*net.IPNet

	for _, value := range raw {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}

		if ip := net.ParseIP(value); ip != nil {
			if ip.To4() != nil {
				value += "/32"
			} else {
				value += "/128"
			}
		}

		_, network, err := net.ParseCIDR(value)
		if err != nil {
			return nil, fmt.Errorf("invalid trusted proxy %q: %w", value, err)
		}

		networks = append(networks, network)
	}

	return networks, nil
}

// makeWhitelist allows requests only from IP addresses in rawWhitelist.
//
// trustedProxyCIDRs should contain the IP addresses or CIDR ranges
// of proxies allowed to supply X-Forwarded-For.
func makeWhitelist(rawWhitelist string, trustProxy bool, trustedProxyCIDRs ...string) GeneralMiddleWare {
	trustedProxies, err := parseTrustedProxies(trustedProxyCIDRs)
	if err != nil {
		// Fail closed: an invalid proxy configuration must not bypass
		// the whitelist.
		log.Printf("network: invalid trusted proxy configuration: %v", err)
		trustedProxies = nil
	}

	allowed := make(map[string]struct{})

	for _, value := range strings.Split(rawWhitelist, ",") {
		value = strings.TrimSpace(value)

		if ip := net.ParseIP(value); ip != nil {
			allowed[ip.String()] = struct{}{}
		}
	}

	return func(handler http.Handler) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			clientIP := extractClientIP(r, trustProxy, trustedProxies...)

			if _, ok := allowed[clientIP]; !ok {
				Responses{}.RespondForbidden(w, r, "IP not allowed")
				return
			}

			handler.ServeHTTP(w, r)
		}
	}
}

// makeGeneral validates the Secret-Key request header against secretKey.
func makeGeneral(secretKey string) GeneralMiddleWare {
	return func(handler http.Handler) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			res := Responses{}
			headerKey := strings.TrimSpace(r.Header.Get("Secret-Key"))

			if headerKey == "" {
				res.RespondForbidden(w, r, "Secret-Key is required")
				return
			}

			if secretKey == "" ||
				subtle.ConstantTimeCompare([]byte(headerKey), []byte(secretKey)) != 1 {
				res.RespondForbidden(w, r, "Invalid Secret-Key")
				return
			}

			handler.ServeHTTP(w, r)
		}
	}
}

// logging logs the start and completion of each HTTP request.
func logging(handler http.Handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()

		lrw := &loggingResponseWriter{
			ResponseWriter: w,
			statusCode:     http.StatusOK,
		}

		log.Printf("[→] %s %s from %s", r.Method, r.RequestURI, r.RemoteAddr)

		handler.ServeHTTP(lrw, r)

		log.Printf(
			"[✓] %s %s → %d (%s)",
			r.Method,
			r.RequestURI,
			lrw.statusCode,
			time.Since(start),
		)
	}
}

func parseBearerClaim[T any](
	w http.ResponseWriter,
	r *http.Request,
	secretKey string,
) (*AppClaims[T], bool) {
	res := Responses{}

	authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
	if authHeader == "" {
		res.RespondUnauthorized(w, r)
		return nil, false
	}

	scheme, tokenStr, ok := strings.Cut(authHeader, " ")
	tokenStr = strings.TrimSpace(tokenStr)

	if !ok || !strings.EqualFold(scheme, "bearer") || tokenStr == "" {
		res.RespondUnauthorized(w, r)
		return nil, false
	}

	if secretKey == "" {
		log.Print("network: secretKey is empty")
		res.RespondInternalServerError(w, r)
		return nil, false
	}

	c, err := ParseToken[T](tokenStr, secretKey)
	if err != nil {
		res.RespondUnauthorized(w, r)
		return nil, false
	}

	return c, true
}

// makeAuth validates a Bearer token and adds its claims to the request context.
func makeAuth[T any](secretKey string) GeneralMiddleWare {
	return func(handler http.Handler) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			c, ok := parseBearerClaim[T](w, r, secretKey)
			if !ok {
				return
			}

			ctx := WithClaims(r.Context(), c)
			handler.ServeHTTP(w, r.WithContext(ctx))
		}
	}
}

// setRateLimitHeaders writes the standard rate-limit response headers.
func setRateLimitHeaders(w http.ResponseWriter, limit int, remaining int, resetAt time.Time) {
	if remaining < 0 {
		remaining = 0
	}

	w.Header().Set("X-RateLimit-Limit", strconv.Itoa(limit))
	w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(remaining))
	w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(resetAt.Unix(), 10))
}

// retryAfterSeconds rounds a duration up to the next whole second.
func retryAfterSeconds(duration time.Duration) int {
	seconds := int(math.Ceil(duration.Seconds()))
	if seconds < 1 {
		return 1
	}

	return seconds
}

// evictOldestClient removes the least recently used client record.
// The caller must hold the mutex.
func evictOldestClient(clients map[string]*rateLimitClient) {
	var oldestKey string
	var oldestTime time.Time
	found := false

	for key, record := range clients {
		if !found || record.lastSeen.Before(oldestTime) {
			oldestKey = key
			oldestTime = record.lastSeen
			found = true
		}
	}

	if found {
		delete(clients, oldestKey)
	}
}

// makeRateLimiter returns a thread-safe token bucket rate limiter and a stop
// function that shuts down its background cleanup goroutine.
func makeRateLimiter(cfg NetworkConfig) (GeneralMiddleWare, func()) {
	if cfg.RequestsLimit <= 0 {
		cfg.RequestsLimit = defaultRateLimit
	}

	if cfg.Window <= 0 {
		cfg.Window = defaultRateLimitWindow
	}

	if cfg.KeyFunc == nil {
		cfg.KeyFunc = func(r *http.Request) string {
			// Without explicitly configured trusted proxy CIDRs,
			// extractClientIP deliberately ignores X-Forwarded-For.
			return extractClientIP(r, cfg.TrustProxyForRateLimit)
		}
	}

	refillRate := float64(cfg.RequestsLimit) / cfg.Window.Seconds()

	var mu sync.Mutex
	clients := make(map[string]*rateLimitClient)

	stopCh := make(chan struct{})
	var stopOnce sync.Once
	stop := func() {
		stopOnce.Do(func() {
			close(stopCh)
		})
	}

	// Periodically remove inactive clients.
	// Active temporary blocks are retained.
	go func() {
		ticker := time.NewTicker(cleanupInterval)
		defer ticker.Stop()

		for {
			select {
			case <-stopCh:
				return
			case <-ticker.C:
				now := time.Now()

				mu.Lock()

				for key, record := range clients {
					if now.Sub(record.lastSeen) > clientExpiry &&
						!now.Before(record.blockedUntil) {
						delete(clients, key)
					}
				}

				mu.Unlock()
			}
		}
	}()

	mw := func(handler http.Handler) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			res := Responses{}

			key := cfg.KeyFunc(r)
			if strings.TrimSpace(key) == "" {
				// Avoid placing unrelated requests into an empty-key bucket.
				key = extractClientIP(r, false)
			}

			if strings.TrimSpace(key) == "" {
				key = r.RemoteAddr
			}

			if strings.TrimSpace(key) == "" {
				key = "unknown"
			}

			now := time.Now()

			mu.Lock()

			rec, exists := clients[key]
			if !exists {
				// Enforce a hard upper bound on tracked clients.
				if len(clients) >= maxTrackedClients {
					evictOldestClient(clients)
				}

				rec = &rateLimitClient{
					tokens:     float64(cfg.RequestsLimit),
					lastRefill: now,
					lastSeen:   now,
				}

				clients[key] = rec
			}

			rec.lastSeen = now

			// Check whether this client is temporarily blocked.
			if now.Before(rec.blockedUntil) {
				retryDuration := time.Until(rec.blockedUntil)
				retryAfter := retryAfterSeconds(retryDuration)

				setRateLimitHeaders(w, cfg.RequestsLimit, 0, rec.blockedUntil)
				w.Header().Set("Retry-After", strconv.Itoa(retryAfter))

				mu.Unlock()

				res.RespondTooManyRequests(w, r, "Rate limit exceeded. Temporarily blocked.")
				return
			}

			// Clear an expired block and reset its token bucket.
			if !rec.blockedUntil.IsZero() {
				rec.blockedUntil = time.Time{}
				rec.tokens = float64(cfg.RequestsLimit)
				rec.lastRefill = now
			}

			// Refill the token bucket.
			elapsed := now.Sub(rec.lastRefill).Seconds()
			if elapsed > 0 {
				rec.tokens += elapsed * refillRate
			}

			if rec.tokens > float64(cfg.RequestsLimit) {
				rec.tokens = float64(cfg.RequestsLimit)
			}

			rec.lastRefill = now

			// Reject requests when no token is available.
			if rec.tokens < 1 {
				var retryDuration time.Duration
				var resetAt time.Time

				if cfg.BlockDuration > 0 {
					rec.blockedUntil = now.Add(cfg.BlockDuration)
					retryDuration = cfg.BlockDuration
					resetAt = rec.blockedUntil
				} else {
					secondsUntilToken := (1 - rec.tokens) / refillRate
					retryDuration = time.Duration(
						math.Ceil(secondsUntilToken * float64(time.Second)),
					)
					resetAt = now.Add(retryDuration)
				}

				setRateLimitHeaders(w, cfg.RequestsLimit, 0, resetAt)
				w.Header().Set(
					"Retry-After",
					strconv.Itoa(retryAfterSeconds(retryDuration)),
				)

				mu.Unlock()

				res.RespondTooManyRequests(w, r, "Rate limit exceeded")
				return
			}

			// Consume one token.
			rec.tokens--

			remaining := int(rec.tokens)

			// Reset indicates when one additional token becomes available.
			secondsUntilToken := (1 - rec.tokens) / refillRate
			resetDuration := time.Duration(
				math.Ceil(secondsUntilToken * float64(time.Second)),
			)
			resetAt := now.Add(resetDuration)

			setRateLimitHeaders(w, cfg.RequestsLimit, remaining, resetAt)

			mu.Unlock()

			handler.ServeHTTP(w, r)
		}
	}

	return mw, stop
}

// ChainedMiddleware applies middleware in the order supplied.
//
// For example, ChainedMiddleware(handler, logging, makeAuth(...))
// executes logging before authentication.
func ChainedMiddleware(
	h http.HandlerFunc,
	middlewares ...GeneralMiddleWare,
) http.HandlerFunc {
	var wrap http.Handler = h

	for i := len(middlewares) - 1; i >= 0; i-- {
		if middlewares[i] != nil {
			wrap = middlewares[i](wrap)
		}
	}

	return http.HandlerFunc(wrap.ServeHTTP)
}
