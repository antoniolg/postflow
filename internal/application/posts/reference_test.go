package posts

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/antoniolg/postflow/internal/db"
	"github.com/antoniolg/postflow/internal/domain"
	"github.com/antoniolg/postflow/internal/postflow"
)

func newRealTestRegistry() *postflow.ProviderRegistry {
	return postflow.NewProviderRegistry(
		postflow.NewXProvider(postflow.XConfig{}),
		postflow.NewLinkedInProvider(postflow.LinkedInProviderConfig{}),
		postflow.NewFacebookProvider(postflow.MetaProviderConfig{}),
		postflow.NewInstagramProvider(postflow.MetaProviderConfig{}),
	)
}

func openPostsAppTestStore(t *testing.T) *db.Store {
	t.Helper()
	store, err := db.Open(filepath.Join(t.TempDir(), "posts-app.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func createTestSocialAccount(t *testing.T, store *db.Store, platform domain.Platform, externalID string) domain.SocialAccount {
	t.Helper()
	acc, err := store.UpsertAccount(t.Context(), db.UpsertAccountParams{
		Platform:          platform,
		DisplayName:       externalID,
		ExternalAccountID: externalID,
		AuthMethod:        domain.AuthMethodOAuth,
		Status:            domain.AccountStatusConnected,
	})
	if err != nil {
		t.Fatalf("upsert account %s: %v", externalID, err)
	}
	return acc
}

func TestCreateAndValidateCrossPostReferenceRules(t *testing.T) {
	store := openPostsAppTestStore(t)
	registry := newRealTestRegistry()
	createSvc := CreateService{Store: store, Registry: registry, DefaultMaxRetries: 3}
	validateSvc := ValidateService{Store: store, Registry: registry, DefaultMaxRetries: 3}

	xAccA := createTestSocialAccount(t, store, domain.PlatformX, "x_acc_a")
	xAccB := createTestSocialAccount(t, store, domain.PlatformX, "x_acc_b")
	liAccA := createTestSocialAccount(t, store, domain.PlatformLinkedIn, "li_acc_a")
	liAccB := createTestSocialAccount(t, store, domain.PlatformLinkedIn, "li_acc_b")
	fbAccA := createTestSocialAccount(t, store, domain.PlatformFacebook, "fb_acc_a")
	igAccA := createTestSocialAccount(t, store, domain.PlatformInstagram, "ig_acc_a")
	igAccB := createTestSocialAccount(t, store, domain.PlatformInstagram, "ig_acc_b")

	media, err := store.CreateMedia(t.Context(), domain.Media{
		Kind:         "image",
		OriginalName: "chart.png",
		StoragePath:  "/tmp/chart.png",
		MimeType:     "image/png",
		SizeBytes:    256,
	})
	if err != nil {
		t.Fatalf("create media: %v", err)
	}

	later := time.Now().UTC().Add(2 * time.Hour).Round(time.Second)

	// Target posts across platforms.
	xTargetOut, err := createSvc.Create(t.Context(), CreateInput{AccountIDs: []string{xAccA.ID}, Text: "x target", ScheduledAt: later})
	if err != nil {
		t.Fatalf("create x target: %v", err)
	}
	xTargetID := xTargetOut.Items[0].Post.ID

	xDraftOut, err := createSvc.Create(t.Context(), CreateInput{AccountIDs: []string{xAccA.ID}, Text: "x draft target"})
	if err != nil {
		t.Fatalf("create x draft target: %v", err)
	}
	xDraftID := xDraftOut.Items[0].Post.ID

	liTargetOut, err := createSvc.Create(t.Context(), CreateInput{AccountIDs: []string{liAccA.ID}, Text: "li target", ScheduledAt: later})
	if err != nil {
		t.Fatalf("create li target: %v", err)
	}
	liTargetID := liTargetOut.Items[0].Post.ID

	igTargetOut, err := createSvc.Create(t.Context(), CreateInput{AccountIDs: []string{igAccA.ID}, Text: "ig target", MediaIDs: []string{media.ID}, ScheduledAt: later})
	if err != nil {
		t.Fatalf("create ig target: %v", err)
	}
	igTargetID := igTargetOut.Items[0].Post.ID

	// 1. Valid X cross-account reply with media and multi-segment quote.
	replyOut, err := createSvc.Create(t.Context(), CreateInput{
		AccountIDs:    []string{xAccB.ID},
		Text:          "reply with chart",
		MediaIDs:      []string{media.ID},
		ScheduledAt:   later.Add(20 * time.Minute),
		ReplyToPostID: xTargetID,
	})
	if err != nil {
		t.Fatalf("create x cross-account reply: %v", err)
	}
	createdReply := replyOut.Items[0].Post
	if createdReply.ReplyToPostID == nil || *createdReply.ReplyToPostID != xTargetID {
		t.Fatalf("expected reply_to_post_id=%s, got %+v", xTargetID, createdReply.ReplyToPostID)
	}
	if createdReply.RootPostID == nil || *createdReply.RootPostID != createdReply.ID || createdReply.ThreadGroupID == xTargetOut.Items[0].Post.ThreadGroupID {
		t.Fatalf("expected isolated thread metadata on reply, got %+v", createdReply)
	}

	quoteOut, err := createSvc.Create(t.Context(), CreateInput{
		AccountIDs: []string{xAccB.ID},
		Segments: []ThreadSegmentInput{
			{Text: "quote seg 1"},
			{Text: "quote seg 2 follow up"},
		},
		ScheduledAt: later.Add(25 * time.Minute),
		QuotePostID: xTargetID,
	})
	if err != nil {
		t.Fatalf("create x multi-segment quote: %v", err)
	}
	if len(quoteOut.Items) != 2 {
		t.Fatalf("expected 2 segments, got %d", len(quoteOut.Items))
	}
	if quoteOut.Items[0].Post.QuotePostID == nil || *quoteOut.Items[0].Post.QuotePostID != xTargetID {
		t.Fatalf("expected quote_post_id on seg 1, got %+v", quoteOut.Items[0].Post.QuotePostID)
	}
	if quoteOut.Items[1].Post.QuotePostID != nil || quoteOut.Items[1].Post.ReplyToPostID != nil {
		t.Fatalf("expected seg 2 to have nil cross-post references")
	}

	// 2. Valid LinkedIn cross-account text reply; rejects media.
	liReplyOut, err := createSvc.Create(t.Context(), CreateInput{
		AccountIDs:    []string{liAccB.ID},
		Text:          "linkedin cross comment",
		ScheduledAt:   later.Add(15 * time.Minute),
		ReplyToPostID: liTargetID,
	})
	if err != nil {
		t.Fatalf("create linkedin cross reply: %v", err)
	}
	if liReplyOut.Items[0].Post.ReplyToPostID == nil || *liReplyOut.Items[0].Post.ReplyToPostID != liTargetID {
		t.Fatalf("expected reply_to_post_id on linkedin reply")
	}

	if _, err := createSvc.Create(t.Context(), CreateInput{
		AccountIDs:    []string{liAccB.ID},
		Text:          "linkedin cross comment with media",
		MediaIDs:      []string{media.ID},
		ScheduledAt:   later.Add(15 * time.Minute),
		ReplyToPostID: liTargetID,
	}); !IsValidationError(err) || !strings.Contains(strings.ToLower(err.Error()), "do not support media") {
		t.Fatalf("expected linkedin reply media error, got %v", err)
	}

	// 3. Instagram cross-account reply works without media (comment mode) and rejects media.
	if _, err := createSvc.Create(t.Context(), CreateInput{
		AccountIDs:    []string{igAccB.ID},
		Text:          "ig text comment",
		ScheduledAt:   later.Add(15 * time.Minute),
		ReplyToPostID: igTargetID,
	}); err != nil {
		t.Fatalf("expected text-only instagram cross reply to succeed, got %v", err)
	}
	if _, err := createSvc.Create(t.Context(), CreateInput{
		AccountIDs:    []string{igAccB.ID},
		Text:          "ig media comment",
		MediaIDs:      []string{media.ID},
		ScheduledAt:   later.Add(15 * time.Minute),
		ReplyToPostID: igTargetID,
	}); !IsValidationError(err) || !strings.Contains(strings.ToLower(err.Error()), "do not support media") {
		t.Fatalf("expected instagram reply media error, got %v", err)
	}

	// 4. Draft-to-draft allowed; scheduled-to-draft rejected.
	draftReplyOut, err := createSvc.Create(t.Context(), CreateInput{
		AccountIDs:    []string{xAccB.ID},
		Text:          "draft reply to draft",
		ReplyToPostID: xDraftID,
	})
	if err != nil {
		t.Fatalf("expected draft-to-draft reply to succeed, got %v", err)
	}
	if _, err := createSvc.Create(t.Context(), CreateInput{
		AccountIDs:    []string{xAccB.ID},
		Text:          "scheduled reply to draft",
		ScheduledAt:   later,
		ReplyToPostID: xDraftID,
	}); !IsValidationError(err) || !strings.Contains(strings.ToLower(err.Error()), "draft") {
		t.Fatalf("expected scheduled-to-draft validation error, got %v", err)
	}

	// 5. Quote unsupported on non-X platforms.
	for _, tc := range []struct {
		accountID string
		targetID  string
	}{
		{liAccB.ID, liTargetID},
		{fbAccA.ID, liTargetID},
		{igAccB.ID, igTargetID},
	} {
		if _, err := createSvc.Create(t.Context(), CreateInput{
			AccountIDs:  []string{tc.accountID},
			Text:        "quote attempt",
			ScheduledAt: later,
			QuotePostID: tc.targetID,
		}); !errors.Is(err, ErrQuoteUnsupportedPlatform) {
			t.Fatalf("expected ErrQuoteUnsupportedPlatform for account %s, got %v", tc.accountID, err)
		}
	}

	// 6. Platform mismatch, missing target, mutually exclusive, canceled/failed/published-no-ext targets.
	if _, err := createSvc.Create(t.Context(), CreateInput{
		AccountIDs:    []string{xAccB.ID},
		Text:          "mismatch",
		ScheduledAt:   later,
		ReplyToPostID: liTargetID,
	}); !errors.Is(err, ErrTargetPlatformMismatch) {
		t.Fatalf("expected ErrTargetPlatformMismatch, got %v", err)
	}
	if _, err := createSvc.Create(t.Context(), CreateInput{
		AccountIDs:    []string{xAccB.ID},
		Text:          "missing",
		ScheduledAt:   later,
		ReplyToPostID: "pst_missing",
	}); !errors.Is(err, ErrTargetPostNotFound) {
		t.Fatalf("expected ErrTargetPostNotFound, got %v", err)
	}
	if _, err := createSvc.Create(t.Context(), CreateInput{
		AccountIDs:    []string{xAccB.ID},
		Text:          "both",
		ScheduledAt:   later,
		ReplyToPostID: xTargetID,
		QuotePostID:   xTargetID,
	}); !errors.Is(err, ErrReferenceMutuallyExclusive) {
		t.Fatalf("expected ErrReferenceMutuallyExclusive, got %v", err)
	}

	// Published target with vs without external_id.
	pubNoExt, err := store.CreatePost(t.Context(), db.CreatePostParams{
		Post: domain.Post{AccountID: xAccA.ID, Text: "no ext", Status: domain.PostStatusPublished, ScheduledAt: later},
	})
	if err != nil {
		t.Fatalf("seed pubNoExt: %v", err)
	}
	if _, err := createSvc.Create(t.Context(), CreateInput{
		AccountIDs:    []string{xAccB.ID},
		Text:          "ref pub no ext",
		ScheduledAt:   later,
		ReplyToPostID: pubNoExt.Post.ID,
	}); !IsValidationError(err) || !strings.Contains(err.Error(), "external_id") {
		t.Fatalf("expected published without external_id error, got %v", err)
	}

	// Canceled target rejected.
	canceledTarget, err := store.CreatePost(t.Context(), db.CreatePostParams{
		Post: domain.Post{AccountID: xAccA.ID, Text: "canceled", Status: domain.PostStatusCanceled, ScheduledAt: later},
	})
	if err != nil {
		t.Fatalf("seed canceled: %v", err)
	}
	if _, err := createSvc.Create(t.Context(), CreateInput{
		AccountIDs:    []string{xAccB.ID},
		Text:          "ref canceled",
		ScheduledAt:   later,
		ReplyToPostID: canceledTarget.Post.ID,
	}); !IsValidationError(err) || !strings.Contains(err.Error(), "canceled") {
		t.Fatalf("expected canceled target validation error, got %v", err)
	}

	// 7. ValidateService warns when target is scheduled later than dependent post.
	valOut, err := validateSvc.Validate(t.Context(), ValidateInput{
		AccountID:     xAccB.ID,
		Text:          "reply scheduled earlier than target",
		ScheduledAt:   later.Add(-30 * time.Minute),
		ReplyToPostID: xTargetID,
	})
	if err != nil {
		t.Fatalf("validate earlier than target: %v", err)
	}
	if valOut.Normalized.ReplyToPostID != xTargetID {
		t.Fatalf("expected normalized reply_to_post_id=%s, got %q", xTargetID, valOut.Normalized.ReplyToPostID)
	}
	foundLaterWarn := false
	for _, w := range valOut.Warnings {
		if strings.Contains(w, "scheduled later than this post") {
			foundLaterWarn = true
			break
		}
	}
	if !foundLaterWarn {
		t.Fatalf("expected target scheduled later warning, got %v", valOut.Warnings)
	}

	// 8. MutationsService ScheduleDraft rejects scheduling draft-to-draft until target is scheduled.
	mutSvc := MutationsService{Store: store, Registry: registry}
	if _, err := mutSvc.ScheduleDraft(t.Context(), draftReplyOut.Items[0].Post.ID, later); !IsValidationError(err) || !strings.Contains(err.Error(), "draft") {
		t.Fatalf("expected ScheduleDraft to reject draft target, got %v", err)
	}
	if _, err := mutSvc.ScheduleDraft(t.Context(), xDraftID, later); err != nil {
		t.Fatalf("schedule target draft: %v", err)
	}
	if _, err := mutSvc.ScheduleDraft(t.Context(), draftReplyOut.Items[0].Post.ID, later.Add(10*time.Minute)); err != nil {
		t.Fatalf("expected ScheduleDraft to succeed once target scheduled, got %v", err)
	}
}

func TestMutationsCrossPostReferenceEditCyclesAndRootOnly(t *testing.T) {
	store := openPostsAppTestStore(t)
	registry := newRealTestRegistry()
	createSvc := CreateService{Store: store, Registry: registry, DefaultMaxRetries: 3}
	mutSvc := MutationsService{Store: store, Registry: registry}

	xAccA := createTestSocialAccount(t, store, domain.PlatformX, "x_mut_a")
	xAccB := createTestSocialAccount(t, store, domain.PlatformX, "x_mut_b")
	later := time.Now().UTC().Add(time.Hour).Round(time.Second)

	pAOut, err := createSvc.Create(t.Context(), CreateInput{AccountIDs: []string{xAccA.ID}, Text: "post A", ScheduledAt: later})
	if err != nil {
		t.Fatalf("create A: %v", err)
	}
	pA := pAOut.Items[0].Post

	pBOut, err := createSvc.Create(t.Context(), CreateInput{
		AccountIDs: []string{xAccB.ID},
		Segments: []ThreadSegmentInput{
			{Text: "post B1"},
			{Text: "post B2"},
		},
		ScheduledAt:   later.Add(5 * time.Minute),
		ReplyToPostID: pA.ID,
	})
	if err != nil {
		t.Fatalf("create B: %v", err)
	}
	pB1 := pBOut.Items[0].Post
	pB2 := pBOut.Items[1].Post

	pCOut, err := createSvc.Create(t.Context(), CreateInput{
		AccountIDs:  []string{xAccA.ID},
		Text:        "post C quotes B2",
		ScheduledAt: later.Add(10 * time.Minute),
		QuotePostID: pB2.ID,
	})
	if err != nil {
		t.Fatalf("create C: %v", err)
	}
	pC := pCOut.Items[0].Post

	// ClearReference conflict error.
	if _, err := mutSvc.UpdateEditable(t.Context(), EditInput{
		PostID:         pB1.ID,
		Text:           "x",
		ClearReference: true,
		QuotePostID:    pA.ID,
	}, nil); !errors.Is(err, ErrClearReferenceConflict) {
		t.Fatalf("expected ErrClearReferenceConflict, got %v", err)
	}

	// Self-reference rejected.
	if _, err := mutSvc.UpdateEditable(t.Context(), EditInput{
		PostID:        pA.ID,
		Text:          "self ref",
		ReplyToPostID: pA.ID,
	}, nil); !errors.Is(err, ErrReferenceCycle) {
		t.Fatalf("expected ErrReferenceCycle on self ref, got %v", err)
	}

	// Self-thread reference rejected (B1 cannot quote B2).
	if _, err := mutSvc.UpdateEditable(t.Context(), EditInput{
		PostID:      pB1.ID,
		Text:        "self thread ref",
		QuotePostID: pB2.ID,
	}, nil); !errors.Is(err, ErrReferenceCycle) {
		t.Fatalf("expected ErrReferenceCycle on self-thread ref, got %v", err)
	}

	// Transitive cycle rejected: A -> C -> B2 (same thread as B1), and pA editing to reference C creates cycle A -> C -> B2 -> B1 -> A!
	if _, err := mutSvc.UpdateEditable(t.Context(), EditInput{
		PostID:      pA.ID,
		Text:        "cycle A -> C -> B2 -> B1 -> A",
		QuotePostID: pC.ID,
	}, nil); !errors.Is(err, ErrReferenceCycle) {
		t.Fatalf("expected ErrReferenceCycle on transitive cycle, got %v", err)
	}

	// Root-only enforcement when editing segment 2 directly with a reference.
	if _, err := mutSvc.UpdateEditable(t.Context(), EditInput{
		PostID:        pB2.ID,
		Text:          "edit seg 2",
		ReplyToPostID: pA.ID,
	}, nil); !errors.Is(err, ErrReferenceRootOnly) {
		t.Fatalf("expected ErrReferenceRootOnly on child segment edit, got %v", err)
	}

	// Plain edit preserves reference.
	editedB1, err := mutSvc.UpdateEditable(t.Context(), EditInput{
		PostID: pB1.ID,
		Text:   "post B1 text updated",
	}, nil)
	if err != nil {
		t.Fatalf("plain edit B1: %v", err)
	}
	if editedB1.ReplyToPostID == nil || *editedB1.ReplyToPostID != pA.ID {
		t.Fatalf("expected plain edit to preserve reply_to_post_id, got %+v", editedB1.ReplyToPostID)
	}

	// Switch reply -> quote and update segments, then clear reference.
	editedThread, err := mutSvc.UpdateEditable(t.Context(), EditInput{
		PostID: pB1.ID,
		Segments: []ThreadSegmentInput{
			{Text: "post B1 switched to quote"},
			{Text: "post B2 updated"},
		},
		QuotePostID: pA.ID,
	}, nil)
	if err != nil {
		t.Fatalf("switch thread to quote: %v", err)
	}
	if editedThread.ReplyToPostID != nil || editedThread.QuotePostID == nil || *editedThread.QuotePostID != pA.ID {
		t.Fatalf("expected thread root switched to quote %s, got reply=%+v quote=%+v", pA.ID, editedThread.ReplyToPostID, editedThread.QuotePostID)
	}

	cleared, err := mutSvc.UpdateEditable(t.Context(), EditInput{
		PostID:         pB1.ID,
		Text:           "post B1 cleared ref",
		ClearReference: true,
	}, nil)
	if err != nil {
		t.Fatalf("clear reference: %v", err)
	}
	if cleared.ReplyToPostID != nil || cleared.QuotePostID != nil {
		t.Fatalf("expected references cleared, got reply=%+v quote=%+v", cleared.ReplyToPostID, cleared.QuotePostID)
	}
}
