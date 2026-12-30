package network

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestExtractClientIP(t *testing.T) {
	trusted, err := parseTrustedProxies([]string{"10.0.0.0/8"})
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name       string
		remoteAddr string
		xff        string
		trustProxy bool
		trusted    []*net.IPNet
		want       string
	}{
		{
			name:       "direct client",
			remoteAddr: "192.0.2.10:1234",
			want:       "192.0.2.10",
		},
		{
			name:       "proxy disabled ignores forwarded header",
			remoteAddr: "10.0.0.2:1234",
			xff:        "198.51.100.10",
			want:       "10.0.0.2",
		},
		{
			name:       "untrusted proxy cannot spoof client IP",
			remoteAddr: "192.0.2.10:1234",
			xff:        "198.51.100.10",
			trustProxy: true,
			trusted:    trusted,
			want:       "192.0.2.10",
		},
		{
			name:       "trusted proxy resolves client IP",
			remoteAddr: "10.0.0.2:1234",
			xff:        "198.51.100.10",
			trustProxy: true,
			trusted:    trusted,
			want:       "198.51.100.10",
		},
		{
			name:       "trusted proxy chain",
			remoteAddr: "10.0.0.2:1234",
			xff:        "198.51.100.10, 10.0.0.1",
			trustProxy: true,
			trusted:    trusted,
			want:       "198.51.100.10",
		},
		{
			name:       "invalid forwarded IP falls back to remote IP",
			remoteAddr: "10.0.0.2:1234",
			xff:        "invalid-ip",
			trustProxy: true,
			trusted:    trusted,
			want:       "10.0.0.2",
		},
		{
			name:       "missing remote port",
			remoteAddr: "192.0.2.20",
			want:       "192.0.2.20",
		},
		{
			name:       "IPv6 remote address",
			remoteAddr: "[2001:db8::1]:1234",
			want:       "2001:db8::1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = tt.remoteAddr
			req.Header.Set("X-Forwarded-For", tt.xff)

			got := extractClientIP(req, tt.trustProxy, tt.trusted...)

			if got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestParseTrustedProxies(t *testing.T) {
	tests := []struct {
		name    string
		input   []string
		count   int
		wantErr bool
	}{
		{
			name:  "IPv4 address",
			input: []string{"127.0.0.1"},
			count: 1,
		},
		{
			name:  "IPv6 address",
			input: []string{"::1"},
			count: 1,
		},
		{
			name:  "CIDR ranges",
			input: []string{"10.0.0.0/8", "192.168.0.0/16"},
			count: 2,
		},
		{
			name:  "empty entries ignored",
			input: []string{"", "  ", "127.0.0.1"},
			count: 1,
		},
		{
			name:    "invalid IP",
			input:   []string{"not-an-ip"},
			wantErr: true,
		},
		{
			name:    "invalid CIDR",
			input:   []string{"10.0.0.0/99"},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseTrustedProxies(tt.input)

			if (err != nil) != tt.wantErr {
				t.Fatalf("error = %v, wantErr = %v", err, tt.wantErr)
			}

			if !tt.wantErr && len(got) != tt.count {
				t.Fatalf("got %d networks, want %d", len(got), tt.count)
			}
		})
	}
}

func TestMakeWhitelist(t *testing.T) {
	tests := []struct {
		name       string
		whitelist  string
		remoteAddr string
		xff        string
		trustProxy bool
		proxies    []string
		wantStatus int
	}{
		{
			name:       "allowed direct IP",
			whitelist:  "192.0.2.10",
			remoteAddr: "192.0.2.10:1234",
			wantStatus: http.StatusOK,
		},
		{
			name:       "blocked direct IP",
			whitelist:  "192.0.2.10",
			remoteAddr: "192.0.2.20:1234",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "allowed client behind trusted proxy",
			whitelist:  "198.51.100.10",
			remoteAddr: "10.0.0.2:1234",
			xff:        "198.51.100.10",
			trustProxy: true,
			proxies:    []string{"10.0.0.0/8"},
			wantStatus: http.StatusOK,
		},
		{
			name:       "untrusted peer cannot spoof whitelist",
			whitelist:  "198.51.100.10",
			remoteAddr: "192.0.2.20:1234",
			xff:        "198.51.100.10",
			trustProxy: true,
			proxies:    []string{"10.0.0.0/8"},
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "proxy trust disabled uses remote IP",
			whitelist:  "10.0.0.2",
			remoteAddr: "10.0.0.2:1234",
			xff:        "198.51.100.10",
			trustProxy: false,
			proxies:    []string{"10.0.0.0/8"},
			wantStatus: http.StatusOK,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			middleware := makeWhitelist(
				tt.whitelist,
				tt.trustProxy,
				tt.proxies...,
			)

			handler := middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
			}))

			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = tt.remoteAddr
			req.Header.Set("X-Forwarded-For", tt.xff)

			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body = %s",
					rec.Code, tt.wantStatus, rec.Body.String())
			}
		})
	}
}

func TestMakeGeneral(t *testing.T) {
	const secret = "test-secret"

	tests := []struct {
		name       string
		header     string
		secret     string
		wantStatus int
	}{
		{
			name:       "valid secret",
			header:     secret,
			secret:     secret,
			wantStatus: http.StatusOK,
		},
		{
			name:       "missing secret",
			secret:     secret,
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "invalid secret",
			header:     "wrong-secret",
			secret:     secret,
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "empty configured secret",
			header:     secret,
			secret:     "",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "whitespace around header",
			header:     "  " + secret + "  ",
			secret:     secret,
			wantStatus: http.StatusOK,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := makeGeneral(tt.secret)(
				http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.WriteHeader(http.StatusOK)
				}),
			)

			req := httptest.NewRequest(http.MethodGet, "/", nil)

			if tt.header != "" {
				req.Header.Set("Secret-Key", tt.header)
			}

			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body = %s",
					rec.Code, tt.wantStatus, rec.Body.String())
			}
		})
	}
}

func TestLoggingResponseWriter(t *testing.T) {
	t.Run("implicit status is OK", func(t *testing.T) {
		rec := httptest.NewRecorder()
		lrw := &loggingResponseWriter{
			ResponseWriter: rec,
			statusCode:     http.StatusOK,
		}

		_, err := lrw.Write([]byte("hello"))
		if err != nil {
			t.Fatal(err)
		}

		if lrw.statusCode != http.StatusOK {
			t.Fatalf("status = %d, want %d", lrw.statusCode, http.StatusOK)
		}

		if rec.Body.String() != "hello" {
			t.Fatalf("body = %q, want %q", rec.Body.String(), "hello")
		}
	})

	t.Run("explicit status is preserved", func(t *testing.T) {
		rec := httptest.NewRecorder()
		lrw := &loggingResponseWriter{
			ResponseWriter: rec,
			statusCode:     http.StatusOK,
		}

		lrw.WriteHeader(http.StatusCreated)
		lrw.WriteHeader(http.StatusInternalServerError)

		if lrw.statusCode != http.StatusCreated {
			t.Fatalf("status = %d, want %d", lrw.statusCode, http.StatusCreated)
		}
	})

	t.Run("flush writes implicit OK", func(t *testing.T) {
		rec := httptest.NewRecorder()
		lrw := &loggingResponseWriter{
			ResponseWriter: rec,
			statusCode:     http.StatusOK,
		}

		lrw.Flush()

		if !lrw.written {
			t.Fatal("expected response writer to be marked written")
		}

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
		}
	})

	t.Run("unwrap returns underlying writer", func(t *testing.T) {
		rec := httptest.NewRecorder()
		lrw := &loggingResponseWriter{ResponseWriter: rec}

		if lrw.Unwrap() != rec {
			t.Fatal("Unwrap() did not return underlying ResponseWriter")
		}
	})
}

func TestLogging(t *testing.T) {
	tests := []struct {
		name       string
		writeBody  bool
		status     int
		wantStatus int
	}{
		{
			name:       "implicit OK",
			writeBody:  true,
			wantStatus: http.StatusOK,
		},
		{
			name:       "explicit status",
			status:     http.StatusCreated,
			wantStatus: http.StatusCreated,
		},
		{
			name:       "no response written",
			wantStatus: http.StatusOK,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := logging(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tt.status != 0 {
					w.WriteHeader(tt.status)
				}

				if tt.writeBody {
					_, _ = w.Write([]byte("response"))
				}
			}))

			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/", nil)

			handler.ServeHTTP(rec, req)

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
		})
	}
}

func TestSetRateLimitHeaders(t *testing.T) {
	rec := httptest.NewRecorder()
	resetAt := time.Unix(1700000000, 0)

	setRateLimitHeaders(rec, 100, 50, resetAt)

	if got := rec.Header().Get("X-RateLimit-Limit"); got != "100" {
		t.Fatalf("limit = %q, want 100", got)
	}

	if got := rec.Header().Get("X-RateLimit-Remaining"); got != "50" {
		t.Fatalf("remaining = %q, want 50", got)
	}

	if got := rec.Header().Get("X-RateLimit-Reset"); got != "1700000000" {
		t.Fatalf("reset = %q, want 1700000000", got)
	}

	setRateLimitHeaders(rec, 100, -1, resetAt)

	if got := rec.Header().Get("X-RateLimit-Remaining"); got != "0" {
		t.Fatalf("negative remaining should be clamped to 0, got %q", got)
	}
}

func TestRetryAfterSeconds(t *testing.T) {
	tests := []struct {
		duration time.Duration
		want     int
	}{
		{duration: 0, want: 1},
		{duration: 100 * time.Millisecond, want: 1},
		{duration: time.Second, want: 1},
		{duration: 1100 * time.Millisecond, want: 2},
		{duration: 5 * time.Second, want: 5},
	}

	for _, tt := range tests {
		got := retryAfterSeconds(tt.duration)
		if got != tt.want {
			t.Errorf("retryAfterSeconds(%v) = %d, want %d",
				tt.duration, got, tt.want)
		}
	}
}

func TestEvictOldestClient(t *testing.T) {
	now := time.Now()

	clients := map[string]*rateLimitClient{
		"old": {
			lastSeen: now.Add(-3 * time.Minute),
		},
		"middle": {
			lastSeen: now.Add(-2 * time.Minute),
		},
		"new": {
			lastSeen: now.Add(-time.Minute),
		},
	}

	evictOldestClient(clients)

	if _, exists := clients["old"]; exists {
		t.Fatal("oldest client was not evicted")
	}

	if len(clients) != 2 {
		t.Fatalf("client count = %d, want 2", len(clients))
	}
}

func TestMakeRateLimiter(t *testing.T) {
	newHandler := func(cfg NetworkConfig) http.Handler {
		mw, stop := makeRateLimiter(cfg)
		t.Cleanup(stop)

		return mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
	}

	t.Run("allows requests within limit", func(t *testing.T) {
		handler := newHandler(NetworkConfig{
			RequestsLimit: 2,
			Window:        time.Minute,
			KeyFunc: func(r *http.Request) string {
				return "client-1"
			},
		})

		for i := 0; i < 2; i++ {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

			if rec.Code != http.StatusOK {
				t.Fatalf("request %d: status = %d, want %d",
					i+1, rec.Code, http.StatusOK)
			}
		}
	})

	t.Run("rejects requests exceeding limit", func(t *testing.T) {
		handler := newHandler(NetworkConfig{
			RequestsLimit: 1,
			Window:        time.Minute,
			KeyFunc: func(r *http.Request) string {
				return "client-1"
			},
		})

		first := httptest.NewRecorder()
		handler.ServeHTTP(first, httptest.NewRequest(http.MethodGet, "/", nil))

		if first.Code != http.StatusOK {
			t.Fatalf("first request status = %d, want %d", first.Code, http.StatusOK)
		}

		second := httptest.NewRecorder()
		handler.ServeHTTP(second, httptest.NewRequest(http.MethodGet, "/", nil))

		if second.Code != http.StatusTooManyRequests {
			t.Fatalf("second request status = %d, want %d",
				second.Code, http.StatusTooManyRequests)
		}

		if second.Header().Get("Retry-After") == "" {
			t.Fatal("expected Retry-After header")
		}

		if got := second.Header().Get("X-RateLimit-Limit"); got != "1" {
			t.Fatalf("limit header = %q, want 1", got)
		}

		if got := second.Header().Get("X-RateLimit-Remaining"); got != "0" {
			t.Fatalf("remaining header = %q, want 0", got)
		}
	})

	t.Run("same policy applies to every client", func(t *testing.T) {
		handler := newHandler(NetworkConfig{
			RequestsLimit: 2,
			Window:        time.Minute,
			KeyFunc: func(r *http.Request) string {
				return r.Header.Get("X-Test-Client")
			},
		})

		for _, client := range []string{"client-a", "client-b"} {
			for request := 1; request <= 3; request++ {
				req := httptest.NewRequest(http.MethodGet, "/", nil)
				req.Header.Set("X-Test-Client", client)

				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, req)

				wantStatus := http.StatusOK
				if request == 3 {
					wantStatus = http.StatusTooManyRequests
				}

				if rec.Code != wantStatus {
					t.Fatalf(
						"%s request %d: status = %d, want %d",
						client, request, rec.Code, wantStatus,
					)
				}

				if got := rec.Header().Get("X-RateLimit-Limit"); got != "2" {
					t.Fatalf("%s: limit = %q, want 2", client, got)
				}
			}
		}
	})

	t.Run("different clients have independent buckets", func(t *testing.T) {
		handler := newHandler(NetworkConfig{
			RequestsLimit: 1,
			Window:        time.Minute,
			KeyFunc: func(r *http.Request) string {
				return r.Header.Get("X-Test-Client")
			},
		})

		for _, client := range []string{"client-a", "client-b"} {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Header.Set("X-Test-Client", client)

			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("%s: status = %d, want %d",
					client, rec.Code, http.StatusOK)
			}
		}
	})

	t.Run("temporary block is enforced", func(t *testing.T) {
		handler := newHandler(NetworkConfig{
			RequestsLimit: 1,
			Window:        time.Minute,
			BlockDuration: time.Minute,
			KeyFunc: func(r *http.Request) string {
				return "blocked-client"
			},
		})

		first := httptest.NewRecorder()
		handler.ServeHTTP(first, httptest.NewRequest(http.MethodGet, "/", nil))

		second := httptest.NewRecorder()
		handler.ServeHTTP(second, httptest.NewRequest(http.MethodGet, "/", nil))

		if second.Code != http.StatusTooManyRequests {
			t.Fatalf("second request status = %d, want %d",
				second.Code, http.StatusTooManyRequests)
		}

		third := httptest.NewRecorder()
		handler.ServeHTTP(third, httptest.NewRequest(http.MethodGet, "/", nil))

		if third.Code != http.StatusTooManyRequests {
			t.Fatalf("third request status = %d, want %d",
				third.Code, http.StatusTooManyRequests)
		}
	})

	t.Run("empty custom key falls back to remote IP", func(t *testing.T) {
		handler := newHandler(NetworkConfig{
			RequestsLimit: 1,
			Window:        time.Minute,
			KeyFunc: func(r *http.Request) string {
				return ""
			},
		})

		for _, remote := range []string{
			"192.0.2.1:1000",
			"192.0.2.2:1000",
		} {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = remote

			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("%s: status = %d, want %d",
					remote, rec.Code, http.StatusOK)
			}
		}
	})

	t.Run("default configuration is applied", func(t *testing.T) {
		handler := newHandler(NetworkConfig{
			KeyFunc: func(r *http.Request) string {
				return "default-client"
			},
		})

		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
		}

		if got := rec.Header().Get("X-RateLimit-Limit"); got != strconv.Itoa(defaultRateLimit) {
			t.Fatalf("default limit = %q, want %d", got, defaultRateLimit)
		}
	})

	t.Run("default key uses direct remote IP", func(t *testing.T) {
		handler := newHandler(NetworkConfig{
			RequestsLimit: 1,
			Window:        time.Minute,
		})

		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = "192.0.2.10:1234"
		req.Header.Set("X-Forwarded-For", "198.51.100.10")

		first := httptest.NewRecorder()
		handler.ServeHTTP(first, req)

		if first.Code != http.StatusOK {
			t.Fatalf("first request status = %d, want %d", first.Code, http.StatusOK)
		}

		// Same direct IP should share the same bucket, regardless of XFF.
		req = httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = "192.0.2.10:5678"
		req.Header.Set("X-Forwarded-For", "203.0.113.20")

		second := httptest.NewRecorder()
		handler.ServeHTTP(second, req)

		if second.Code != http.StatusTooManyRequests {
			t.Fatalf("second request status = %d, want %d",
				second.Code, http.StatusTooManyRequests)
		}
	})
}

func TestChainedMiddleware(t *testing.T) {
	var order []string

	first := func(next http.Handler) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			order = append(order, "first-before")
			next.ServeHTTP(w, r)
			order = append(order, "first-after")
		}
	}

	second := func(next http.Handler) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			order = append(order, "second-before")
			next.ServeHTTP(w, r)
			order = append(order, "second-after")
		}
	}

	final := func(w http.ResponseWriter, r *http.Request) {
		order = append(order, "handler")
		w.WriteHeader(http.StatusOK)
	}

	handler := ChainedMiddleware(final, first, second, nil)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)

	handler.ServeHTTP(rec, req)

	want := []string{
		"first-before",
		"second-before",
		"handler",
		"second-after",
		"first-after",
	}

	if strings.Join(order, ",") != strings.Join(want, ",") {
		t.Fatalf("execution order = %v, want %v", order, want)
	}

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
}
