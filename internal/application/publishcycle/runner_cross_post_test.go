package publishcycle

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/antoniolg/postflow/internal/domain"
	"github.com/antoniolg/postflow/internal/postflow"
)

type recordingOptsProvider struct {
	platform domain.Platform
	calls    []postflow.PublishOptions
}

func (p *recordingOptsProvider) Platform() domain.Platform {
	return p.platform
}

func (p *recordingOptsProvider) ValidateDraft(context.Context, domain.SocialAccount, postflow.Draft) ([]string, error) {
	return nil, nil
}

func (p *recordingOptsProvider) Publish(_ context.Context, _ domain.SocialAccount, _ postflow.Credentials, post domain.Post, opts postflow.PublishOptions) (postflow.PublishResult, error) {
	p.calls = append(p.calls, opts)
	return postflow.PublishResult{ExternalID: "ext_" + post.ID}, nil
}

func (p *recordingOptsProvider) RefreshIfNeeded(_ context.Context, _ domain.SocialAccount, credentials postflow.Credentials) (postflow.Credentials, bool, error) {
	return credentials, false, nil
}

func TestRunnerResolvesCrossPostReferences(t *testing.T) {
	tests := []struct {
		name             string
		platform         domain.Platform
		duePost          domain.Post
		targetPost       domain.Post
		expectedMode     postflow.PublishMode
		expectedParentID string
	}{
		{
			name:     "x cross-account reply",
			platform: domain.PlatformX,
			duePost: domain.Post{
				ID:            "pst_reply_x",
				AccountID:     "acc_b",
				Platform:      domain.PlatformX,
				RootPostID:    ptr("pst_reply_x"),
				ReplyToPostID: ptr("pst_target_x"),
			},
			targetPost: domain.Post{
				ID:         "pst_target_x",
				AccountID:  "acc_a",
				Platform:   domain.PlatformX,
				Status:     domain.PostStatusPublished,
				ExternalID: ptr("tw_100"),
			},
			expectedMode:     postflow.PublishModeReply,
			expectedParentID: "tw_100",
		},
		{
			name:     "x cross-account quote",
			platform: domain.PlatformX,
			duePost: domain.Post{
				ID:          "pst_quote_x",
				AccountID:   "acc_b",
				Platform:    domain.PlatformX,
				RootPostID:  ptr("pst_quote_x"),
				QuotePostID: ptr("pst_target_x"),
			},
			targetPost: domain.Post{
				ID:         "pst_target_x",
				AccountID:  "acc_a",
				Platform:   domain.PlatformX,
				Status:     domain.PostStatusPublished,
				ExternalID: ptr("tw_200"),
			},
			expectedMode:     postflow.PublishModeQuote,
			expectedParentID: "tw_200",
		},
		{
			name:     "linkedin cross-account reply resolves target not self root",
			platform: domain.PlatformLinkedIn,
			duePost: domain.Post{
				ID:            "pst_reply_li",
				AccountID:     "acc_b",
				Platform:      domain.PlatformLinkedIn,
				RootPostID:    ptr("pst_reply_li"),
				ReplyToPostID: ptr("pst_target_li"),
			},
			targetPost: domain.Post{
				ID:         "pst_target_li",
				AccountID:  "acc_a",
				Platform:   domain.PlatformLinkedIn,
				Status:     domain.PostStatusPublished,
				ExternalID: ptr("urn:li:ugcPost:999"),
			},
			expectedMode:     postflow.PublishModeComment,
			expectedParentID: "urn:li:ugcPost:999",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeStore{
				duePosts: []domain.Post{tc.duePost},
				postsByID: map[string]domain.Post{
					tc.duePost.ID:    tc.duePost,
					tc.targetPost.ID: tc.targetPost,
				},
				accountByID: map[string]domain.SocialAccount{
					tc.duePost.AccountID: {ID: tc.duePost.AccountID, Platform: tc.platform, Status: domain.AccountStatusConnected},
				},
			}
			provider := &recordingOptsProvider{platform: tc.platform}
			runner := Runner{
				Store:       store,
				Registry:    fakeRegistry{providers: map[domain.Platform]postflow.Provider{tc.platform: provider}},
				Credentials: &fakeCredentialsStore{},
			}

			runner.RunOnce(t.Context())

			if store.recordFailureCalls != 0 {
				t.Fatalf("expected 0 failure calls, got %d", store.recordFailureCalls)
			}
			if store.markPublishedCalls != 1 {
				t.Fatalf("expected 1 mark published call, got %d", store.markPublishedCalls)
			}
			if len(provider.calls) != 1 {
				t.Fatalf("expected 1 publish call, got %d", len(provider.calls))
			}
			if provider.calls[0].Mode != tc.expectedMode {
				t.Fatalf("expected mode %s, got %s", tc.expectedMode, provider.calls[0].Mode)
			}
			if provider.calls[0].ParentExternalID != tc.expectedParentID {
				t.Fatalf("expected parent_external_id %q, got %q", tc.expectedParentID, provider.calls[0].ParentExternalID)
			}
		})
	}
}

func TestRunnerFailsCrossPostReferenceErrors(t *testing.T) {
	tests := []struct {
		name       string
		platform   domain.Platform
		duePost    domain.Post
		postsByID  map[string]domain.Post
		wantErrSub string
	}{
		{
			name:     "target missing",
			platform: domain.PlatformX,
			duePost: domain.Post{
				ID:            "pst_1",
				AccountID:     "acc_1",
				Platform:      domain.PlatformX,
				ReplyToPostID: ptr("pst_missing"),
			},
			postsByID:  map[string]domain.Post{},
			wantErrSub: "not found",
		},
		{
			name:     "target draft",
			platform: domain.PlatformX,
			duePost: domain.Post{
				ID:            "pst_1",
				AccountID:     "acc_1",
				Platform:      domain.PlatformX,
				ReplyToPostID: ptr("pst_target"),
			},
			postsByID: map[string]domain.Post{
				"pst_target": {ID: "pst_target", Platform: domain.PlatformX, Status: domain.PostStatusDraft},
			},
			wantErrSub: "expected published",
		},
		{
			name:     "target canceled",
			platform: domain.PlatformX,
			duePost: domain.Post{
				ID:          "pst_1",
				AccountID:   "acc_1",
				Platform:    domain.PlatformX,
				QuotePostID: ptr("pst_target"),
			},
			postsByID: map[string]domain.Post{
				"pst_target": {ID: "pst_target", Platform: domain.PlatformX, Status: domain.PostStatusCanceled},
			},
			wantErrSub: "expected published",
		},
		{
			name:     "target failed",
			platform: domain.PlatformX,
			duePost: domain.Post{
				ID:          "pst_1",
				AccountID:   "acc_1",
				Platform:    domain.PlatformX,
				QuotePostID: ptr("pst_target"),
			},
			postsByID: map[string]domain.Post{
				"pst_target": {ID: "pst_target", Platform: domain.PlatformX, Status: domain.PostStatusFailed},
			},
			wantErrSub: "expected published",
		},
		{
			name:     "target missing external id",
			platform: domain.PlatformX,
			duePost: domain.Post{
				ID:            "pst_1",
				AccountID:     "acc_1",
				Platform:      domain.PlatformX,
				ReplyToPostID: ptr("pst_target"),
			},
			postsByID: map[string]domain.Post{
				"pst_target": {ID: "pst_target", Platform: domain.PlatformX, Status: domain.PostStatusPublished},
			},
			wantErrSub: "external id is missing",
		},
		{
			name:     "target platform mismatch",
			platform: domain.PlatformX,
			duePost: domain.Post{
				ID:            "pst_1",
				AccountID:     "acc_1",
				Platform:      domain.PlatformX,
				ReplyToPostID: ptr("pst_target"),
			},
			postsByID: map[string]domain.Post{
				"pst_target": {ID: "pst_target", Platform: domain.PlatformLinkedIn, Status: domain.PostStatusPublished, ExternalID: ptr("urn:li:ugcPost:1")},
			},
			wantErrSub: "does not match account platform",
		},
		{
			name:     "quote unsupported on linkedin",
			platform: domain.PlatformLinkedIn,
			duePost: domain.Post{
				ID:          "pst_1",
				AccountID:   "acc_1",
				Platform:    domain.PlatformLinkedIn,
				QuotePostID: ptr("pst_target"),
			},
			postsByID: map[string]domain.Post{
				"pst_target": {ID: "pst_target", Platform: domain.PlatformLinkedIn, Status: domain.PostStatusPublished, ExternalID: ptr("urn:li:ugcPost:1")},
			},
			wantErrSub: "quote posts are not supported",
		},
		{
			name:     "both reply and quote set",
			platform: domain.PlatformX,
			duePost: domain.Post{
				ID:            "pst_1",
				AccountID:     "acc_1",
				Platform:      domain.PlatformX,
				ReplyToPostID: ptr("pst_a"),
				QuotePostID:   ptr("pst_b"),
			},
			postsByID:  map[string]domain.Post{},
			wantErrSub: "cannot have both",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			notifier := &fakeFailureNotifier{}
			store := &fakeStore{
				duePosts:  []domain.Post{tc.duePost},
				postsByID: tc.postsByID,
				accountByID: map[string]domain.SocialAccount{
					tc.duePost.AccountID: {ID: tc.duePost.AccountID, Platform: tc.platform, Status: domain.AccountStatusConnected},
				},
			}
			provider := &recordingOptsProvider{platform: tc.platform}
			runner := Runner{
				Store:           store,
				Registry:        fakeRegistry{providers: map[domain.Platform]postflow.Provider{tc.platform: provider}},
				Credentials:     &fakeCredentialsStore{},
				FailureNotifier: notifier,
				RetryBackoff:    time.Second,
			}

			runner.RunOnce(t.Context())

			if store.recordFailureCalls != 1 {
				t.Fatalf("expected 1 failure call, got %d", store.recordFailureCalls)
			}
			if provider.publishCallsCount() != 0 {
				t.Fatalf("expected 0 provider publish calls, got %d", provider.publishCallsCount())
			}
			if len(notifier.calls) != 1 || notifier.calls[0].Error == nil {
				t.Fatalf("expected failure notification with error, got %+v", notifier.calls)
			}
			if !strings.Contains(strings.ToLower(notifier.calls[0].Error.Error()), strings.ToLower(tc.wantErrSub)) {
				t.Fatalf("expected error containing %q, got %q", tc.wantErrSub, notifier.calls[0].Error.Error())
			}
		})
	}
}

func (p *recordingOptsProvider) publishCallsCount() int {
	return len(p.calls)
}
