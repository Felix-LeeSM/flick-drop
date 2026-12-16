package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"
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
