package v1

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"github.com/Aditya886/AnimeLive-Backend/internal/auth"
)

const (
	maxCommentLength = 2000
	defaultPageLimit = 20
	maxPageLimit     = 50
)

type commentRow struct {
	ID        string  `json:"id"`
	AnimeID   string  `json:"anime_id"`
	UserID    string  `json:"user_id"`
	ParentID  *string `json:"parent_id"`
	Content   string  `json:"content"`
	IsDeleted bool    `json:"is_deleted"`
	CreatedAt string  `json:"created_at"`
	UpdatedAt string  `json:"updated_at"`
}

type commentDTO struct {
	ID          string  `json:"id"`
	AnimeID     string  `json:"anime_id"`
	UserID      string  `json:"user_id"`
	Username    string  `json:"username"`
	DisplayName *string `json:"display_name"`
	Content     string  `json:"content"`
	ParentID    *string `json:"parent_id"`
	CreatedAt   string  `json:"created_at"`
	UpdatedAt   string  `json:"updated_at"`
	IsDeleted   bool    `json:"is_deleted"`
	ReplyCount  int     `json:"reply_count"`
}

type profileSummary struct {
	ID          string  `json:"id"`
	Username    *string `json:"username"`
	DisplayName *string `json:"display_name"`
}

func isValidUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < 36; i++ {
		c := s[i]
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
			continue
		}
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func validateCommentContent(raw string) (string, string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "Comment cannot be empty."
	}
	if utf8.RuneCountInString(trimmed) > maxCommentLength {
		return "", "Comment must be 2000 characters or fewer."
	}
	return trimmed, ""
}

func parseCommentPagination(r *http.Request) (page, limit, offset int) {
	page = 1
	if p, err := strconv.Atoi(r.URL.Query().Get("page")); err == nil && p > 0 {
		page = p
	}
	limit = defaultPageLimit
	if l, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && l > 0 {
		if l > maxPageLimit {
			limit = maxPageLimit
		} else {
			limit = l
		}
	}
	offset = (page - 1) * limit
	return page, limit, offset
}

func parseContentRangeTotal(hdr string) int {
	if hdr == "" {
		return 0
	}
	parts := strings.SplitN(hdr, "/", 2)
	if len(parts) != 2 {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func (h *Handlers) fetchProfilesMap(ctx context.Context, userIDs []string) map[string]profileSummary {
	out := make(map[string]profileSummary)
	if len(userIDs) == 0 {
		return out
	}

	seen := make(map[string]struct{}, len(userIDs))
	unique := make([]string, 0, len(userIDs))
	for _, id := range userIDs {
		if id == "" || !isValidUUID(id) {
			continue
		}
		if _, ok := seen[id]; !ok {
			seen[id] = struct{}{}
			unique = append(unique, id)
		}
	}
	if len(unique) == 0 {
		return out
	}

	path := "/rest/v1/profiles?select=id,username,display_name&id=in.(" + url.QueryEscape(strings.Join(unique, ",")) + ")"
	resp, err := h.supabaseAnonRequest(ctx, http.MethodGet, path, nil, nil)
	if err != nil {
		h.log.Warn().Err(err).Msg("comment profiles lookup failed")
		return out
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		h.log.Warn().Str("detail", supabaseErrorBody(resp)).Msg("comment profiles lookup rejected")
		return out
	}

	var profiles []profileSummary
	if err := json.NewDecoder(resp.Body).Decode(&profiles); err != nil {
		return out
	}
	for _, p := range profiles {
		out[p.ID] = p
	}
	return out
}

func (h *Handlers) fetchReplyCounts(ctx context.Context, commentIDs []string) map[string]int {
	counts := make(map[string]int)
	if len(commentIDs) == 0 {
		return counts
	}

	valid := make([]string, 0, len(commentIDs))
	for _, id := range commentIDs {
		if isValidUUID(id) {
			valid = append(valid, id)
		}
	}
	if len(valid) == 0 {
		return counts
	}

	path := "/rest/v1/anime_comments?select=parent_id&parent_id=in.(" + url.QueryEscape(strings.Join(valid, ",")) + ")"
	resp, err := h.supabaseAnonRequest(ctx, http.MethodGet, path, nil, nil)
	if err != nil {
		h.log.Warn().Err(err).Msg("comment reply counts lookup failed")
		return counts
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return counts
	}

	var rows []struct {
		ParentID *string `json:"parent_id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&rows); err != nil {
		return counts
	}
	for _, row := range rows {
		if row.ParentID != nil && *row.ParentID != "" {
			counts[*row.ParentID]++
		}
	}
	return counts
}

func (h *Handlers) enrichComments(ctx context.Context, rows []commentRow, includeReplyCount bool) []commentDTO {
	if len(rows) == 0 {
		return []commentDTO{}
	}

	userIDs := make([]string, 0, len(rows))
	commentIDs := make([]string, 0, len(rows))
	for _, row := range rows {
		if !row.IsDeleted {
			userIDs = append(userIDs, row.UserID)
		}
		if includeReplyCount {
			commentIDs = append(commentIDs, row.ID)
		}
	}

	profiles := h.fetchProfilesMap(ctx, userIDs)
	var replyCounts map[string]int
	if includeReplyCount {
		replyCounts = h.fetchReplyCounts(ctx, commentIDs)
	}

	out := make([]commentDTO, 0, len(rows))
	for _, row := range rows {
		dto := commentDTO{
			ID:         row.ID,
			AnimeID:    row.AnimeID,
			UserID:     row.UserID,
			Username:   "Member",
			Content:    row.Content,
			ParentID:   row.ParentID,
			CreatedAt:  row.CreatedAt,
			UpdatedAt:  row.UpdatedAt,
			IsDeleted:  row.IsDeleted,
			ReplyCount: replyCounts[row.ID],
		}
		if row.IsDeleted {
			dto.Username = "[deleted]"
			dto.DisplayName = nil
			dto.Content = ""
		} else if p, ok := profiles[row.UserID]; ok {
			dto.DisplayName = p.DisplayName
			if p.Username != nil && strings.TrimSpace(*p.Username) != "" {
				dto.Username = *p.Username
			} else if p.DisplayName != nil && strings.TrimSpace(*p.DisplayName) != "" {
				dto.Username = *p.DisplayName
			}
		}
		out = append(out, dto)
	}
	return out
}

func (h *Handlers) GetAnimeComments(w http.ResponseWriter, r *http.Request) {
	animeID := strings.TrimSpace(chi.URLParam(r, "animeId"))
	if animeID == "" || len(animeID) > 64 {
		h.respondError(w, http.StatusBadRequest, "invalid anime id")
		return
	}

	page, limit, offset := parseCommentPagination(r)
	order := "created_at.desc"
	if strings.EqualFold(r.URL.Query().Get("sort"), "oldest") {
		order = "created_at.asc"
	}

	parentFilter := "parent_id=is.null"
	if parentID := strings.TrimSpace(r.URL.Query().Get("parent_id")); parentID != "" {
		if !isValidUUID(parentID) {
			h.respondError(w, http.StatusBadRequest, "invalid parent_id")
			return
		}
		parentFilter = "parent_id=eq." + url.QueryEscape(parentID)
	}

	path := "/rest/v1/anime_comments?select=id,anime_id,user_id,parent_id,content,is_deleted,created_at,updated_at" +
		"&anime_id=eq." + url.QueryEscape(animeID) +
		"&" + parentFilter +
		"&order=" + order +
		"&limit=" + strconv.Itoa(limit) +
		"&offset=" + strconv.Itoa(offset)

	resp, err := h.supabaseAnonRequest(r.Context(), http.MethodGet, path, nil, map[string]string{
		"Prefer": "count=exact",
	})
	if err != nil {
		h.log.Warn().Err(err).Msg("fetch anime comments failed")
		h.respondError(w, http.StatusBadGateway, "failed to load comments")
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		h.log.Warn().Str("detail", supabaseErrorBody(resp)).Msg("fetch anime comments rejected")
		h.respondError(w, http.StatusBadGateway, "failed to load comments")
		return
	}

	var rows []commentRow
	if err := json.NewDecoder(resp.Body).Decode(&rows); err != nil {
		h.respondError(w, http.StatusBadGateway, "failed to decode comments")
		return
	}

	totalCount := parseContentRangeTotal(resp.Header.Get("Content-Range"))
	if totalCount == 0 && len(rows) > 0 {
		totalCount = offset + len(rows)
	}
	items := h.enrichComments(r.Context(), rows, true)

	h.respondJSON(w, http.StatusOK, map[string]any{
		"comments":    items,
		"total_count": totalCount,
		"has_more":    offset+len(items) < totalCount,
		"page":        page,
	})
}

func (h *Handlers) GetCommentReplies(w http.ResponseWriter, r *http.Request) {
	commentID := strings.TrimSpace(chi.URLParam(r, "commentId"))
	if !isValidUUID(commentID) {
		h.respondError(w, http.StatusBadRequest, "invalid comment id")
		return
	}

	page, limit, offset := parseCommentPagination(r)
	path := "/rest/v1/anime_comments?select=id,anime_id,user_id,parent_id,content,is_deleted,created_at,updated_at" +
		"&parent_id=eq." + url.QueryEscape(commentID) +
		"&order=created_at.asc" +
		"&limit=" + strconv.Itoa(limit) +
		"&offset=" + strconv.Itoa(offset)

	resp, err := h.supabaseAnonRequest(r.Context(), http.MethodGet, path, nil, map[string]string{
		"Prefer": "count=exact",
	})
	if err != nil {
		h.log.Warn().Err(err).Msg("fetch comment replies failed")
		h.respondError(w, http.StatusBadGateway, "failed to load replies")
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		h.log.Warn().Str("detail", supabaseErrorBody(resp)).Msg("fetch comment replies rejected")
		h.respondError(w, http.StatusBadGateway, "failed to load replies")
		return
	}

	var rows []commentRow
	if err := json.NewDecoder(resp.Body).Decode(&rows); err != nil {
		h.respondError(w, http.StatusBadGateway, "failed to decode replies")
		return
	}

	totalCount := parseContentRangeTotal(resp.Header.Get("Content-Range"))
	if totalCount == 0 && len(rows) > 0 {
		totalCount = offset + len(rows)
	}
	items := h.enrichComments(r.Context(), rows, false)

	h.respondJSON(w, http.StatusOK, map[string]any{
		"replies":     items,
		"total_count": totalCount,
		"has_more":    offset+len(items) < totalCount,
		"page":        page,
	})
}

func (h *Handlers) CreateAnimeComment(w http.ResponseWriter, r *http.Request) {
	userID := auth.GetUserID(r.Context())
	if userID == "" {
		h.respondError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	animeID := strings.TrimSpace(chi.URLParam(r, "animeId"))
	if animeID == "" || len(animeID) > 64 {
		h.respondError(w, http.StatusBadRequest, "invalid anime id")
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 16<<10))
	if err != nil {
		h.respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	defer r.Body.Close()

	var input struct {
		Content  string  `json:"content"`
		ParentID *string `json:"parent_id"`
	}
	if err := json.Unmarshal(body, &input); err != nil {
		h.respondError(w, http.StatusBadRequest, "invalid comment payload")
		return
	}

	trimmed, errMsg := validateCommentContent(input.Content)
	if errMsg != "" {
		h.respondError(w, http.StatusBadRequest, errMsg)
		return
	}

	var parentID *string
	if input.ParentID != nil && strings.TrimSpace(*input.ParentID) != "" {
		pid := strings.TrimSpace(*input.ParentID)
		if !isValidUUID(pid) {
			h.respondError(w, http.StatusBadRequest, "invalid parent_id")
			return
		}
		parentResp, err := h.supabaseAnonRequest(r.Context(), http.MethodGet,
			"/rest/v1/anime_comments?select=id,anime_id&id=eq."+url.QueryEscape(pid)+"&limit=1",
			nil, nil)
		if err != nil {
			h.log.Warn().Err(err).Msg("parent comment lookup failed")
			h.respondError(w, http.StatusBadGateway, "failed to verify parent comment")
			return
		}
		defer parentResp.Body.Close()
		if parentResp.StatusCode != http.StatusOK {
			h.respondError(w, http.StatusBadGateway, "failed to verify parent comment")
			return
		}
		var parents []struct {
			ID      string `json:"id"`
			AnimeID string `json:"anime_id"`
		}
		if err := json.NewDecoder(parentResp.Body).Decode(&parents); err != nil || len(parents) == 0 {
			h.respondError(w, http.StatusNotFound, "parent comment not found")
			return
		}
		if parents[0].AnimeID != animeID {
			h.respondError(w, http.StatusBadRequest, "parent comment belongs to a different anime")
			return
		}
		parentID = &pid
	}

	payload := map[string]any{
		"anime_id":   animeID,
		"user_id":    userID,
		"content":    trimmed,
		"is_deleted": false,
	}
	if parentID != nil {
		payload["parent_id"] = *parentID
	}
	raw, _ := json.Marshal(payload)

	resp, err := h.supabaseRequest(r.Context(), http.MethodPost,
		"/rest/v1/anime_comments",
		bytes.NewReader(raw),
		map[string]string{"Prefer": "return=representation"})
	if err != nil {
		h.log.Warn().Err(err).Msg("create comment failed")
		h.respondError(w, http.StatusBadGateway, "failed to post comment")
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		h.log.Warn().Str("detail", supabaseErrorBody(resp)).Msg("create comment rejected")
		h.respondError(w, http.StatusBadGateway, "failed to post comment")
		return
	}

	var rows []commentRow
	if err := json.NewDecoder(resp.Body).Decode(&rows); err != nil || len(rows) == 0 {
		h.respondError(w, http.StatusBadGateway, "failed to decode created comment")
		return
	}

	enriched := h.enrichComments(r.Context(), rows, false)
	h.respondJSON(w, http.StatusCreated, map[string]any{
		"comment": enriched[0],
	})
}

func (h *Handlers) fetchCommentByID(ctx context.Context, commentID string) (*commentRow, int, string) {
	resp, err := h.supabaseRequest(ctx, http.MethodGet,
		"/rest/v1/anime_comments?select=id,anime_id,user_id,parent_id,content,is_deleted,created_at,updated_at&id=eq."+url.QueryEscape(commentID)+"&limit=1",
		nil, nil)
	if err != nil {
		h.log.Warn().Err(err).Msg("comment lookup failed")
		return nil, http.StatusBadGateway, "failed to load comment"
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		h.log.Warn().Str("detail", supabaseErrorBody(resp)).Msg("comment lookup rejected")
		return nil, http.StatusBadGateway, "failed to load comment"
	}
	var rows []commentRow
	if err := json.NewDecoder(resp.Body).Decode(&rows); err != nil {
		return nil, http.StatusBadGateway, "failed to decode comment"
	}
	if len(rows) == 0 {
		return nil, http.StatusNotFound, "comment not found"
	}
	return &rows[0], http.StatusOK, ""
}

func (h *Handlers) UpdateAnimeComment(w http.ResponseWriter, r *http.Request) {
	userID := auth.GetUserID(r.Context())
	if userID == "" {
		h.respondError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	commentID := strings.TrimSpace(chi.URLParam(r, "commentId"))
	if !isValidUUID(commentID) {
		h.respondError(w, http.StatusBadRequest, "invalid comment id")
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 16<<10))
	if err != nil {
		h.respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	defer r.Body.Close()

	var input struct {
		Content string `json:"content"`
	}
	if err := json.Unmarshal(body, &input); err != nil {
		h.respondError(w, http.StatusBadRequest, "invalid comment payload")
		return
	}

	trimmed, errMsg := validateCommentContent(input.Content)
	if errMsg != "" {
		h.respondError(w, http.StatusBadRequest, errMsg)
		return
	}

	existing, status, errStr := h.fetchCommentByID(r.Context(), commentID)
	if status != http.StatusOK {
		h.respondError(w, status, errStr)
		return
	}
	if existing.UserID != userID {
		h.respondError(w, http.StatusForbidden, "you can only edit your own comments")
		return
	}
	if existing.IsDeleted {
		h.respondError(w, http.StatusBadRequest, "cannot edit a deleted comment")
		return
	}

	patchPayload, _ := json.Marshal(map[string]any{
		"content":    trimmed,
		"updated_at": "now()",
	})

	resp, err := h.supabaseRequest(r.Context(), http.MethodPatch,
		"/rest/v1/anime_comments?id=eq."+url.QueryEscape(commentID)+"&user_id=eq."+url.QueryEscape(userID),
		bytes.NewReader(patchPayload),
		map[string]string{"Prefer": "return=representation"})
	if err != nil {
		h.log.Warn().Err(err).Msg("update comment failed")
		h.respondError(w, http.StatusBadGateway, "failed to update comment")
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		h.log.Warn().Str("detail", supabaseErrorBody(resp)).Msg("update comment rejected")
		h.respondError(w, http.StatusBadGateway, "failed to update comment")
		return
	}

	var rows []commentRow
	if err := json.NewDecoder(resp.Body).Decode(&rows); err != nil || len(rows) == 0 {
		h.respondError(w, http.StatusNotFound, "comment not found")
		return
	}

	enriched := h.enrichComments(r.Context(), rows, true)
	h.respondJSON(w, http.StatusOK, map[string]any{
		"comment": enriched[0],
	})
}

func (h *Handlers) DeleteAnimeComment(w http.ResponseWriter, r *http.Request) {
	userID := auth.GetUserID(r.Context())
	if userID == "" {
		h.respondError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	commentID := strings.TrimSpace(chi.URLParam(r, "commentId"))
	if !isValidUUID(commentID) {
		h.respondError(w, http.StatusBadRequest, "invalid comment id")
		return
	}

	existing, status, errStr := h.fetchCommentByID(r.Context(), commentID)
	if status != http.StatusOK {
		h.respondError(w, status, errStr)
		return
	}
	if existing.UserID != userID {
		h.respondError(w, http.StatusForbidden, "you can only delete your own comments")
		return
	}

	patchPayload, _ := json.Marshal(map[string]any{
		"is_deleted": true,
		"content":    "",
		"updated_at": "now()",
	})

	resp, err := h.supabaseRequest(r.Context(), http.MethodPatch,
		"/rest/v1/anime_comments?id=eq."+url.QueryEscape(commentID)+"&user_id=eq."+url.QueryEscape(userID),
		bytes.NewReader(patchPayload),
		map[string]string{"Prefer": "return=minimal"})
	if err != nil {
		h.log.Warn().Err(err).Msg("delete comment failed")
		h.respondError(w, http.StatusBadGateway, "failed to delete comment")
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		h.log.Warn().Str("detail", supabaseErrorBody(resp)).Msg("delete comment rejected")
		h.respondError(w, http.StatusBadGateway, "failed to delete comment")
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}
