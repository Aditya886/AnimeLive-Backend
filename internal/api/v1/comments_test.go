package v1

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/rs/zerolog"

	"github.com/Aditya886/AnimeLive-Backend/internal/auth"
	"github.com/Aditya886/AnimeLive-Backend/internal/config"
)

func withUserContext(r *http.Request, userID, token string) *http.Request {
	ctx := context.WithValue(r.Context(), auth.UserIDKey, userID)
	// auth.tokenKey is unexported; for tests calling handlers directly we can
	// verify auth.GetUserID and mock supabaseRequest only when tokenKey is set
	// via auth.Middleware or we can test via a small helper.
	return r.WithContext(ctx)
}

func newCommentTestRouter(h *Handlers, userID string) http.Handler {
	r := chi.NewRouter()
	r.Get("/api/v1/anime/{animeId}/comments", h.GetAnimeComments)
	r.Get("/api/v1/comments/{commentId}/replies", h.GetCommentReplies)
	r.Group(func(r chi.Router) {
		r.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if userID != "" {
					// Inject via auth.UserIDKey; note supabaseRequest checks auth.Token(ctx),
					// which is set by auth.Middleware. For unit tests of handlers, we test
					// both unauthenticated (public) and full handler behavior.
					req = withUserContext(req, userID, "test-jwt")
				}
				next.ServeHTTP(w, req)
			})
		})
		r.Post("/api/v1/anime/{animeId}/comments", h.CreateAnimeComment)
		r.Patch("/api/v1/comments/{commentId}", h.UpdateAnimeComment)
		r.Delete("/api/v1/comments/{commentId}", h.DeleteAnimeComment)
	})
	return r
}

func TestGetAnimeComments_PublicContract(t *testing.T) {
	c1 := "11111111-1111-4111-8111-111111111111"
	c2 := "22222222-2222-4222-8222-222222222222"
	u1 := "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	u2 := "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("apikey") != "test-anon" || r.Header.Get("Authorization") != "Bearer test-anon" {
			t.Fatalf("expected anon auth headers, got apikey=%q auth=%q", r.Header.Get("apikey"), r.Header.Get("Authorization"))
		}
		switch {
		case strings.HasPrefix(r.URL.Path, "/rest/v1/anime_comments") && strings.Contains(r.URL.RawQuery, "select=parent_id"):
			_ = json.NewEncoder(w).Encode([]map[string]string{
				{"parent_id": c1},
				{"parent_id": c1},
			})
		case strings.HasPrefix(r.URL.Path, "/rest/v1/anime_comments"):
			w.Header().Set("Content-Range", "0-1/3")
			_ = json.NewEncoder(w).Encode([]commentRow{
				{
					ID:        c1,
					AnimeID:   "21",
					UserID:    u1,
					Content:   "Great episode!",
					IsDeleted: false,
					CreatedAt: "2026-12-15T00:00:00Z",
					UpdatedAt: "2026-12-15T00:00:00Z",
				},
				{
					ID:        c2,
					AnimeID:   "21",
					UserID:    u2,
					Content:   "should be scrubbed",
					IsDeleted: true,
					CreatedAt: "2026-12-14T23:00:00Z",
					UpdatedAt: "2026-12-14T23:05:00Z",
				},
			})
		case strings.HasPrefix(r.URL.Path, "/rest/v1/profiles"):
			uname := "adiaditya144"
			dname := "Aditya"
			_ = json.NewEncoder(w).Encode([]profileSummary{
				{ID: u1, Username: &uname, DisplayName: &dname},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	h := &Handlers{
		cfg: &config.Config{
			Supabase: config.SupabaseConfig{
				URL:     srv.URL,
				AnonKey: "test-anon",
			},
		},
		log:        zerolog.Nop(),
		httpClient: srv.Client(),
	}

	router := newCommentTestRouter(h, "")
	req := httptest.NewRequest(http.MethodGet, "/api/v1/anime/21/comments?page=1&limit=2&sort=newest", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp struct {
		Comments   []commentDTO `json:"comments"`
		TotalCount int          `json:"total_count"`
		HasMore    bool         `json:"has_more"`
		Page       int          `json:"page"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.TotalCount != 3 || !resp.HasMore || resp.Page != 1 {
		t.Fatalf("unexpected pagination: %+v", resp)
	}
	if len(resp.Comments) != 2 {
		t.Fatalf("expected 2 comments, got %d", len(resp.Comments))
	}
	if resp.Comments[0].Username != "adiaditya144" || resp.Comments[0].ReplyCount != 2 {
		t.Fatalf("unexpected first comment: %+v", resp.Comments[0])
	}
	if !resp.Comments[1].IsDeleted || resp.Comments[1].Content != "" || resp.Comments[1].Username != "[deleted]" {
		t.Fatalf("expected deleted comment to be scrubbed, got %+v", resp.Comments[1])
	}
}

func TestGetCommentReplies_ValidationAndResponse(t *testing.T) {
	c1 := "11111111-1111-4111-8111-111111111111"
	r1 := "33333333-3333-4333-8333-333333333333"
	u1 := "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/rest/v1/anime_comments"):
			w.Header().Set("Content-Range", "0-0/1")
			_ = json.NewEncoder(w).Encode([]commentRow{
				{
					ID:        r1,
					AnimeID:   "21",
					UserID:    u1,
					ParentID:  &c1,
					Content:   "Totally agree!",
					CreatedAt: "2026-12-15T00:01:00Z",
					UpdatedAt: "2026-12-15T00:01:00Z",
				},
			})
		case strings.HasPrefix(r.URL.Path, "/rest/v1/profiles"):
			uname := "member1"
			_ = json.NewEncoder(w).Encode([]profileSummary{{ID: u1, Username: &uname}})
		}
	}))
	defer srv.Close()

	h := &Handlers{
		cfg:        &config.Config{Supabase: config.SupabaseConfig{URL: srv.URL, AnonKey: "test-anon"}},
		log:        zerolog.Nop(),
		httpClient: srv.Client(),
	}
	router := newCommentTestRouter(h, "")

	badReq := httptest.NewRequest(http.MethodGet, "/api/v1/comments/not-a-uuid/replies", nil)
	badRec := httptest.NewRecorder()
	router.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid uuid, got %d", badRec.Code)
	}

	okReq := httptest.NewRequest(http.MethodGet, "/api/v1/comments/"+c1+"/replies?page=1&limit=20", nil)
	okRec := httptest.NewRecorder()
	router.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", okRec.Code, okRec.Body.String())
	}
	var resp struct {
		Replies    []commentDTO `json:"replies"`
		TotalCount int          `json:"total_count"`
		HasMore    bool         `json:"has_more"`
	}
	if err := json.Unmarshal(okRec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode replies: %v", err)
	}
	if len(resp.Replies) != 1 || resp.Replies[0].Content != "Totally agree!" || resp.TotalCount != 1 || resp.HasMore {
		t.Fatalf("unexpected replies response: %+v", resp)
	}
}

func TestCommentValidation_LengthAndEmpty(t *testing.T) {
	h := &Handlers{
		cfg: &config.Config{},
		log: zerolog.Nop(),
	}
	router := newCommentTestRouter(h, "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa")

	// Empty content
	req := httptest.NewRequest(http.MethodPost, "/api/v1/anime/21/comments", bytes.NewBufferString(`{"content":"   "}`))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty comment, got %d", rec.Code)
	}

	// Over 2000 chars
	tooLong := strings.Repeat("a", maxCommentLength+1)
	body, _ := json.Marshal(map[string]string{"content": tooLong})
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/anime/21/comments", bytes.NewReader(body))
	rec2 := httptest.NewRecorder()
	router.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for >2000 chars, got %d", rec2.Code)
	}
}

func TestValidateCommentContent_And_Helpers(t *testing.T) {
	if _, msg := validateCommentContent("   \n\t "); msg == "" {
		t.Fatal("expected error for whitespace-only content")
	}
	trimmed, msg := validateCommentContent("  Hello world  ")
	if msg != "" || trimmed != "Hello world" {
		t.Fatalf("unexpected result: %q, %q", trimmed, msg)
	}
	if !isValidUUID("11111111-1111-4111-8111-111111111111") {
		t.Fatal("expected valid UUID")
	}
	if isValidUUID("not-a-uuid") {
		t.Fatal("expected invalid UUID")
	}
	if got := parseContentRangeTotal("0-19/42"); got != 42 {
		t.Fatalf("expected 42, got %d", got)
	}
	if got := parseContentRangeTotal("*/0"); got != 0 {
		t.Fatalf("expected 0, got %d", got)
	}
}

var _ = io.Discard
