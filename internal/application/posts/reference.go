package posts

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/antoniolg/postflow/internal/domain"
)

const maxReferenceCycleHops = 256

var (
	ErrReferenceMutuallyExclusive = errors.New("reply_to_post_id and quote_post_id are mutually exclusive")
	ErrClearReferenceConflict     = errors.New("clear_reference cannot be combined with reply_to_post_id or quote_post_id")
	ErrTargetPostNotFound         = errors.New("target post not found")
	ErrTargetPlatformMismatch     = errors.New("target post platform does not match account platform")
	ErrQuoteUnsupportedPlatform   = errors.New("quote_post_id is only supported on x")
	ErrReferenceCycle             = errors.New("post reference creates a dependency cycle")
	ErrReferenceRootOnly          = errors.New("reply_to_post_id and quote_post_id can only be edited on the root post of a thread")
)

type CrossPostReference struct {
	ReplyToPostID string
	QuotePostID   string
}

func (r CrossPostReference) Normalized() CrossPostReference {
	return CrossPostReference{
		ReplyToPostID: strings.TrimSpace(r.ReplyToPostID),
		QuotePostID:   strings.TrimSpace(r.QuotePostID),
	}
}

func (r CrossPostReference) HasReference() bool {
	n := r.Normalized()
	return n.ReplyToPostID != "" || n.QuotePostID != ""
}

func (r CrossPostReference) IsReply() bool {
	n := r.Normalized()
	return n.ReplyToPostID != "" && n.QuotePostID == ""
}

func (r CrossPostReference) IsQuote() bool {
	n := r.Normalized()
	return n.QuotePostID != "" && n.ReplyToPostID == ""
}

func (r CrossPostReference) TargetPostID() string {
	n := r.Normalized()
	if n.QuotePostID != "" {
		return n.QuotePostID
	}
	return n.ReplyToPostID
}

type PostLookupStore interface {
	GetPost(ctx context.Context, id string) (domain.Post, error)
}

func PlatformSupportsQuote(platform domain.Platform) bool {
	return platform == domain.PlatformX
}

func refFromPost(post domain.Post) CrossPostReference {
	var ref CrossPostReference
	if post.ReplyToPostID != nil {
		ref.ReplyToPostID = strings.TrimSpace(*post.ReplyToPostID)
	}
	if post.QuotePostID != nil {
		ref.QuotePostID = strings.TrimSpace(*post.QuotePostID)
	}
	return ref.Normalized()
}

func ValidateCrossPostReference(
	ctx context.Context,
	store PostLookupStore,
	account domain.SocialAccount,
	ref CrossPostReference,
	isScheduled bool,
	editingPost *domain.Post,
) (domain.Post, error) {
	ref = ref.Normalized()
	if ref.ReplyToPostID != "" && ref.QuotePostID != "" {
		return domain.Post{}, ErrReferenceMutuallyExclusive
	}
	if !ref.HasReference() {
		return domain.Post{}, nil
	}
	if ref.IsQuote() && !PlatformSupportsQuote(account.Platform) {
		return domain.Post{}, ErrQuoteUnsupportedPlatform
	}

	targetID := ref.TargetPostID()
	target, err := store.GetPost(ctx, targetID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.Post{}, fmt.Errorf("%w: %s", ErrTargetPostNotFound, targetID)
		}
		return domain.Post{}, err
	}
	if target.Platform != account.Platform {
		return domain.Post{}, fmt.Errorf("%w (%s != %s)", ErrTargetPlatformMismatch, target.Platform, account.Platform)
	}

	switch target.Status {
	case domain.PostStatusScheduled, domain.PostStatusPublishing:
	case domain.PostStatusPublished:
		if target.ExternalID == nil || strings.TrimSpace(*target.ExternalID) == "" {
			return domain.Post{}, fmt.Errorf("target post %s is published without external_id and cannot be referenced", target.ID)
		}
	case domain.PostStatusDraft:
		if isScheduled {
			return domain.Post{}, fmt.Errorf("scheduled post cannot reference draft target post %s", target.ID)
		}
	default:
		return domain.Post{}, fmt.Errorf("target post %s has status %s and cannot be referenced", target.ID, target.Status)
	}

	if editingPost != nil {
		if err := ensureNoReferenceCycle(ctx, store, target, *editingPost); err != nil {
			return domain.Post{}, err
		}
	}

	return target, nil
}

func ensureNoReferenceCycle(ctx context.Context, store PostLookupStore, target domain.Post, editingPost domain.Post) error {
	editingID := strings.TrimSpace(editingPost.ID)
	editingRootID := effectivePostRootID(editingPost)
	if editingID == "" && editingRootID == "" {
		return nil
	}

	queue := []domain.Post{target}
	visited := map[string]struct{}{
		strings.TrimSpace(target.ID): {},
	}

	for idx := 0; idx < len(queue); idx++ {
		if idx >= maxReferenceCycleHops {
			return ErrReferenceCycle
		}
		curr := queue[idx]
		currID := strings.TrimSpace(curr.ID)
		currRootID := effectivePostRootID(curr)
		if (editingID != "" && currID == editingID) || (editingRootID != "" && currRootID == editingRootID) {
			return ErrReferenceCycle
		}

		nextIDs := dependencyEdgeIDs(curr)
		for _, nextID := range nextIDs {
			if _, ok := visited[nextID]; ok {
				continue
			}
			visited[nextID] = struct{}{}
			if (editingID != "" && nextID == editingID) || (editingRootID != "" && nextID == editingRootID) {
				return ErrReferenceCycle
			}
			nextPost, err := store.GetPost(ctx, nextID)
			if err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					continue
				}
				return err
			}
			queue = append(queue, nextPost)
		}
	}
	return nil
}

func dependencyEdgeIDs(post domain.Post) []string {
	candidates := make([]string, 0, 4)
	addPtr := func(value *string) {
		if value == nil {
			return
		}
		trimmed := strings.TrimSpace(*value)
		if trimmed != "" {
			candidates = append(candidates, trimmed)
		}
	}
	addPtr(post.ReplyToPostID)
	addPtr(post.QuotePostID)
	addPtr(post.ParentPostID)
	if rootID := effectivePostRootID(post); rootID != "" && rootID != strings.TrimSpace(post.ID) {
		candidates = append(candidates, rootID)
	}
	return candidates
}

func effectivePostRootID(post domain.Post) string {
	if post.RootPostID != nil && strings.TrimSpace(*post.RootPostID) != "" {
		return strings.TrimSpace(*post.RootPostID)
	}
	return strings.TrimSpace(post.ID)
}
