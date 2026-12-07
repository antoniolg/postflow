package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	postsapp "github.com/antoniolg/postflow/internal/application/posts"
	"github.com/antoniolg/postflow/internal/db"
	"github.com/antoniolg/postflow/internal/domain"
)

type createPostRequest struct {
	AccountID     string              `json:"account_id"`
	AccountIDs    []string            `json:"account_ids"`
	Text          string              `json:"text"`
	ScheduledAt   string              `json:"scheduled_at"`
	MediaIDs      []string            `json:"media_ids"`
	Segments      []createPostSegment `json:"segments"`
	ReplyToPostID string              `json:"reply_to_post_id"`
	QuotePostID   string              `json:"quote_post_id"`
	MaxAttempts   int                 `json:"max_attempts"`
	Intent        string              `json:"intent"`
	ReturnTo      string              `json:"return_to"`
}

type createPostSegment struct {
	Text     string   `json:"text"`
	MediaIDs []string `json:"media_ids"`
}

func (s Server) handleCreatePost(w http.ResponseWriter, r *http.Request) {
	req, fromForm, err := parseCreatePostRequest(r)
	if err != nil {
		if fromForm {
			http.Redirect(w, r, createViewURL("", req.Text, req.ScheduledAt, req.ReturnTo, err.Error(), ""), http.StatusSeeOther)
			return
		}
		writeError(w, http.StatusBadRequest, err)
		return
	}

	accountIDs := postsapp.NormalizeAccountIDs(req.AccountID, req.AccountIDs)
	if len(accountIDs) == 0 {
		if fromForm {
			http.Redirect(w, r, createViewURL("", req.Text, req.ScheduledAt, req.ReturnTo, "account_id is required", ""), http.StatusSeeOther)
			return
		}
		writeError(w, http.StatusBadRequest, errors.New("account_id is required"))
		return
	}

	text := strings.TrimSpace(req.Text)
	segments := toAppSegments(req.Segments)
	if len(segments) > 0 {
		text = strings.TrimSpace(segments[0].Text)
	}
	if text == "" && len(segments) == 0 {
		if fromForm {
			http.Redirect(w, r, createViewURL("", req.Text, req.ScheduledAt, req.ReturnTo, "text is required", ""), http.StatusSeeOther)
			return
		}
		writeError(w, http.StatusBadRequest, errors.New("text is required"))
		return
	}

	uiLoc, _, _, err := s.resolveUILocation(r.Context())
	if err != nil {
		if fromForm {
			http.Redirect(w, r, createViewURL("", req.Text, req.ScheduledAt, req.ReturnTo, err.Error(), ""), http.StatusSeeOther)
			return
		}
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	scheduledAt, err := parseScheduledAtInputInLocation(req.ScheduledAt, uiLoc)
	if err != nil {
		if fromForm {
			http.Redirect(w, r, createViewURL("", req.Text, req.ScheduledAt, req.ReturnTo, err.Error(), ""), http.StatusSeeOther)
			return
		}
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if fromForm {
		intent := strings.ToLower(strings.TrimSpace(req.Intent))
		switch intent {
		case "draft":
			scheduledAt = time.Time{}
		case "schedule":
			if scheduledAt.IsZero() {
				http.Redirect(w, r, createViewURL("", req.Text, req.ScheduledAt, req.ReturnTo, "scheduled_at is required to schedule", ""), http.StatusSeeOther)
				return
			}
		case "publish_now":
			scheduledAt = time.Now().UTC()
		}
	}

	idempotencyKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	createService := postsapp.CreateService{
		Store:             s.Store,
		Registry:          s.providerRegistry(),
		DefaultMaxRetries: s.DefaultMaxRetries,
	}
	createOut, err := createService.Create(r.Context(), postsapp.CreateInput{
		AccountIDs:     accountIDs,
		Text:           text,
		ScheduledAt:    scheduledAt,
		MediaIDs:       req.MediaIDs,
		Segments:       segments,
		MaxAttempts:    req.MaxAttempts,
		IdempotencyKey: idempotencyKey,
		ReplyToPostID:  strings.TrimSpace(req.ReplyToPostID),
		QuotePostID:    strings.TrimSpace(req.QuotePostID),
	})
	if err != nil {
		status, message := mapCreatePostError(err, fromForm)
		if fromForm {
			redirectURL := appendReferenceQueryValues(
				appendSelectionQueryValues(createViewURL("", req.Text, req.ScheduledAt, req.ReturnTo, message, ""), accountIDs, nil),
				req.ReplyToPostID,
				req.QuotePostID,
				false,
			)
			http.Redirect(w, r, redirectURL, http.StatusSeeOther)
			return
		}
		writeError(w, status, errors.New(message))
		return
	}

	if fromForm {
		successMsg := "post updated"
		if len(createOut.Items) > 1 {
			if createOut.CreatedCount > 0 {
				successMsg = fmt.Sprintf("%d posts created", createOut.CreatedCount)
			} else {
				successMsg = "posts updated"
			}
		} else if createOut.CreatedCount > 0 {
			successMsg = "post created"
		}
		http.Redirect(w, r, createViewURL("", "", "", req.ReturnTo, "", successMsg), http.StatusSeeOther)
		return
	}

	if len(createOut.Items) == 1 {
		if createOut.Items[0].Created {
			writeJSON(w, http.StatusCreated, createOut.Items[0].Post)
			return
		}
		writeJSON(w, http.StatusOK, createOut.Items[0].Post)
		return
	}

	items := make([]domain.Post, 0, len(createOut.Items))
	for _, item := range createOut.Items {
		items = append(items, item.Post)
	}
	rootID := ""
	totalSteps := 0
	if len(segments) > 1 {
		totalSteps = len(segments)
		for _, item := range createOut.Items {
			if item.Post.ThreadPosition == 1 {
				rootID = item.Post.ID
				break
			}
		}
	}
	if createOut.CreatedCount > 0 {
		payload := map[string]any{
			"items":         items,
			"created_count": createOut.CreatedCount,
			"total":         len(items),
		}
		if totalSteps > 1 {
			payload["root_id"] = rootID
			payload["total_steps"] = totalSteps
		}
		writeJSON(w, http.StatusCreated, payload)
		return
	}
	payload := map[string]any{
		"items":         items,
		"created_count": createOut.CreatedCount,
		"total":         len(items),
	}
	if totalSteps > 1 {
		payload["root_id"] = rootID
		payload["total_steps"] = totalSteps
	}
	writeJSON(w, http.StatusOK, payload)
}

func mapCreatePostError(err error, fromForm bool) (int, string) {
	if errors.Is(err, postsapp.ErrIdempotencyKeyTooLong) && !fromForm {
		return http.StatusBadRequest, "Idempotency-Key too long (max 128 chars)"
	}
	if postsapp.IsValidationError(err) {
		return http.StatusBadRequest, err.Error()
	}
	return http.StatusInternalServerError, err.Error()
}

func (s Server) handleScheduleJSON(w http.ResponseWriter, r *http.Request) {
	from, to, err := parseRange(r.Context(), r.URL.Query().Get("from"), r.URL.Query().Get("to"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	view, err := postsapp.ParseScheduleListView(r.URL.Query().Get("view"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}

	svc := postsapp.ScheduleListService{Store: s.Store}
	out, err := svc.List(r.Context(), from, to, view)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	payload := map[string]any{
		"from":  from.Format(time.RFC3339),
		"to":    to.Format(time.RFC3339),
		"count": 0,
	}
	if view == postsapp.ScheduleListViewPosts {
		payload["items"] = out.Posts
		payload["count"] = len(out.Posts)
		writeJSON(w, http.StatusOK, payload)
		return
	}
	payload["items"] = out.Publications
	payload["count"] = len(out.Publications)
	writeJSON(w, http.StatusOK, payload)
}

func (s Server) handleListDraftsJSON(w http.ResponseWriter, r *http.Request) {
	limit := defaultMCPListLimit
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		var parsed int
		if _, scanErr := fmt.Sscanf(raw, "%d", &parsed); scanErr != nil || parsed <= 0 {
			writeError(w, http.StatusBadRequest, errors.New("limit must be a positive integer"))
			return
		}
		limit = clampMCPListLimit(parsed)
	}

	drafts, err := s.Store.ListDrafts(r.Context(), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"count":  len(drafts),
		"drafts": drafts,
	})
}

func (s Server) handlePostActions(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.URL.Path, "/posts/") {
		writeError(w, http.StatusNotFound, errors.New("not found"))
		return
	}
	switch {
	case strings.HasSuffix(r.URL.Path, "/cancel"):
		s.handleCancelPost(w, r)
	case strings.HasSuffix(r.URL.Path, "/schedule"):
		s.handleScheduleDraftPost(w, r)
	case strings.HasSuffix(r.URL.Path, "/edit"):
		s.handleEditPost(w, r)
	case strings.HasSuffix(r.URL.Path, "/delete"):
		s.handleDeletePost(w, r)
	default:
		writeError(w, http.StatusNotFound, errors.New("not found"))
	}
}

func (s Server) handleCancelPost(w http.ResponseWriter, r *http.Request) {
	postID, err := extractPostIDFromPath(r.URL.Path, "cancel")
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	svc := postsapp.MutationsService{Store: s.Store}
	if err := svc.Cancel(r.Context(), postID); err != nil {
		if errors.Is(err, postsapp.ErrPostIDRequired) {
			writeError(w, http.StatusBadRequest, errors.New("post id is required"))
			return
		}
		writeError(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": postID, "status": string(domain.PostStatusCanceled)})
}

func (s Server) handleDeletePost(w http.ResponseWriter, r *http.Request) {
	postID, err := extractPostIDFromPath(r.URL.Path, "delete")
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	fromForm := !strings.Contains(strings.ToLower(r.Header.Get("content-type")), "application/json")
	if fromForm {
		if err := r.ParseForm(); err != nil {
			http.Redirect(w, r, "/?view=calendar&error=invalid+form", http.StatusSeeOther)
			return
		}
	}
	returnTo := sanitizeReturnTo(strings.TrimSpace(r.FormValue("return_to")))
	if returnTo == "" {
		returnTo = "/?view=calendar"
	}

	svc := postsapp.MutationsService{Store: s.Store}
	if fromForm {
		ids := normalizeIDList(r.Form["ids"])
		if len(ids) > 0 {
			var successCount int
			var failedCount int
			for _, id := range ids {
				if err := svc.DeleteEditable(r.Context(), id); err != nil {
					failedCount++
					continue
				}
				successCount++
			}
			if successCount == 0 {
				http.Redirect(w, r, withQueryValue(returnTo, "error", "post not deletable"), http.StatusSeeOther)
				return
			}
			successMsg := "post deleted"
			if successCount > 1 {
				successMsg = fmt.Sprintf("deleted %d", successCount)
			}
			redirectURL := withQueryValue(returnTo, "success", successMsg)
			if failedCount > 0 {
				redirectURL = withQueryValue(redirectURL, "error", fmt.Sprintf("failed %d", failedCount))
			}
			http.Redirect(w, r, redirectURL, http.StatusSeeOther)
			return
		}
	}

	if err := svc.DeleteEditable(r.Context(), postID); err != nil {
		if fromForm {
			http.Redirect(w, r, withQueryValue(returnTo, "error", "post not deletable"), http.StatusSeeOther)
			return
		}
		if errors.Is(err, postsapp.ErrPostIDRequired) {
			writeError(w, http.StatusBadRequest, errors.New("post id is required"))
			return
		}
		if errors.Is(err, db.ErrPostNotDeletable) {
			writeError(w, http.StatusConflict, err)
			return
		}
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	if fromForm {
		http.Redirect(w, r, withQueryValue(returnTo, "success", "post deleted"), http.StatusSeeOther)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": postID})
}

func normalizeIDList(ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func appendSelectionQueryValues(rawURL string, accountIDs []string, postIDs []string) string {
	accountIDs = normalizeIDList(accountIDs)
	postIDs = normalizeIDList(postIDs)
	if len(accountIDs) == 0 && len(postIDs) == 0 {
		return rawURL
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	values := parsed.Query()
	if len(accountIDs) > 0 {
		values.Set("account_ids", strings.Join(accountIDs, ","))
	}
	if len(postIDs) > 0 {
		values.Set("post_ids", strings.Join(postIDs, ","))
	}
	parsed.RawQuery = values.Encode()
	return parsed.String()
}

func appendReferenceQueryValues(rawURL, replyToPostID, quotePostID string, clearReference bool) string {
	replyToPostID = strings.TrimSpace(replyToPostID)
	quotePostID = strings.TrimSpace(quotePostID)
	if replyToPostID == "" && quotePostID == "" && !clearReference {
		return rawURL
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	values := parsed.Query()
	if replyToPostID != "" {
		values.Set("reply_to_post_id", replyToPostID)
	}
	if quotePostID != "" {
		values.Set("quote_post_id", quotePostID)
	}
	if clearReference {
		values.Set("clear_reference", "true")
	}
	parsed.RawQuery = values.Encode()
	return parsed.String()
}

func (s Server) handleScheduleDraftPost(w http.ResponseWriter, r *http.Request) {
	postID, err := extractPostIDFromPath(r.URL.Path, "schedule")
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	uiLoc, _, _, err := s.resolveUILocation(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	scheduledAtRaw := strings.TrimSpace(r.FormValue("scheduled_at"))
	if scheduledAtRaw == "" {
		localRaw := strings.TrimSpace(r.FormValue("scheduled_at_local"))
		if localRaw != "" {
			localTime, err := time.ParseInLocation("2006-01-02T15:04", localRaw, uiLoc)
			if err == nil {
				scheduledAtRaw = localTime.UTC().Format(time.RFC3339)
			}
		}
	}
	if scheduledAtRaw == "" {
		var body struct {
			ScheduledAt string `json:"scheduled_at"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err == nil {
			scheduledAtRaw = strings.TrimSpace(body.ScheduledAt)
		}
	}
	if scheduledAtRaw == "" {
		writeError(w, http.StatusBadRequest, errors.New("scheduled_at is required"))
		return
	}
	scheduledAt, err := time.Parse(time.RFC3339, scheduledAtRaw)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("scheduled_at must be RFC3339: %w", err))
		return
	}
	svc := postsapp.MutationsService{Store: s.Store}
	post, err := svc.ScheduleDraft(r.Context(), postID, scheduledAt.UTC())
	if errors.Is(err, postsapp.ErrPostIDRequired) {
		writeError(w, http.StatusBadRequest, errors.New("post id is required"))
		return
	}
	if errors.Is(err, postsapp.ErrScheduledAtNeeded) {
		writeError(w, http.StatusBadRequest, errors.New("scheduled_at is required"))
		return
	}
	if postsapp.IsValidationError(err) {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": postID, "status": string(post.Status), "post": post})
}

func (s Server) handleEditPost(w http.ResponseWriter, r *http.Request) {
	postID, err := extractPostIDFromPath(r.URL.Path, "edit")
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	fromForm := !strings.Contains(strings.ToLower(r.Header.Get("content-type")), "application/json")
	returnTo := strings.TrimSpace(r.FormValue("return_to"))
	accountIDs := normalizeIDList(r.Form["account_ids"])
	postIDs := normalizeIDList(r.Form["post_ids"])
	uiLoc, _, _, err := s.resolveUILocation(r.Context())
	if err != nil {
		if fromForm {
			redirectURL := createViewURL(postID, "", strings.TrimSpace(r.FormValue("scheduled_at_local")), returnTo, err.Error(), "")
			http.Redirect(w, r, appendSelectionQueryValues(redirectURL, accountIDs, postIDs), http.StatusSeeOther)
			return
		}
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	text := strings.TrimSpace(r.FormValue("text"))
	intent := strings.ToLower(strings.TrimSpace(r.FormValue("intent")))
	replyToPostID := strings.TrimSpace(r.FormValue("reply_to_post_id"))
	quotePostID := strings.TrimSpace(r.FormValue("quote_post_id"))
	clearReferenceRaw := strings.TrimSpace(r.FormValue("clear_reference"))
	clearReference := strings.EqualFold(clearReferenceRaw, "true") || clearReferenceRaw == "1"
	scheduledAtRaw := strings.TrimSpace(r.FormValue("scheduled_at"))
	var reqSegments []createPostSegment
	var mediaIDs []string
	replaceMedia := false
	if scheduledAtRaw == "" {
		scheduledAtRaw = strings.TrimSpace(r.FormValue("scheduled_at_local"))
	}
	if fromForm {
		if rawMediaIDs, ok := r.Form["media_ids"]; ok {
			replaceMedia = true
			for _, rawMediaID := range rawMediaIDs {
				mediaID := strings.TrimSpace(rawMediaID)
				if mediaID == "" {
					continue
				}
				mediaIDs = append(mediaIDs, mediaID)
			}
		}
	}
	if rawSegments := strings.TrimSpace(r.FormValue("segments_json")); rawSegments != "" {
		if len(rawSegments) > maxPostRequestBodyBytes {
			if fromForm {
				redirectURL := createViewURL(postID, text, strings.TrimSpace(r.FormValue("scheduled_at_local")), returnTo, "segments_json payload is too large", "")
				http.Redirect(w, r, appendSelectionQueryValues(redirectURL, accountIDs, postIDs), http.StatusSeeOther)
				return
			}
			writeError(w, http.StatusBadRequest, errors.New("segments_json payload is too large"))
			return
		}
		var parsed []createPostSegment
		if err := json.Unmarshal([]byte(rawSegments), &parsed); err != nil {
			if fromForm {
				redirectURL := createViewURL(postID, text, strings.TrimSpace(r.FormValue("scheduled_at_local")), returnTo, "segments_json must be valid json", "")
				http.Redirect(w, r, appendSelectionQueryValues(redirectURL, accountIDs, postIDs), http.StatusSeeOther)
				return
			}
			writeError(w, http.StatusBadRequest, fmt.Errorf("segments_json must be valid json: %w", err))
			return
		}
		reqSegments = normalizeRequestSegments(parsed)
	}
	if !fromForm {
		var body struct {
			Text             string              `json:"text"`
			Intent           string              `json:"intent"`
			AccountIDs       []string            `json:"account_ids"`
			PostIDs          []string            `json:"post_ids"`
			ScheduledAt      string              `json:"scheduled_at"`
			ScheduledAtLocal string              `json:"scheduled_at_local"`
			MediaIDs         []string            `json:"media_ids"`
			Segments         []createPostSegment `json:"segments"`
			ReplyToPostID    string              `json:"reply_to_post_id"`
			QuotePostID      string              `json:"quote_post_id"`
			ClearReference   bool                `json:"clear_reference"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err == nil {
			if text == "" {
				text = strings.TrimSpace(body.Text)
			}
			if intent == "" {
				intent = strings.ToLower(strings.TrimSpace(body.Intent))
			}
			if replyToPostID == "" {
				replyToPostID = strings.TrimSpace(body.ReplyToPostID)
			}
			if quotePostID == "" {
				quotePostID = strings.TrimSpace(body.QuotePostID)
			}
			if !clearReference {
				clearReference = body.ClearReference
			}
			if len(accountIDs) == 0 {
				accountIDs = normalizeIDList(body.AccountIDs)
			}
			if len(postIDs) == 0 {
				postIDs = normalizeIDList(body.PostIDs)
			}
			if scheduledAtRaw == "" {
				scheduledAtRaw = strings.TrimSpace(body.ScheduledAt)
			}
			if scheduledAtRaw == "" {
				scheduledAtRaw = strings.TrimSpace(body.ScheduledAtLocal)
			}
			if body.MediaIDs != nil {
				replaceMedia = true
				mediaIDs = mediaIDs[:0]
				for _, rawMediaID := range body.MediaIDs {
					mediaID := strings.TrimSpace(rawMediaID)
					if mediaID == "" {
						continue
					}
					mediaIDs = append(mediaIDs, mediaID)
				}
			}
			if len(reqSegments) == 0 {
				reqSegments = normalizeRequestSegments(body.Segments)
			}
		}
	}
	segments := toAppSegments(reqSegments)
	if len(segments) > 0 {
		text = strings.TrimSpace(segments[0].Text)
	}
	if text == "" && len(segments) == 0 {
		if fromForm {
			redirectURL := createViewURL(postID, text, strings.TrimSpace(r.FormValue("scheduled_at_local")), returnTo, "text is required", "")
			redirectURL = appendReferenceQueryValues(appendSelectionQueryValues(redirectURL, accountIDs, postIDs), replyToPostID, quotePostID, clearReference)
			http.Redirect(w, r, redirectURL, http.StatusSeeOther)
			return
		}
		writeError(w, http.StatusBadRequest, errors.New("text is required"))
		return
	}
	var scheduledAt time.Time
	if scheduledAtRaw != "" {
		parsed, err := parseScheduledAtInputInLocation(scheduledAtRaw, uiLoc)
		if err != nil {
			if fromForm {
				redirectURL := createViewURL(postID, text, scheduledAtRaw, returnTo, err.Error(), "")
				redirectURL = appendReferenceQueryValues(appendSelectionQueryValues(redirectURL, accountIDs, postIDs), replyToPostID, quotePostID, clearReference)
				http.Redirect(w, r, redirectURL, http.StatusSeeOther)
				return
			}
			writeError(w, http.StatusBadRequest, err)
			return
		}
		scheduledAt = parsed
	}
	svc := postsapp.MutationsService{
		Store:    s.Store,
		Registry: s.providerRegistry(),
	}
	posts, err := svc.UpdateEditableMany(r.Context(), postsapp.EditInput{
		PostID:         postID,
		PostIDs:        postIDs,
		Text:           text,
		Intent:         intent,
		ScheduledAt:    scheduledAt,
		MediaIDs:       mediaIDs,
		ReplaceMedia:   replaceMedia,
		Segments:       segments,
		ReplyToPostID:  replyToPostID,
		QuotePostID:    quotePostID,
		ClearReference: clearReference,
	}, time.Now)
	if errors.Is(err, postsapp.ErrScheduledAtNeeded) {
		if fromForm {
			redirectURL := createViewURL(postID, text, scheduledAtRaw, returnTo, "scheduled_at is required to schedule", "")
			redirectURL = appendReferenceQueryValues(appendSelectionQueryValues(redirectURL, accountIDs, postIDs), replyToPostID, quotePostID, clearReference)
			http.Redirect(w, r, redirectURL, http.StatusSeeOther)
			return
		}
		writeError(w, http.StatusBadRequest, errors.New("scheduled_at is required"))
		return
	}
	if err != nil {
		if fromForm {
			redirectURL := createViewURL(postID, text, scheduledAtRaw, returnTo, err.Error(), "")
			redirectURL = appendReferenceQueryValues(appendSelectionQueryValues(redirectURL, accountIDs, postIDs), replyToPostID, quotePostID, clearReference)
			http.Redirect(w, r, redirectURL, http.StatusSeeOther)
			return
		}
		if postsapp.IsValidationError(err) {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		writeError(w, http.StatusConflict, err)
		return
	}
	post := posts[0]
	if !fromForm {
		if len(posts) > 1 {
			writeJSON(w, http.StatusOK, map[string]any{
				"id":     post.ID,
				"status": string(post.Status),
				"post":   post,
				"count":  len(posts),
				"items":  posts,
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"id": post.ID, "status": string(post.Status), "post": post})
		return
	}
	scheduledLocal := ""
	if !post.ScheduledAt.IsZero() {
		scheduledLocal = post.ScheduledAt.In(uiLoc).Format("2006-01-02T15:04")
	}
	redirectURL := createViewURL(post.ID, post.Text, scheduledLocal, returnTo, "", "changes saved")
	http.Redirect(w, r, appendSelectionQueryValues(redirectURL, accountIDs, postIDs), http.StatusSeeOther)
}

func toAppSegments(raw []createPostSegment) []postsapp.ThreadSegmentInput {
	if len(raw) == 0 {
		return nil
	}
	segments := make([]postsapp.ThreadSegmentInput, 0, len(raw))
	for _, segment := range raw {
		text := strings.TrimSpace(segment.Text)
		if text == "" {
			continue
		}
		mediaIDs := make([]string, 0, len(segment.MediaIDs))
		for _, mediaID := range segment.MediaIDs {
			trimmed := strings.TrimSpace(mediaID)
			if trimmed == "" {
				continue
			}
			mediaIDs = append(mediaIDs, trimmed)
		}
		segments = append(segments, postsapp.ThreadSegmentInput{
			Text:     text,
			MediaIDs: mediaIDs,
		})
	}
	return segments
}
