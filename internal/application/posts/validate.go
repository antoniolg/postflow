package posts

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/antoniolg/postflow/internal/application/ports"
	"github.com/antoniolg/postflow/internal/domain"
)

type ValidateStore interface {
	GetAccount(ctx context.Context, id string) (domain.SocialAccount, error)
	GetPost(ctx context.Context, id string) (domain.Post, error)
	GetMediaByIDs(ctx context.Context, ids []string) ([]domain.Media, error)
}

type ValidateService struct {
	Store             ValidateStore
	Registry          ports.ProviderRegistry
	DefaultMaxRetries int
}

type ValidateInput struct {
	AccountID     string
	Text          string
	ScheduledAt   time.Time
	MediaIDs      []string
	Segments      []ThreadSegmentInput
	MaxAttempts   int
	ReplyToPostID string
	QuotePostID   string
}

type NormalizedSegment struct {
	Text     string   `json:"text"`
	MediaIDs []string `json:"media_ids,omitempty"`
}

type NormalizedPost struct {
	AccountID     string              `json:"account_id"`
	Platform      string              `json:"platform"`
	Text          string              `json:"text"`
	ScheduledAt   string              `json:"scheduled_at"`
	MediaIDs      []string            `json:"media_ids"`
	Segments      []NormalizedSegment `json:"segments,omitempty"`
	ReplyToPostID string              `json:"reply_to_post_id,omitempty"`
	QuotePostID   string              `json:"quote_post_id,omitempty"`
	MaxAttempts   int                 `json:"max_attempts"`
}

type ValidateOutput struct {
	Valid      bool           `json:"valid"`
	Normalized NormalizedPost `json:"normalized"`
	Warnings   []string       `json:"warnings"`
}

func (s ValidateService) Validate(ctx context.Context, in ValidateInput) (ValidateOutput, error) {
	if s.Store == nil {
		return ValidateOutput{}, ErrStoreNotConfigured
	}
	if s.Registry == nil {
		return ValidateOutput{}, ErrRegistryNotConfigured
	}

	accountID := strings.TrimSpace(in.AccountID)
	if accountID == "" {
		return ValidateOutput{}, ValidationError{Err: ErrAccountIDRequired}
	}

	account, err := s.Store.GetAccount(ctx, accountID)
	if err != nil {
		return ValidateOutput{}, ValidationError{Err: ErrAccountNotFound}
	}
	if account.Status != domain.AccountStatusConnected {
		return ValidateOutput{}, ValidationError{Err: ErrAccountNotConnected}
	}
	provider, ok := s.Registry.Get(account.Platform)
	if !ok {
		return ValidateOutput{}, ValidationError{Err: ErrProviderNotConfigured}
	}

	segments, err := normalizeSegments(CreateInput{
		Text:     in.Text,
		MediaIDs: in.MediaIDs,
		Segments: in.Segments,
	})
	if err != nil {
		return ValidateOutput{}, ValidationError{Err: err}
	}

	ref := CrossPostReference{
		ReplyToPostID: in.ReplyToPostID,
		QuotePostID:   in.QuotePostID,
	}.Normalized()

	targetPost, err := ValidateCrossPostReference(ctx, s.Store, account, ref, !in.ScheduledAt.IsZero(), nil)
	if err != nil {
		return ValidateOutput{}, ValidationError{Err: err}
	}

	warnings, err := validateThreadSegmentsForAccountWithRef(ctx, s.Store, provider, account, segments, ref)
	if err != nil {
		return ValidateOutput{}, ValidationError{Err: err}
	}
	if warnings == nil {
		warnings = make([]string, 0)
	}

	maxAttempts := in.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = s.DefaultMaxRetries
		if maxAttempts <= 0 {
			maxAttempts = 3
		}
	}

	normalizedSegments := make([]NormalizedSegment, 0, len(segments))
	for _, segment := range segments {
		normalizedMediaIDs := make([]string, 0, len(segment.MediaIDs))
		for _, mediaID := range segment.MediaIDs {
			trimmed := strings.TrimSpace(mediaID)
			if trimmed != "" {
				normalizedMediaIDs = append(normalizedMediaIDs, trimmed)
			}
		}
		normalizedSegments = append(normalizedSegments, NormalizedSegment{
			Text:     strings.TrimSpace(segment.Text),
			MediaIDs: normalizedMediaIDs,
		})
	}

	if in.ScheduledAt.IsZero() {
		warnings = append(warnings, "draft mode: no scheduled_at provided")
	} else if in.ScheduledAt.UTC().Before(time.Now().UTC()) {
		warnings = append(warnings, "scheduled_at is in the past; post may publish immediately")
	}
	if ref.HasReference() && targetPost.Status == domain.PostStatusScheduled && !in.ScheduledAt.IsZero() && !targetPost.ScheduledAt.IsZero() && targetPost.ScheduledAt.After(in.ScheduledAt) {
		warnings = append(warnings, fmt.Sprintf("target post is scheduled later than this post; publishing will wait until %s", targetPost.ScheduledAt.UTC().Format(time.RFC3339)))
	}

	normalizedScheduledAt := ""
	if !in.ScheduledAt.IsZero() {
		normalizedScheduledAt = in.ScheduledAt.UTC().Format(time.RFC3339)
	}

	return ValidateOutput{
		Valid: true,
		Normalized: NormalizedPost{
			AccountID:     account.ID,
			Platform:      string(account.Platform),
			Text:          strings.TrimSpace(segments[0].Text),
			ScheduledAt:   normalizedScheduledAt,
			MediaIDs:      normalizedSegments[0].MediaIDs,
			Segments:      normalizedSegments,
			ReplyToPostID: ref.ReplyToPostID,
			QuotePostID:   ref.QuotePostID,
			MaxAttempts:   maxAttempts,
		},
		Warnings: warnings,
	}, nil
}
