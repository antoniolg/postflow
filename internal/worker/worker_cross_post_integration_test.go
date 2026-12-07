package worker

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/antoniolg/postflow/internal/db"
	"github.com/antoniolg/postflow/internal/domain"
	"github.com/antoniolg/postflow/internal/postflow"
)

type crossPostWorkerCall struct {
	accountID        string
	token            string
	postID           string
	mode             postflow.PublishMode
	parentExternalID string
}

type crossPostRecordingProvider struct {
	platform domain.Platform
	calls    []crossPostWorkerCall
	failID   string
}

func (p *crossPostRecordingProvider) Platform() domain.Platform {
	return p.platform
}

func (p *crossPostRecordingProvider) ValidateDraft(context.Context, domain.SocialAccount, postflow.Draft) ([]string, error) {
	return nil, nil
}

func (p *crossPostRecordingProvider) Publish(_ context.Context, account domain.SocialAccount, credentials postflow.Credentials, post domain.Post, opts postflow.PublishOptions) (postflow.PublishResult, error) {
	if p.failID != "" && post.ID == p.failID {
		return postflow.PublishResult{}, errors.New("forced publish error")
	}
	p.calls = append(p.calls, crossPostWorkerCall{
		accountID:        account.ID,
		token:            credentials.AccessToken,
		postID:           post.ID,
		mode:             opts.Mode,
		parentExternalID: strings.TrimSpace(opts.ParentExternalID),
	})
	url := ""
	if opts.Mode == postflow.PublishModeRoot || opts.Mode == postflow.PublishModeQuote || (opts.Mode == postflow.PublishModeReply && post.ReplyToPostID != nil) {
		url = "https://x.com/" + account.ExternalAccountID + "/status/ext_" + post.ID
	}
	return postflow.PublishResult{
		ExternalID:   "ext_" + post.ID,
		PublishedURL: url,
	}, nil
}

func (p *crossPostRecordingProvider) RefreshIfNeeded(_ context.Context, _ domain.SocialAccount, credentials postflow.Credentials) (postflow.Credentials, bool, error) {
	return credentials, false, nil
}

func saveWorkerAccountCreds(t *testing.T, store *db.Store, creds workerCredentialsStore, accountID, token string) {
	t.Helper()
	if err := creds.SaveCredentials(t.Context(), accountID, postflow.Credentials{
		AccessToken: token,
		TokenType:   "bearer",
		Extra:       map[string]string{"username": accountID},
	}); err != nil {
		t.Fatalf("save credentials for %s: %v", accountID, err)
	}
}

func createNamedWorkerAccount(t *testing.T, store *db.Store, platform domain.Platform, externalID string) domain.SocialAccount {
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

func TestWorkerCrossAccountXReplyAndQuoteWithMultiSegment(t *testing.T) {
	t.Parallel()

	store := openWorkerTestStore(t)
	cipher := newWorkerTestCipher(t)
	creds := workerCredentialsStore{worker: Worker{Store: store, Cipher: cipher}}

	accA := createNamedWorkerAccount(t, store, domain.PlatformX, "antonioleivag")
	accB := createNamedWorkerAccount(t, store, domain.PlatformX, "devexpert_io")
	saveWorkerAccountCreds(t, store, creds, accA.ID, "tok_antonio")
	saveWorkerAccountCreds(t, store, creds, accB.ID, "tok_devexpert")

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

	past := time.Now().UTC().Add(-2 * time.Minute)
	// Account A native post (initially scheduled slightly earlier, due now)
	postA, err := store.CreatePost(t.Context(), db.CreatePostParams{
		Post: domain.Post{
			AccountID:   accA.ID,
			Platform:    domain.PlatformX,
			Text:        "Account A announcement",
			Status:      domain.PostStatusScheduled,
			ScheduledAt: past.Add(-1 * time.Minute),
			MaxAttempts: 3,
		},
	})
	if err != nil {
		t.Fatalf("create postA: %v", err)
	}
	postAID := postA.Post.ID

	// Account B reply to Account A (also due now, must wait for A to publish first)
	replyB, err := store.CreatePost(t.Context(), db.CreatePostParams{
		Post: domain.Post{
			AccountID:     accB.ID,
			Platform:      domain.PlatformX,
			Text:          "Account B reply with chart",
			Status:        domain.PostStatusScheduled,
			ScheduledAt:   past,
			ReplyToPostID: &postAID,
			MaxAttempts:   3,
		},
		MediaIDs: []string{media.ID},
	})
	if err != nil {
		t.Fatalf("create replyB: %v", err)
	}

	// Account A 2-segment quote of Account B's reply (due now, must wait for replyB -> and segment 2 waits for segment 1)
	replyBID := replyB.Post.ID
	quoteA1, err := store.CreatePost(t.Context(), db.CreatePostParams{
		Post: domain.Post{
			AccountID:      accA.ID,
			Platform:       domain.PlatformX,
			Text:           "Account A quote seg 1",
			Status:         domain.PostStatusScheduled,
			ScheduledAt:    past.Add(10 * time.Second),
			ThreadGroupID:  "thd_quote_a",
			ThreadPosition: 1,
			QuotePostID:    &replyBID,
			MaxAttempts:    3,
		},
	})
	if err != nil {
		t.Fatalf("create quoteA1: %v", err)
	}
	quoteA1ID := quoteA1.Post.ID
	quoteA2, err := store.CreatePost(t.Context(), db.CreatePostParams{
		Post: domain.Post{
			AccountID:      accA.ID,
			Platform:       domain.PlatformX,
			Text:           "Account A quote seg 2 follow-up",
			Status:         domain.PostStatusScheduled,
			ScheduledAt:    past.Add(10 * time.Second),
			ThreadGroupID:  "thd_quote_a",
			ThreadPosition: 2,
			ParentPostID:   &quoteA1ID,
			RootPostID:     &quoteA1ID,
			MaxAttempts:    3,
		},
	})
	if err != nil {
		t.Fatalf("create quoteA2: %v", err)
	}

	provider := &crossPostRecordingProvider{platform: domain.PlatformX}
	registry := postflow.NewProviderRegistry(provider)

	// Cycle 1: only postA is published.
	runPublishCycleOnce(t, store, registry, creds, 5*time.Second, 2*time.Second)
	if len(provider.calls) != 1 || provider.calls[0].postID != postAID || provider.calls[0].token != "tok_antonio" || provider.calls[0].mode != postflow.PublishModeRoot {
		t.Fatalf("unexpected cycle 1 calls: %+v", provider.calls)
	}

	// Cycle 2: replyB publishes with Account B's token, PublishModeReply, parent = postA external ID.
	runPublishCycleOnce(t, store, registry, creds, 5*time.Second, 2*time.Second)
	if len(provider.calls) != 2 {
		t.Fatalf("expected 2 calls after cycle 2, got %d", len(provider.calls))
	}
	c2 := provider.calls[1]
	if c2.postID != replyBID || c2.token != "tok_devexpert" || c2.mode != postflow.PublishModeReply || c2.parentExternalID != "ext_"+postAID {
		t.Fatalf("unexpected cycle 2 call: %+v", c2)
	}
	replyBGot, err := store.GetPost(t.Context(), replyBID)
	if err != nil {
		t.Fatalf("get replyB: %v", err)
	}
	if replyBGot.PublishedURL == nil || !strings.Contains(*replyBGot.PublishedURL, "ext_"+replyBID) {
		t.Fatalf("expected standalone published_url on cross-account reply, got %+v", replyBGot.PublishedURL)
	}

	// Cycle 3: quoteA1 publishes with Account A's token, PublishModeQuote, parent = replyB external ID.
	runPublishCycleOnce(t, store, registry, creds, 5*time.Second, 2*time.Second)
	if len(provider.calls) != 3 {
		t.Fatalf("expected 3 calls after cycle 3, got %d", len(provider.calls))
	}
	c3 := provider.calls[2]
	if c3.postID != quoteA1ID || c3.token != "tok_antonio" || c3.mode != postflow.PublishModeQuote || c3.parentExternalID != "ext_"+replyBID {
		t.Fatalf("unexpected cycle 3 call: %+v", c3)
	}
	quoteA1Got, err := store.GetPost(t.Context(), quoteA1ID)
	if err != nil {
		t.Fatalf("get quoteA1: %v", err)
	}
	if quoteA1Got.PublishedURL == nil || !strings.Contains(*quoteA1Got.PublishedURL, "ext_"+quoteA1ID) {
		t.Fatalf("expected standalone published_url on quote tweet, got %+v", quoteA1Got.PublishedURL)
	}

	// Cycle 4: quoteA2 publishes as intra-thread reply to quoteA1.
	runPublishCycleOnce(t, store, registry, creds, 5*time.Second, 2*time.Second)
	if len(provider.calls) != 4 {
		t.Fatalf("expected 4 calls after cycle 4, got %d", len(provider.calls))
	}
	c4 := provider.calls[3]
	if c4.postID != quoteA2.Post.ID || c4.token != "tok_antonio" || c4.mode != postflow.PublishModeReply || c4.parentExternalID != "ext_"+quoteA1ID {
		t.Fatalf("unexpected cycle 4 call: %+v", c4)
	}
}

func TestWorkerCrossAccountLinkedInReplyAndNestedFollowUp(t *testing.T) {
	t.Parallel()

	store := openWorkerTestStore(t)
	cipher := newWorkerTestCipher(t)
	creds := workerCredentialsStore{worker: Worker{Store: store, Cipher: cipher}}

	accA := createNamedWorkerAccount(t, store, domain.PlatformLinkedIn, "member_antonio")
	accB := createNamedWorkerAccount(t, store, domain.PlatformLinkedIn, "org_devexpert")
	saveWorkerAccountCreds(t, store, creds, accA.ID, "tok_li_a")
	saveWorkerAccountCreds(t, store, creds, accB.ID, "tok_li_b")

	past := time.Now().UTC().Add(-2 * time.Minute)
	postA, err := store.CreatePost(t.Context(), db.CreatePostParams{
		Post: domain.Post{
			AccountID:   accA.ID,
			Platform:    domain.PlatformLinkedIn,
			Text:        "LinkedIn post A",
			Status:      domain.PostStatusScheduled,
			ScheduledAt: past.Add(-1 * time.Minute),
			MaxAttempts: 3,
		},
	})
	if err != nil {
		t.Fatalf("create postA: %v", err)
	}
	postAID := postA.Post.ID

	replyB1, err := store.CreatePost(t.Context(), db.CreatePostParams{
		Post: domain.Post{
			AccountID:      accB.ID,
			Platform:       domain.PlatformLinkedIn,
			Text:           "LinkedIn reply B seg 1",
			Status:         domain.PostStatusScheduled,
			ScheduledAt:    past,
			ThreadGroupID:  "thd_li_reply",
			ThreadPosition: 1,
			ReplyToPostID:  &postAID,
			MaxAttempts:    3,
		},
	})
	if err != nil {
		t.Fatalf("create replyB1: %v", err)
	}
	replyB1ID := replyB1.Post.ID
	replyB2, err := store.CreatePost(t.Context(), db.CreatePostParams{
		Post: domain.Post{
			AccountID:      accB.ID,
			Platform:       domain.PlatformLinkedIn,
			Text:           "LinkedIn reply B seg 2",
			Status:         domain.PostStatusScheduled,
			ScheduledAt:    past,
			ThreadGroupID:  "thd_li_reply",
			ThreadPosition: 2,
			ParentPostID:   &replyB1ID,
			RootPostID:     &replyB1ID,
			MaxAttempts:    3,
		},
	})
	if err != nil {
		t.Fatalf("create replyB2: %v", err)
	}

	provider := &crossPostRecordingProvider{platform: domain.PlatformLinkedIn}
	registry := postflow.NewProviderRegistry(provider)

	// Cycle 1: postA publishes.
	runPublishCycleOnce(t, store, registry, creds, 5*time.Second, 2*time.Second)
	// Cycle 2: replyB1 publishes via PublishModeComment targeting postA's external ID (NOT replyB1's root).
	runPublishCycleOnce(t, store, registry, creds, 5*time.Second, 2*time.Second)
	// Cycle 3: replyB2 publishes via PublishModeComment targeting replyB1's external ID (root of B's thread).
	runPublishCycleOnce(t, store, registry, creds, 5*time.Second, 2*time.Second)

	if len(provider.calls) != 3 {
		t.Fatalf("expected 3 linkedin calls, got %d (%+v)", len(provider.calls), provider.calls)
	}
	if provider.calls[1].mode != postflow.PublishModeComment || provider.calls[1].parentExternalID != "ext_"+postAID || provider.calls[1].token != "tok_li_b" {
		t.Fatalf("unexpected linkedin cross reply call: %+v", provider.calls[1])
	}
	if provider.calls[2].postID != replyB2.Post.ID || provider.calls[2].mode != postflow.PublishModeComment || provider.calls[2].parentExternalID != "ext_"+replyB1ID {
		t.Fatalf("unexpected linkedin seg 2 call: %+v", provider.calls[2])
	}
}

func TestWorkerCrossPostTargetFailureAndDraftTargetSafetyNet(t *testing.T) {
	t.Parallel()

	store := openWorkerTestStore(t)
	cipher := newWorkerTestCipher(t)
	creds := workerCredentialsStore{worker: Worker{Store: store, Cipher: cipher}}

	accA := createNamedWorkerAccount(t, store, domain.PlatformX, "acc_fail_a")
	accB := createNamedWorkerAccount(t, store, domain.PlatformX, "acc_fail_b")
	saveWorkerAccountCreds(t, store, creds, accA.ID, "tok_a")
	saveWorkerAccountCreds(t, store, creds, accB.ID, "tok_b")

	past := time.Now().UTC().Add(-2 * time.Minute)
	target, err := store.CreatePost(t.Context(), db.CreatePostParams{
		Post: domain.Post{
			AccountID:   accA.ID,
			Platform:    domain.PlatformX,
			Text:        "target will fail permanently",
			Status:      domain.PostStatusScheduled,
			ScheduledAt: past,
			MaxAttempts: 1,
		},
	})
	if err != nil {
		t.Fatalf("create target: %v", err)
	}
	targetID := target.Post.ID
	dep, err := store.CreatePost(t.Context(), db.CreatePostParams{
		Post: domain.Post{
			AccountID:   accB.ID,
			Platform:    domain.PlatformX,
			Text:        "dependent quote",
			Status:      domain.PostStatusScheduled,
			ScheduledAt: past,
			QuotePostID: &targetID,
			MaxAttempts: 3,
		},
	})
	if err != nil {
		t.Fatalf("create dep: %v", err)
	}

	provider := &crossPostRecordingProvider{platform: domain.PlatformX, failID: targetID}
	runPublishCycleOnce(t, store, postflow.NewProviderRegistry(provider), creds, 5*time.Second, 2*time.Second)

	depGot, err := store.GetPost(t.Context(), dep.Post.ID)
	if err != nil {
		t.Fatalf("get dep: %v", err)
	}
	if depGot.Status != domain.PostStatusFailed {
		t.Fatalf("expected dep to fail immediately when target failed permanently, got %s", depGot.Status)
	}
	if len(provider.calls) != 0 {
		t.Fatalf("expected dependent never to publish, got calls=%+v", provider.calls)
	}

	// Safety net: if a due post targets a draft post, worker claims and fails it cleanly instead of hanging forever.
	draftTarget, err := store.CreatePost(t.Context(), db.CreatePostParams{
		Post: domain.Post{
			AccountID:   accA.ID,
			Platform:    domain.PlatformX,
			Text:        "draft target",
			Status:      domain.PostStatusDraft,
			MaxAttempts: 3,
		},
	})
	if err != nil {
		t.Fatalf("create draftTarget: %v", err)
	}
	draftTargetID := draftTarget.Post.ID
	orphan, err := store.CreatePost(t.Context(), db.CreatePostParams{
		Post: domain.Post{
			AccountID:     accB.ID,
			Platform:      domain.PlatformX,
			Text:          "orphan pointing to draft",
			Status:        domain.PostStatusScheduled,
			ScheduledAt:   past,
			ReplyToPostID: &draftTargetID,
			MaxAttempts:   1,
		},
	})
	if err != nil {
		t.Fatalf("create orphan: %v", err)
	}

	provider.failID = ""
	runPublishCycleOnce(t, store, postflow.NewProviderRegistry(provider), creds, 5*time.Second, 2*time.Second)

	orphanGot, err := store.GetPost(t.Context(), orphan.Post.ID)
	if err != nil {
		t.Fatalf("get orphan: %v", err)
	}
	if orphanGot.Status != domain.PostStatusFailed || orphanGot.Error == nil || !strings.Contains(*orphanGot.Error, "expected published") {
		t.Fatalf("expected orphan failed via safety net, got status=%s err=%+v", orphanGot.Status, orphanGot.Error)
	}
	if len(provider.calls) != 0 {
		t.Fatalf("expected orphan never to publish, got calls=%+v", provider.calls)
	}
}
