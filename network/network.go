package network

import (
	"errors"
	"net/http"
	"time"
)

type NetHandler struct {
	Mux         *http.ServeMux
	Middlewares map[string]GeneralMiddleWare
}

// NetworkConfig holds the secret keys and configuration used by default middlewares.
type NetworkConfig struct {
	JwtSecret              string
	Jwt2FASecret           string
	AppSecret              string
	Whitelist              string
	TrustedProxies         []string
	TrustProxyForRateLimit bool
	TrustProxyForWhitelist bool
	RequestsLimit          int
	Window                 time.Duration
	KeyFunc                func(*http.Request) string
	BlockDuration          time.Duration
}

// NewNetwork creates a NetHandler with the provided mux and custom middlewares.
func NewNetwork(mux *http.ServeMux, middlewares map[string]GeneralMiddleWare) *NetHandler {
	return &NetHandler{
		Mux:         mux,
		Middlewares: middlewares,
	}
}

// NewDefault creates a NetHandler with the default JWT, 2FA, app secret,
// whitelist, rate limiter, and logging middlewares.
func NewDefault[T any](mux *http.ServeMux, cfg NetworkConfig) (*NetHandler, error) {
	if mux == nil {
		return nil, errors.New("network: mux is required")
	}

	if cfg.JwtSecret == "" {
		return nil, errors.New("network: JwtSecret is required")
	}

	if cfg.Jwt2FASecret == "" {
		return nil, errors.New("network: Jwt2FASecret is required")
	}

	if cfg.JwtSecret == cfg.Jwt2FASecret {
		return nil, errors.New("network: JwtSecret and Jwt2FASecret must be different")
	}

	trustedProxies, err := parseTrustedProxies(cfg.TrustedProxies)
	if err != nil {
		return nil, err
	}

	if (cfg.TrustProxyForRateLimit || cfg.TrustProxyForWhitelist) && len(trustedProxies) == 0 {
		return nil, errors.New(
			"network: TrustedProxies is required when TrustProxyForWhitelist is enabled",
		)
	}

	// Use trusted proxy resolution for the default rate-limit key.
	// A custom KeyFunc supplied by the caller takes precedence.
	if cfg.KeyFunc == nil {
		cfg.KeyFunc = func(r *http.Request) string {
			return extractClientIP(
				r,
				cfg.TrustProxyForRateLimit,
				trustedProxies...,
			)
		}
	}

	mid := map[string]GeneralMiddleWare{
		"auth":        makeAuth[T](cfg.JwtSecret),
		"auth2FA":     makeAuth[T](cfg.Jwt2FASecret),
		"general":     makeGeneral(cfg.AppSecret),
		"rateLimiter": makeRateLimiter(cfg),
		"whitelist":   makeWhitelist(cfg.Whitelist, cfg.TrustProxyForWhitelist, cfg.TrustedProxies...),
		"logging":     logging,
	}

	return &NetHandler{
		Mux:         mux,
		Middlewares: mid,
	}, nil
}
