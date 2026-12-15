package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Aditya886/AnimeLive-Backend/internal/api/middleware"
	"github.com/Aditya886/AnimeLive-Backend/internal/config"
	"github.com/golang-jwt/jwt/v5"
	"github.com/rs/zerolog"
)

func TestSecurityInvalidAndExpiredTokensRejected(t *testing.T) {
	srv, key, issuer := testEnv(t)

	expClaims := jwt.MapClaims{
		"sub": "user-1",
		"iss": issuer,
		"aud": "authenticated",
		"exp": time.Now().Add(-10 * time.Minute).Unix(),
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, expClaims)
	tok.Header["kid"] = "test-kid"
	expiredToken, err := tok.SignedString(key)
	if err != nil {
		t.Fatalf("sign expired token: %v", err)
	}

	protectedPaths := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/favorites"},
		{http.MethodPut, "/api/v1/profile"},
		{http.MethodGet, "/api/v1/settings/theme"},
		{http.MethodPost, "/api/v1/anime/21/progress"},
	}

	for _, tc := range protectedPaths {
		for _, authHeader := range []string{"", "Basic dXNlcjpwYXNz", "Bearer not-a-jwt", "Bearer " + expiredToken} {
			req, err := http.NewRequest(tc.method, srv.URL+tc.path, nil)
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			if authHeader != "" {
				req.Header.Set("Authorization", authHeader)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("do %s %s: %v", tc.method, tc.path, err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusUnauthorized {
				t.Errorf("%s %s with %q: status = %d, want 401", tc.method, tc.path, authHeader, resp.StatusCode)
			}
		}
	}
}

func TestSecurityUserIDDerivedFromJWTNotRequestBody(t *testing.T) {
	t.Setenv("ANIMELIVE_ALLOW_PRIVATE_EGRESS", "1")
	srv, key, issuer := testEnv(t)

	// Separate fake Supabase to capture the exact payload forwarded by AddFavorite.
	var capturedUserID string
	sbSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/rest/v1/favorites" && r.Method == http.MethodPost {
			raw, _ := io.ReadAll(r.Body)
			var rows []map[string]any
			if err := json.Unmarshal(raw, &rows); err == nil && len(rows) > 0 {
				if uid, ok := rows[0]["user_id"].(string); ok {
					capturedUserID = uid
				}
			}
			w.WriteHeader(http.StatusCreated)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(sbSrv.Close)
	t.Setenv("ANIMELIVE_PRIVATE_BRIDGE_HOSTS", sbSrv.Listener.Addr().String())

	cfg := &config.Config{}
	cfg.Supabase.URL = sbSrv.URL
	cfg.Supabase.AnonKey = "anon-key"
	cfg.Supabase.JWTAud = "authenticated"
	cfg.Supabase.JWKSURL = srv.URL + "/does-not-matter"

	// Reuse testEnv's JWKS by targeting srv directly for auth, or build a minimal router:
	jwksSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pub := key.PublicKey
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]string{{
				"kid": "test-kid", "kty": "RSA", "alg": "RS256", "use": "sig",
				"n": base64URLEncode(pub.N.Bytes()),
				"e": base64URLEncode(bigEndian(pub.E)),
			}},
		})
	}))
	t.Cleanup(jwksSrv.Close)

	cfg.Supabase.JWKSURL = jwksSrv.URL
	router, rl := NewRouter(cfg, zerolog.Nop())
	t.Cleanup(rl.Stop)
	apiSrv := httptest.NewServer(router)
	t.Cleanup(apiSrv.Close)

	// Mint token with explicit sub and issuer matching cfg.Supabase.URL/auth/v1
	token := mintToken(t, key, "real-user-123", strings.TrimRight(cfg.Supabase.URL, "/")+"/auth/v1")
	_ = issuer

	req, _ := http.NewRequest(http.MethodPost, apiSrv.URL+"/api/v1/favorites", strings.NewReader(`{"mediaId":21,"mediaType":"anime","user_id":"attacker-999"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("post favorite: %v", err)
	}
	respBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	if capturedUserID != "real-user-123" {
		t.Fatalf("status=%d body=%s forwarded user_id = %q, want %q (must ignore client-supplied user_id)", resp.StatusCode, string(respBody), capturedUserID, "real-user-123")
	}
}

func TestSecurityRateLimiterEnforcesBurst(t *testing.T) {
	rl := middleware.NewRateLimiter(1, 2, time.Minute)
	t.Cleanup(rl.Stop)

	h := rl.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
		req.RemoteAddr = "198.51.100.10:12345"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("request %d: status = %d, want 200", i+1, rec.Code)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	req.RemoteAddr = "198.51.100.10:12345"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("over-burst request: status = %d, want 429", rec.Code)
	}
}

func TestSecurityProxyBlocksPrivateTargetsAndInvalidTokens(t *testing.T) {
	srv, _, _ := testEnv(t)

	for _, target := range []string{
		"/api/v1/proxy?url=http%3A%2F%2F127.0.0.1%3A8080%2Fsecret.ts",
		"/api/v1/proxy?url=http%3A%2F%2F169.254.169.254%2Flatest%2Fmeta-data",
		"/api/v1/proxy?k=invalid-or-tampered-token",
	} {
		resp, err := http.Get(srv.URL + target)
		if err != nil {
			t.Fatalf("get %s: %v", target, err)
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			t.Errorf("GET %s unexpectedly returned 200", target)
		}
	}
}
