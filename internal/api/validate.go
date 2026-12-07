package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	postsapp "github.com/antoniolg/postflow/internal/application/posts"
)

type validatePostResponse = postsapp.ValidateOutput
type normalizedPost = postsapp.NormalizedPost
type normalizedSegment = postsapp.NormalizedSegment

type validatePostInput struct {
	AccountID     string
	Text          string
	ScheduledAt   string
	MediaIDs      []string
	Segments      []createPostSegment
	ReplyToPostID string
	QuotePostID   string
	MaxAttempts   int
}

func (s Server) validatePost(ctx context.Context, req validatePostInput) (validatePostResponse, error) {
	var scheduledAt time.Time
	if strings.TrimSpace(req.ScheduledAt) != "" {
		parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(req.ScheduledAt))
		if err != nil {
			return validatePostResponse{}, fmt.Errorf("scheduled_at must be RFC3339: %w", err)
		}
		scheduledAt = parsed
	}

	svc := postsapp.ValidateService{
		Store:             s.Store,
		Registry:          s.providerRegistry(),
		DefaultMaxRetries: s.DefaultMaxRetries,
	}
	return svc.Validate(ctx, postsapp.ValidateInput{
		AccountID:     strings.TrimSpace(req.AccountID),
		Text:          strings.TrimSpace(req.Text),
		ScheduledAt:   scheduledAt,
		MediaIDs:      req.MediaIDs,
		Segments:      toAppSegments(normalizeRequestSegments(req.Segments)),
		MaxAttempts:   req.MaxAttempts,
		ReplyToPostID: strings.TrimSpace(req.ReplyToPostID),
		QuotePostID:   strings.TrimSpace(req.QuotePostID),
	})
}

func (s Server) handleValidatePost(w http.ResponseWriter, r *http.Request) {
	var req createPostRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid json body: %w", err))
		return
	}
	idempotencyKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if len(idempotencyKey) > 128 {
		writeError(w, http.StatusBadRequest, errors.New("Idempotency-Key too long (max 128 chars)"))
		return
	}
	out, err := s.validatePost(r.Context(), validatePostInput{
		AccountID:     req.AccountID,
		Text:          req.Text,
		ScheduledAt:   req.ScheduledAt,
		MediaIDs:      req.MediaIDs,
		Segments:      req.Segments,
		ReplyToPostID: req.ReplyToPostID,
		QuotePostID:   req.QuotePostID,
		MaxAttempts:   req.MaxAttempts,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
