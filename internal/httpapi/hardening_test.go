package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/Felix-LeeSM/flick-drop/internal/piperelay"
	"github.com/Felix-LeeSM/flick-drop/internal/requests"
)

// Ingress routes /api straight to flick-api, so nginx headers never reach these responses.
func TestResponsesCarryNosniff(t *testing.T) {
	router := newTestRouter(t)

	cases := []struct {
		name, method, path string
	}{
		{"healthz", http.MethodGet, "/healthz"},
		{"config", http.MethodGet, "/api/config"},
		{"missing secret (error body)", http.MethodGet, "/api/secrets/does-not-exist"},
		{"options preflight", http.MethodOptions, "/api/secrets"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			resp := httptest.NewRecorder()
			router.ServeHTTP(resp, req)
			if got := resp.Header().Get("X-Content-Type-Options"); got != "nosniff" {
				t.Fatalf("X-Content-Type-Options = %q, want nosniff (status %d)", got, resp.Code)
			}
		})
	}
}

// A nil store makes getSecretMetadata panic, exercising the real Recoverer wiring.
func TestRouterRecoversFromHandlerPanic(t *testing.T) {
	router := NewRouter(nil, nil, Options{PayloadInlineMaxBytes: 1024})

	req := httptest.NewRequest(http.MethodGet, "/api/secrets/boom", nil)
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	if resp.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 from recovered panic", resp.Code)
	}
	// Recoverer is mounted outside cors, so a recovered 500 still carries nosniff.
	if got := resp.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("recovered-panic response X-Content-Type-Options = %q, want nosniff", got)
	}
}

func TestSecretsMetadataCarriesNoStore(t *testing.T) {
	router := NewRouter(nil, nil, Options{PayloadInlineMaxBytes: 1024})

	for _, path := range []string{"/api/secrets", "/api/secrets/does-not-exist"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, req)
		if got := resp.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("GET %s Cache-Control = %q, want no-store", path, got)
		}
	}
}

func TestSecretFinalizeAndPipeActionsAreRateLimited(t *testing.T) {
	router := NewRouter(nil, nil, Options{OpenRatePerMinute: 2})

	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/secrets/id-"+string(rune('a'+i))+"/finalize", nil)
		req.RemoteAddr = "198.51.100.10:12345"
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code == http.StatusTooManyRequests {
			t.Fatalf("finalize request %d unexpectedly rate limited", i+1)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/api/secrets/id-c/finalize", nil)
	req.RemoteAddr = "198.51.100.10:12345"
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("3rd finalize request across rotating IDs = %d, want 429", rec.Code)
	}

	for i := 0; i < pipeStatusRatePerMinute; i++ {
		req := httptest.NewRequest(http.MethodGet, "/api/pipe/receive", nil)
		req.RemoteAddr = "198.51.100.11:12345"
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code == http.StatusTooManyRequests {
			t.Fatalf("pipe receive request %d unexpectedly rate limited", i+1)
		}
	}
	pipeReq := httptest.NewRequest(http.MethodGet, "/api/pipe/receive", nil)
	pipeReq.RemoteAddr = "198.51.100.11:12345"
	pipeRec := httptest.NewRecorder()
	router.ServeHTTP(pipeRec, pipeReq)
	if pipeRec.Code != http.StatusTooManyRequests {
		t.Fatalf("pipe receive beyond limit = %d, want 429", pipeRec.Code)
	}
}

func TestPipeJoinIPv6Prefix48AndGlobalRateLimits(t *testing.T) {
	router := NewRouter(nil, nil, Options{OpenRatePerMinute: 2})

	// Rotating /64 subnets inside one /48 must hit the /48 cap (2 * 5 = 10/min).
	for i := 0; i < 2*ipv6PrefixMultiplier; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/pipe/join", nil)
		req.RemoteAddr = "[2001:db8:abcd:" + strconv.FormatInt(int64(i+1), 16) + "::1]:12345"
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code == http.StatusTooManyRequests {
			t.Fatalf("IPv6 /48 request %d unexpectedly rate limited", i+1)
		}
	}
	over := httptest.NewRequest(http.MethodPost, "/api/pipe/join", nil)
	over.RemoteAddr = "[2001:db8:abcd:ffff::1]:12345"
	overRec := httptest.NewRecorder()
	router.ServeHTTP(overRec, over)
	if overRec.Code != http.StatusTooManyRequests {
		t.Fatalf("IPv6 /48 beyond aggregate cap = %d, want 429", overRec.Code)
	}

	// Distinct IPv4 networks must still hit the 300/min global /join budget.
	globalRouter := NewRouter(nil, nil, Options{OpenRatePerMinute: 10})
	for i := 0; i < pipeJoinGlobalRatePerMinute; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/pipe/join", nil)
		req.RemoteAddr = "198.51." + strconv.Itoa(i/200+1) + "." + strconv.Itoa(i%200+1) + ":12345"
		rec := httptest.NewRecorder()
		globalRouter.ServeHTTP(rec, req)
		if rec.Code == http.StatusTooManyRequests {
			t.Fatalf("global /join request %d unexpectedly rate limited", i+1)
		}
	}
	overGlobal := httptest.NewRequest(http.MethodPost, "/api/pipe/join", nil)
	overGlobal.RemoteAddr = "203.0.113.99:12345"
	overGlobalRec := httptest.NewRecorder()
	globalRouter.ServeHTTP(overGlobalRec, overGlobal)
	if overGlobalRec.Code != http.StatusTooManyRequests {
		t.Fatalf("global /join beyond budget = %d, want 429", overGlobalRec.Code)
	}
}

func TestPipeSendRejectsInvalidKindAndOversizedContentLength(t *testing.T) {
	coord := &piperelay.Coordinator{}
	router := NewRouter(nil, nil, Options{
		MaxFileBytes:    1024,
		PipeCoordinator: coord,
	})

	badKind := httptest.NewRequest(http.MethodPost, "/api/pipe/send", strings.NewReader("hi"))
	badKind.Header.Set(pipeCodeHeader, "123456")
	badKind.Header.Set(pipeSenderHeader, "tok")
	badKind.Header.Set("Flick-Kind", "executable")
	badRec := httptest.NewRecorder()
	router.ServeHTTP(badRec, badKind)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("invalid Flick-Kind status = %d, want 400", badRec.Code)
	}

	tooBig := httptest.NewRequest(http.MethodPost, "/api/pipe/send", nil)
	tooBig.ContentLength = 1024*1024 + 1
	tooBig.Header.Set(pipeCodeHeader, "123456")
	tooBig.Header.Set(pipeSenderHeader, "tok")
	tooBig.Header.Set("Flick-Kind", "file")
	bigRec := httptest.NewRecorder()
	router.ServeHTTP(bigRec, tooBig)
	if bigRec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized Content-Length status = %d, want 413", bigRec.Code)
	}

	longName := httptest.NewRequest(http.MethodPost, "/api/pipe/send", strings.NewReader("hi"))
	longName.Header.Set(pipeCodeHeader, "123456")
	longName.Header.Set(pipeSenderHeader, "tok")
	longName.Header.Set("Flick-Kind", "file")
	longName.Header.Set("Flick-Encrypted-Filename", strings.Repeat("a", pipeEncryptedFilenameMaxBytes+1))
	longRec := httptest.NewRecorder()
	router.ServeHTTP(longRec, longName)
	if longRec.Code != http.StatusBadRequest {
		t.Fatalf("oversized Flick-Encrypted-Filename status = %d, want 400", longRec.Code)
	}
}

func TestCreateInitIPv6Prefix48AndSecretMetadataRateLimits(t *testing.T) {
	router := NewRouter(nil, nil, Options{CreateRatePerMinute: 2})

	for _, path := range []string{"/api/pipe/init", "/api/secrets"} {
		for i := 0; i < 2*ipv6PrefixMultiplier; i++ {
			req := httptest.NewRequest(http.MethodPost, path, nil)
			req.RemoteAddr = "[2001:db8:cafe:" + strconv.FormatInt(int64(i+1), 16) + "::1]:12345"
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code == http.StatusTooManyRequests {
				t.Fatalf("%s IPv6 /48 request %d unexpectedly rate limited", path, i+1)
			}
		}
		over := httptest.NewRequest(http.MethodPost, path, nil)
		over.RemoteAddr = "[2001:db8:cafe:ffff::1]:12345"
		overRec := httptest.NewRecorder()
		router.ServeHTTP(overRec, over)
		if overRec.Code != http.StatusTooManyRequests {
			t.Fatalf("%s IPv6 /48 beyond aggregate cap = %d, want 429", path, overRec.Code)
		}
	}

	metaRouter := NewRouter(nil, nil, Options{})
	for i := 0; i < secretMetadataRatePerMinute; i++ {
		req := httptest.NewRequest(http.MethodGet, "/api/secrets/id-"+strconv.Itoa(i), nil)
		req.RemoteAddr = "198.51.100.77:12345"
		rec := httptest.NewRecorder()
		metaRouter.ServeHTTP(rec, req)
		if rec.Code == http.StatusTooManyRequests {
			t.Fatalf("GET /api/secrets/{id} request %d unexpectedly rate limited", i+1)
		}
	}
	overMeta := httptest.NewRequest(http.MethodGet, "/api/secrets/id-over", nil)
	overMeta.RemoteAddr = "198.51.100.77:12345"
	overMetaRec := httptest.NewRecorder()
	metaRouter.ServeHTTP(overMetaRec, overMeta)
	if overMetaRec.Code != http.StatusTooManyRequests {
		t.Fatalf("GET /api/secrets/{id} beyond limit = %d, want 429", overMetaRec.Code)
	}
}

func TestAllPublicAPIRoutesEnforceRateLimiting(t *testing.T) {
	// Every public /api/* route except explicitly allowlisted static config must hit 429 under load.
	allowlist := map[string]bool{
		"GET /api/config": true,
	}

	router := NewRouter(nil, nil, Options{
		OpenRatePerMinute:   2,
		CreateRatePerMinute: 2,
		RequestStore:        &requests.Store{},
		PipeCoordinator:     &piperelay.Coordinator{},
	})
	routes, ok := router.(chi.Routes)
	if !ok {
		t.Fatalf("router %T does not implement chi.Routes", router)
	}

	var checked int
	err := chi.Walk(routes, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if !strings.HasPrefix(route, "/api/") {
			return nil
		}
		key := method + " " + route
		if allowlist[key] {
			return nil
		}
		checked++

		// Fresh router per route so shared buckets (e.g. pipe_action) never mask another route's wiring.
		fresh := NewRouter(nil, nil, Options{
			OpenRatePerMinute:   2,
			CreateRatePerMinute: 2,
			RequestStore:        &requests.Store{},
			PipeCoordinator:     &piperelay.Coordinator{},
		})
		path := strings.ReplaceAll(route, "{id}", "test-id-123")
		hit429 := false
		for i := 0; i <= pipeStatusRatePerMinute; i++ {
			req := httptest.NewRequest(method, path, nil)
			req.RemoteAddr = "198.51.100.200:12345"
			rec := httptest.NewRecorder()
			fresh.ServeHTTP(rec, req)
			if rec.Code == http.StatusTooManyRequests {
				hit429 = true
				break
			}
		}
		if !hit429 {
			t.Errorf("public route %s did not return 429 after %d requests (missing rate limiter?)", key, pipeStatusRatePerMinute+1)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("chi.Walk: %v", err)
	}
	if checked < 20 {
		t.Fatalf("checked only %d public /api/* routes, expected >= 20", checked)
	}
}

func TestAllPublicAPIRoutesEnforceSecurityHeaders(t *testing.T) {
	// Every public /api/* route must emit nosniff and, except static config, Cache-Control: no-store.
	cacheableAllowlist := map[string]bool{
		"GET /api/config": true,
	}

	router := NewRouter(nil, nil, Options{
		OpenRatePerMinute:   60,
		CreateRatePerMinute: 60,
		RequestStore:        &requests.Store{},
		PipeCoordinator:     &piperelay.Coordinator{},
	})
	routes, ok := router.(chi.Routes)
	if !ok {
		t.Fatalf("router %T does not implement chi.Routes", router)
	}

	var checked int
	err := chi.Walk(routes, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if !strings.HasPrefix(route, "/api/") {
			return nil
		}
		key := method + " " + route
		checked++

		path := strings.ReplaceAll(route, "{id}", "test-id-123")
		req := httptest.NewRequest(method, path, nil)
		req.RemoteAddr = "198.51.100.201:12345"
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("public route %s X-Content-Type-Options = %q, want nosniff (status %d)", key, got, rec.Code)
		}
		if !cacheableAllowlist[key] {
			if got := rec.Header().Get("Cache-Control"); got != "no-store" {
				t.Errorf("public route %s Cache-Control = %q, want no-store (status %d)", key, got, rec.Code)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("chi.Walk: %v", err)
	}
	if checked < 20 {
		t.Fatalf("checked only %d public /api/* routes, expected >= 20", checked)
	}
}
