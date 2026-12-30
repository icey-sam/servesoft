package network

import (
	"errors"
	"net/http"
	"time"
)

type NetHandler struct {
	Mux         *http.ServeMux
	Middlewares map[string]GeneralMiddleWare
	Stop        func()
}

// NetworkConfig holds the secret keys and configuration used by default middlewares.
type NetworkConfig struct {
	JwtSecret              string
	Jwt2FASecret           string
	ClientJwtSecret        string
	ClientJwt2FASecret     string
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

// buildDefaultMiddlewares validates NetworkConfig and constructs the shared
// non-auth middlewares once so role-specific constructors stay in sync.
func buildDefaultMiddlewares(mux *http.ServeMux, cfg NetworkConfig) (map[string]GeneralMiddleWare, func(), error) {
	rateLimiter, stopRateLimiter := makeRateLimiter(cfg)
	if mux == nil {
		return nil, stopRateLimiter, errors.New("network: mux is required")
	}

	if cfg.JwtSecret == "" {
		return nil, stopRateLimiter, errors.New("network: JwtSecret is required")
	}

	if cfg.Jwt2FASecret == "" {
		return nil, stopRateLimiter, errors.New("network: Jwt2FASecret is required")
	}

	if cfg.JwtSecret == cfg.Jwt2FASecret {
		return nil, stopRateLimiter, errors.New("network: JwtSecret and Jwt2FASecret must be different")
	}

	trustedProxies, err := parseTrustedProxies(cfg.TrustedProxies)
	if err != nil {
		return nil, stopRateLimiter, err
	}

	if (cfg.TrustProxyForRateLimit || cfg.TrustProxyForWhitelist) && len(trustedProxies) == 0 {
		return nil, stopRateLimiter, errors.New(
			"network: TrustedProxies is required when TrustProxyForRateLimit|TrustProxyForWhitelist is enabled",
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

	return map[string]GeneralMiddleWare{
		"general":     makeGeneral(cfg.AppSecret),
		"rateLimiter": rateLimiter,
		"whitelist":   makeWhitelist(cfg.Whitelist, cfg.TrustProxyForWhitelist, cfg.TrustedProxies...),
		"logging":     logging,
	}, stopRateLimiter, nil
}

// NewNetwork creates a NetHandler with the provided mux and custom middlewares.
func NewNetwork(mux *http.ServeMux, middlewares map[string]GeneralMiddleWare) *NetHandler {
	return &NetHandler{
		Mux:         mux,
		Middlewares: middlewares,
	}
}

// NewDefaultWithRoles creates a NetHandler with separate JWT and 2FA auth
// middlewares for admin (A) and client (C) claims.
func NewDefaultWithRoles[A, C any](mux *http.ServeMux, cfg NetworkConfig) (*NetHandler, error) {
	if cfg.ClientJwtSecret == "" {
		return nil, errors.New("network: ClientJwtSecret is required")
	}

	if cfg.ClientJwt2FASecret == "" {
		return nil, errors.New("network: ClientJwt2FASecret is required")
	}

	if cfg.ClientJwtSecret == cfg.ClientJwt2FASecret {
		return nil, errors.New("network: ClientJwtSecret and ClientJwt2FASecret must be different")
	}

	if cfg.ClientJwtSecret == cfg.JwtSecret || cfg.ClientJwtSecret == cfg.Jwt2FASecret {
		return nil, errors.New("network: ClientJwtSecret must not match admin JWT secrets")
	}

	if cfg.ClientJwt2FASecret == cfg.JwtSecret || cfg.ClientJwt2FASecret == cfg.Jwt2FASecret {
		return nil, errors.New("network: ClientJwt2FASecret must not match admin JWT secrets")
	}

	mid, stop, err := buildDefaultMiddlewares(mux, cfg)
	if err != nil {
		return nil, err
	}

	mid["adminAuth"] = makeAuth[A](cfg.JwtSecret)
	mid["adminAuth2FA"] = makeAuth[A](cfg.Jwt2FASecret)
	mid["clientAuth"] = makeAuth[C](cfg.ClientJwtSecret)
	mid["clientAuth2FA"] = makeAuth[C](cfg.ClientJwt2FASecret)

	return &NetHandler{
		Mux:         mux,
		Middlewares: mid,
		Stop:        stop,
	}, nil
}

func NewDefault[T any](mux *http.ServeMux, cfg NetworkConfig) (*NetHandler, error) {
	mid, stop, err := buildDefaultMiddlewares(mux, cfg)
	if err != nil {
		return nil, err
	}

	mid["auth"] = makeAuth[T](cfg.JwtSecret)
	mid["auth2FA"] = makeAuth[T](cfg.Jwt2FASecret)

	return &NetHandler{
		Mux:         mux,
		Middlewares: mid,
		Stop:        stop,
	}, nil
}
