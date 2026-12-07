package db

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/antoniolg/postflow/internal/domain"
)

func TestClaimDuePostsHoldsAndReleasesCrossPostDependents(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "claim-deps.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	accA := createTestAccount(t, store, domain.PlatformX)
	accB := createTestAccount(t, store, domain.PlatformX)

	past := time.Now().UTC().Add(-2 * time.Minute)
	future := time.Now().UTC().Add(30 * time.Minute)

	target, err := store.CreatePost(ctx, CreatePostParams{
		Post: domain.Post{
			AccountID:   accA.ID,
			Text:        "target due later",
			Status:      domain.PostStatusScheduled,
			ScheduledAt: future,
			MaxAttempts: 3,
		},
	})
	if err != nil {
		t.Fatalf("create target: %v", err)
	}
	targetID := target.Post.ID

	replyDueNow, err := store.CreatePost(ctx, CreatePostParams{
		Post: domain.Post{
			AccountID:     accB.ID,
			Text:          "reply due now",
			Status:        domain.PostStatusScheduled,
			ScheduledAt:   past,
			ReplyToPostID: &targetID,
			MaxAttempts:   3,
		},
	})
	if err != nil {
		t.Fatalf("create reply: %v", err)
	}
	quoteDueLater, err := store.CreatePost(ctx, CreatePostParams{
		Post: domain.Post{
			AccountID:   accB.ID,
			Text:        "quote due later",
			Status:      domain.PostStatusScheduled,
			ScheduledAt: future,
			QuotePostID: &targetID,
			MaxAttempts: 3,
		},
	})
	if err != nil {
		t.Fatalf("create quote: %v", err)
	}

	// While target is scheduled, replyDueNow must be held even though its scheduled_at is in the past.
	claimed, err := store.ClaimDuePosts(ctx, 10)
	if err != nil {
		t.Fatalf("claim while target scheduled: %v", err)
	}
	if len(claimed) != 0 {
		t.Fatalf("expected 0 claimed posts while target is scheduled, got %d", len(claimed))
	}

	// Make target due and claim it -> transitions target to publishing.
	if _, err := store.db.ExecContext(ctx, `UPDATE posts SET scheduled_at = ? WHERE id = ?`, past.Format(time.RFC3339Nano), targetID); err != nil {
		t.Fatalf("make target due: %v", err)
	}
	claimed, err = store.ClaimDuePosts(ctx, 10)
	if err != nil {
		t.Fatalf("claim target: %v", err)
	}
	if len(claimed) != 1 || claimed[0].ID != targetID {
		t.Fatalf("expected only target %s to be claimed, got %+v", targetID, claimed)
	}

	// While target is publishing, dependent must still be held.
	claimed, err = store.ClaimDuePosts(ctx, 10)
	if err != nil {
		t.Fatalf("claim while target publishing: %v", err)
	}
	if len(claimed) != 0 {
		t.Fatalf("expected 0 claimed posts while target is publishing, got %d", len(claimed))
	}

	// Once target is published with external_id, due dependent is released, while future dependent remains held.
	if err := store.MarkPublished(ctx, targetID, "tw_target_1", "https://x.com/a/status/tw_target_1"); err != nil {
		t.Fatalf("mark target published: %v", err)
	}
	claimed, err = store.ClaimDuePosts(ctx, 10)
	if err != nil {
		t.Fatalf("claim after target published: %v", err)
	}
	if len(claimed) != 1 || claimed[0].ID != replyDueNow.Post.ID {
		t.Fatalf("expected replyDueNow %s to be claimed, got %+v", replyDueNow.Post.ID, claimed)
	}
	quoteGot, err := store.GetPost(ctx, quoteDueLater.Post.ID)
	if err != nil {
		t.Fatalf("get quoteDueLater: %v", err)
	}
	if quoteGot.Status != domain.PostStatusScheduled {
		t.Fatalf("expected future quote to remain scheduled, got %s", quoteGot.Status)
	}

	// Safety net: if a due post points to a draft target, ClaimDuePosts must release it so worker can fail it instead of hanging.
	draftTarget, err := store.CreatePost(ctx, CreatePostParams{
		Post: domain.Post{
			AccountID:   accA.ID,
			Text:        "reverted to draft",
			Status:      domain.PostStatusDraft,
			MaxAttempts: 3,
		},
	})
	if err != nil {
		t.Fatalf("create draft target: %v", err)
	}
	draftTargetID := draftTarget.Post.ID
	orphaned, err := store.CreatePost(ctx, CreatePostParams{
		Post: domain.Post{
			AccountID:     accB.ID,
			Text:          "orphaned by draft",
			Status:        domain.PostStatusScheduled,
			ScheduledAt:   past,
			ReplyToPostID: &draftTargetID,
			MaxAttempts:   3,
		},
	})
	if err != nil {
		t.Fatalf("create orphaned post: %v", err)
	}
	claimed, err = store.ClaimDuePosts(ctx, 10)
	if err != nil {
		t.Fatalf("claim safety net: %v", err)
	}
	if len(claimed) != 1 || claimed[0].ID != orphaned.Post.ID {
		t.Fatalf("expected orphaned post %s to be claimed by safety net, got %+v", orphaned.Post.ID, claimed)
	}
}

func TestCancelPostCascadesToCrossPostDependentsAndDraftStaysDraft(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "cancel-cascade.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	accA := createTestAccount(t, store, domain.PlatformX)
	accB := createTestAccount(t, store, domain.PlatformX)
	accC := createTestAccount(t, store, domain.PlatformX)
	later := time.Now().UTC().Add(30 * time.Minute)

	target, err := store.CreatePost(ctx, CreatePostParams{
		Post: domain.Post{AccountID: accA.ID, Text: "root target", Status: domain.PostStatusScheduled, ScheduledAt: later, MaxAttempts: 3},
	})
	if err != nil {
		t.Fatalf("create target: %v", err)
	}
	targetID := target.Post.ID

	// Scheduled 2-segment cross-post reply on target
	dep1, err := store.CreatePost(ctx, CreatePostParams{
		Post: domain.Post{
			AccountID:      accB.ID,
			Text:           "dep1",
			Status:         domain.PostStatusScheduled,
			ScheduledAt:    later.Add(5 * time.Minute),
			ThreadGroupID:  "thd_dep",
			ThreadPosition: 1,
			ReplyToPostID:  &targetID,
			MaxAttempts:    3,
		},
	})
	if err != nil {
		t.Fatalf("create dep1: %v", err)
	}
	dep1ID := dep1.Post.ID
	dep2, err := store.CreatePost(ctx, CreatePostParams{
		Post: domain.Post{
			AccountID:      accB.ID,
			Text:           "dep2",
			Status:         domain.PostStatusScheduled,
			ScheduledAt:    later.Add(5 * time.Minute),
			ThreadGroupID:  "thd_dep",
			ThreadPosition: 2,
			ParentPostID:   &dep1ID,
			RootPostID:     &dep1ID,
			MaxAttempts:    3,
		},
	})
	if err != nil {
		t.Fatalf("create dep2: %v", err)
	}

	// Transitive cross-post quote of dep1
	transitive, err := store.CreatePost(ctx, CreatePostParams{
		Post: domain.Post{
			AccountID:   accC.ID,
			Text:        "transitive quote",
			Status:      domain.PostStatusScheduled,
			ScheduledAt: later.Add(10 * time.Minute),
			QuotePostID: &dep1ID,
			MaxAttempts: 3,
		},
	})
	if err != nil {
		t.Fatalf("create transitive: %v", err)
	}

	// Draft dependent should NOT fail when target cancels
	draftDep, err := store.CreatePost(ctx, CreatePostParams{
		Post: domain.Post{
			AccountID:     accC.ID,
			Text:          "draft dep",
			Status:        domain.PostStatusDraft,
			ReplyToPostID: &targetID,
			MaxAttempts:   3,
		},
	})
	if err != nil {
		t.Fatalf("create draftDep: %v", err)
	}

	if err := store.CancelPost(ctx, targetID); err != nil {
		t.Fatalf("cancel target: %v", err)
	}

	for _, id := range []string{dep1ID, dep2.Post.ID, transitive.Post.ID} {
		got, err := store.GetPost(ctx, id)
		if err != nil {
			t.Fatalf("get post %s: %v", id, err)
		}
		if got.Status != domain.PostStatusFailed {
			t.Fatalf("expected post %s status failed, got %s", id, got.Status)
		}
		if got.Error == nil || !strings.Contains(strings.ToLower(*got.Error), "blocked because target post") {
			t.Fatalf("expected dependency error on %s, got %+v", id, got.Error)
		}
	}

	draftGot, err := store.GetPost(ctx, draftDep.Post.ID)
	if err != nil {
		t.Fatalf("get draftDep: %v", err)
	}
	if draftGot.Status != domain.PostStatusDraft {
		t.Fatalf("expected draftDep to remain draft, got %s", draftGot.Status)
	}

	dlqs, err := store.ListDeadLetters(ctx, 20)
	if err != nil {
		t.Fatalf("list dead letters: %v", err)
	}
	if len(dlqs) != 3 {
		t.Fatalf("expected 3 dead letters (dep1, dep2, transitive), got %d", len(dlqs))
	}
	reasonsByPost := map[string]string{}
	for _, d := range dlqs {
		reasonsByPost[d.PostID] = d.Reason
	}
	if reasonsByPost[dep1ID] != "target_dependency_canceled" {
		t.Fatalf("expected dep1 reason target_dependency_canceled, got %q", reasonsByPost[dep1ID])
	}
	if reasonsByPost[dep2.Post.ID] != "target_dependency_canceled" {
		t.Fatalf("expected dep2 reason target_dependency_canceled, got %q", reasonsByPost[dep2.Post.ID])
	}
	if reasonsByPost[transitive.Post.ID] != "target_dependency_failed" {
		t.Fatalf("expected transitive reason target_dependency_failed, got %q", reasonsByPost[transitive.Post.ID])
	}
}

func TestDeletePostEditableAndShrinkThreadAndDLQDeleteCascade(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "delete-cascade.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	accA := createTestAccount(t, store, domain.PlatformX)
	accB := createTestAccount(t, store, domain.PlatformX)
	later := time.Now().UTC().Add(30 * time.Minute)

	// 1. DeletePostEditable fails dependent instead of deleting it.
	targetDel, err := store.CreatePost(ctx, CreatePostParams{
		Post: domain.Post{AccountID: accA.ID, Text: "target to delete", Status: domain.PostStatusScheduled, ScheduledAt: later, MaxAttempts: 3},
	})
	if err != nil {
		t.Fatalf("create targetDel: %v", err)
	}
	targetDelID := targetDel.Post.ID
	depDel, err := store.CreatePost(ctx, CreatePostParams{
		Post: domain.Post{AccountID: accB.ID, Text: "dep on deleted", Status: domain.PostStatusScheduled, ScheduledAt: later.Add(5 * time.Minute), QuotePostID: &targetDelID, MaxAttempts: 3},
	})
	if err != nil {
		t.Fatalf("create depDel: %v", err)
	}
	if err := store.DeletePostEditable(ctx, targetDelID); err != nil {
		t.Fatalf("delete targetDel: %v", err)
	}
	if _, err := store.GetPost(ctx, targetDelID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected targetDel to be deleted, err=%v", err)
	}
	depDelGot, err := store.GetPost(ctx, depDel.Post.ID)
	if err != nil {
		t.Fatalf("expected depDel to still exist, got err=%v", err)
	}
	if depDelGot.Status != domain.PostStatusFailed || depDelGot.Error == nil || !strings.Contains(*depDelGot.Error, "was deleted") {
		t.Fatalf("expected depDel failed with deleted reason, got status=%s err=%+v", depDelGot.Status, depDelGot.Error)
	}

	// 2. Shrinking a thread fails dependents pointing to the removed tail segment.
	seg1, err := store.CreatePost(ctx, CreatePostParams{
		Post: domain.Post{AccountID: accA.ID, Text: "seg1", Status: domain.PostStatusScheduled, ScheduledAt: later, ThreadGroupID: "thd_shrink", ThreadPosition: 1, MaxAttempts: 3},
	})
	if err != nil {
		t.Fatalf("create seg1: %v", err)
	}
	seg1ID := seg1.Post.ID
	seg2, err := store.CreatePost(ctx, CreatePostParams{
		Post: domain.Post{AccountID: accA.ID, Text: "seg2", Status: domain.PostStatusScheduled, ScheduledAt: later, ThreadGroupID: "thd_shrink", ThreadPosition: 2, ParentPostID: &seg1ID, RootPostID: &seg1ID, MaxAttempts: 3},
	})
	if err != nil {
		t.Fatalf("create seg2: %v", err)
	}
	seg2ID := seg2.Post.ID
	depSeg2, err := store.CreatePost(ctx, CreatePostParams{
		Post: domain.Post{AccountID: accB.ID, Text: "dep on seg2", Status: domain.PostStatusScheduled, ScheduledAt: later.Add(5 * time.Minute), ReplyToPostID: &seg2ID, MaxAttempts: 3},
	})
	if err != nil {
		t.Fatalf("create depSeg2: %v", err)
	}
	if err := store.UpdateThreadEditable(ctx, seg1ID, []ThreadStepUpdate{{Text: "seg1 only", ScheduledAt: later}}); err != nil {
		t.Fatalf("shrink thread: %v", err)
	}
	depSeg2Got, err := store.GetPost(ctx, depSeg2.Post.ID)
	if err != nil {
		t.Fatalf("get depSeg2: %v", err)
	}
	if depSeg2Got.Status != domain.PostStatusFailed {
		t.Fatalf("expected depSeg2 failed after seg2 removed, got %s", depSeg2Got.Status)
	}

	// 3. DeleteDeadLetter cascades to scheduled dependents if any exist.
	failedTarget, err := store.CreatePost(ctx, CreatePostParams{
		Post: domain.Post{AccountID: accA.ID, Text: "failed target", Status: domain.PostStatusScheduled, ScheduledAt: time.Now().UTC().Add(-1 * time.Minute), MaxAttempts: 1},
	})
	if err != nil {
		t.Fatalf("create failedTarget: %v", err)
	}
	if err := store.RecordPublishFailure(ctx, failedTarget.Post.ID, errors.New("boom"), time.Second); err != nil {
		t.Fatalf("record failure: %v", err)
	}
	failedTargetID := failedTarget.Post.ID
	lateDep, err := store.CreatePost(ctx, CreatePostParams{
		Post: domain.Post{AccountID: accB.ID, Text: "scheduled dep", Status: domain.PostStatusScheduled, ScheduledAt: later, ReplyToPostID: &failedTargetID, MaxAttempts: 3},
	})
	if err != nil {
		t.Fatalf("create lateDep: %v", err)
	}
	var dlqID string
	if err := store.db.QueryRowContext(ctx, `SELECT id FROM dead_letters WHERE post_id = ?`, failedTargetID).Scan(&dlqID); err != nil {
		t.Fatalf("lookup dlq: %v", err)
	}
	if err := store.DeleteDeadLetter(ctx, dlqID); err != nil {
		t.Fatalf("delete dead letter: %v", err)
	}
	lateDepGot, err := store.GetPost(ctx, lateDep.Post.ID)
	if err != nil {
		t.Fatalf("get lateDep: %v", err)
	}
	if lateDepGot.Status != domain.PostStatusFailed || lateDepGot.Error == nil || !strings.Contains(*lateDepGot.Error, "was deleted") {
		t.Fatalf("expected lateDep failed with deleted reason, got status=%s err=%+v", lateDepGot.Status, lateDepGot.Error)
	}
}

func TestRecordPublishFailureAndStaleRecoveryCascadeToCrossPostDependents(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "failure-cascade.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	accA := createTestAccount(t, store, domain.PlatformX)
	accB := createTestAccount(t, store, domain.PlatformX)
	past := time.Now().UTC().Add(-2 * time.Minute)
	later := time.Now().UTC().Add(30 * time.Minute)

	// Case A: Thread root fails permanently; child fails via thread_dependency_failed; cross-post dependent on child fails via target_dependency_failed.
	root, err := store.CreatePost(ctx, CreatePostParams{
		Post: domain.Post{AccountID: accA.ID, Text: "root", Status: domain.PostStatusScheduled, ScheduledAt: past, ThreadGroupID: "thd_root", ThreadPosition: 1, MaxAttempts: 1},
	})
	if err != nil {
		t.Fatalf("create root: %v", err)
	}
	rootID := root.Post.ID
	child, err := store.CreatePost(ctx, CreatePostParams{
		Post: domain.Post{AccountID: accA.ID, Text: "child", Status: domain.PostStatusScheduled, ScheduledAt: past, ThreadGroupID: "thd_root", ThreadPosition: 2, ParentPostID: &rootID, RootPostID: &rootID, MaxAttempts: 1},
	})
	if err != nil {
		t.Fatalf("create child: %v", err)
	}
	childID := child.Post.ID
	crossDep, err := store.CreatePost(ctx, CreatePostParams{
		Post: domain.Post{AccountID: accB.ID, Text: "quote child", Status: domain.PostStatusScheduled, ScheduledAt: later, QuotePostID: &childID, MaxAttempts: 3},
	})
	if err != nil {
		t.Fatalf("create crossDep: %v", err)
	}

	if err := store.RecordPublishFailure(ctx, rootID, errors.New("upstream 500"), time.Second); err != nil {
		t.Fatalf("record failure: %v", err)
	}
	crossDepGot, err := store.GetPost(ctx, crossDep.Post.ID)
	if err != nil {
		t.Fatalf("get crossDep: %v", err)
	}
	if crossDepGot.Status != domain.PostStatusFailed || crossDepGot.Error == nil || !strings.Contains(*crossDepGot.Error, "upstream 500") {
		t.Fatalf("expected crossDep failed with upstream cause, got status=%s err=%+v", crossDepGot.Status, crossDepGot.Error)
	}

	// Case B: Stale publishing post recovered -> cross-post dependent fails cleanly.
	stale, err := store.CreatePost(ctx, CreatePostParams{
		Post: domain.Post{AccountID: accA.ID, Text: "stale", Status: domain.PostStatusScheduled, ScheduledAt: past, MaxAttempts: 3},
	})
	if err != nil {
		t.Fatalf("create stale: %v", err)
	}
	staleID := stale.Post.ID
	claimed, err := store.ClaimDuePosts(ctx, 10)
	if err != nil {
		t.Fatalf("claim stale: %v", err)
	}
	if len(claimed) != 1 || claimed[0].ID != staleID {
		t.Fatalf("expected stale %s claimed, got %+v", staleID, claimed)
	}
	staleDep, err := store.CreatePost(ctx, CreatePostParams{
		Post: domain.Post{AccountID: accB.ID, Text: "reply to stale", Status: domain.PostStatusScheduled, ScheduledAt: later, ReplyToPostID: &staleID, MaxAttempts: 3},
	})
	if err != nil {
		t.Fatalf("create staleDep: %v", err)
	}
	old := time.Now().UTC().Add(-1 * time.Hour).Format(time.RFC3339Nano)
	if _, err := store.db.ExecContext(ctx, `UPDATE posts SET updated_at = ? WHERE id = ?`, old, staleID); err != nil {
		t.Fatalf("backdate stale updated_at: %v", err)
	}
	recovered, err := store.RecoverStalePublishingPosts(ctx, 10*time.Minute)
	if err != nil {
		t.Fatalf("recover stale: %v", err)
	}
	if recovered != 1 {
		t.Fatalf("expected 1 recovered, got %d", recovered)
	}
	staleDepGot, err := store.GetPost(ctx, staleDep.Post.ID)
	if err != nil {
		t.Fatalf("get staleDep: %v", err)
	}
	if staleDepGot.Status != domain.PostStatusFailed || staleDepGot.Error == nil || !strings.Contains(*staleDepGot.Error, "stale publishing state recovered") {
		t.Fatalf("expected staleDep failed with stale recovery error, got status=%s err=%+v", staleDepGot.Status, staleDepGot.Error)
	}
}

func TestUpdateEditableWithReferencePreservesSwitchesAndClears(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "update-ref.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	acc := createTestAccount(t, store, domain.PlatformX)
	later := time.Now().UTC().Add(30 * time.Minute)

	t1, err := store.CreatePost(ctx, CreatePostParams{Post: domain.Post{AccountID: acc.ID, Text: "t1", Status: domain.PostStatusScheduled, ScheduledAt: later, MaxAttempts: 3}})
	if err != nil {
		t.Fatalf("create t1: %v", err)
	}
	t2, err := store.CreatePost(ctx, CreatePostParams{Post: domain.Post{AccountID: acc.ID, Text: "t2", Status: domain.PostStatusScheduled, ScheduledAt: later, MaxAttempts: 3}})
	if err != nil {
		t.Fatalf("create t2: %v", err)
	}
	t1ID := t1.Post.ID
	t2ID := t2.Post.ID

	dep, err := store.CreatePost(ctx, CreatePostParams{
		Post: domain.Post{AccountID: acc.ID, Text: "dep", Status: domain.PostStatusScheduled, ScheduledAt: later.Add(5 * time.Minute), ReplyToPostID: &t1ID, MaxAttempts: 3},
	})
	if err != nil {
		t.Fatalf("create dep: %v", err)
	}

	// Plain UpdatePostEditable preserves existing reference.
	if err := store.UpdatePostEditable(ctx, dep.Post.ID, "dep edited", later.Add(5*time.Minute), nil, false); err != nil {
		t.Fatalf("plain update: %v", err)
	}
	got, err := store.GetPost(ctx, dep.Post.ID)
	if err != nil {
		t.Fatalf("get post: %v", err)
	}
	if got.ReplyToPostID == nil || *got.ReplyToPostID != t1ID || got.QuotePostID != nil {
		t.Fatalf("expected reply_to_post_id preserved, got reply=%+v quote=%+v", got.ReplyToPostID, got.QuotePostID)
	}

	// Switch reply -> quote.
	if err := store.UpdatePostEditableWithReference(ctx, dep.Post.ID, "dep quoted", later.Add(5*time.Minute), nil, false, PostReferenceUpdate{
		Replace:     true,
		QuotePostID: &t2ID,
	}); err != nil {
		t.Fatalf("switch to quote: %v", err)
	}
	got, err = store.GetPost(ctx, dep.Post.ID)
	if err != nil {
		t.Fatalf("get post: %v", err)
	}
	if got.ReplyToPostID != nil || got.QuotePostID == nil || *got.QuotePostID != t2ID {
		t.Fatalf("expected quote_post_id=%s and nil reply, got reply=%+v quote=%+v", t2ID, got.ReplyToPostID, got.QuotePostID)
	}

	// Thread edit without Replace preserves QuotePostID on root and clears on segment 2.
	if err := store.UpdateThreadEditableWithReference(ctx, dep.Post.ID, []ThreadStepUpdate{
		{Text: "seg1", ScheduledAt: later.Add(5 * time.Minute)},
		{Text: "seg2", ScheduledAt: later.Add(5 * time.Minute)},
	}, PostReferenceUpdate{}); err != nil {
		t.Fatalf("update thread preserving ref: %v", err)
	}
	threadPosts, err := store.ListThreadPosts(ctx, dep.Post.ID)
	if err != nil || len(threadPosts) != 2 {
		t.Fatalf("list thread: len=%d err=%v", len(threadPosts), err)
	}
	if threadPosts[0].QuotePostID == nil || *threadPosts[0].QuotePostID != t2ID {
		t.Fatalf("expected root quote preserved, got %+v", threadPosts[0].QuotePostID)
	}
	if threadPosts[1].QuotePostID != nil || threadPosts[1].ReplyToPostID != nil {
		t.Fatalf("expected segment 2 to have nil cross-post references")
	}

	// Thread edit with Replace: true and nil refs clears reference.
	if err := store.UpdateThreadEditableWithReference(ctx, dep.Post.ID, []ThreadStepUpdate{
		{Text: "seg1 cleared", ScheduledAt: later.Add(5 * time.Minute)},
	}, PostReferenceUpdate{Replace: true}); err != nil {
		t.Fatalf("clear thread ref: %v", err)
	}
	got, err = store.GetPost(ctx, dep.Post.ID)
	if err != nil {
		t.Fatalf("get post: %v", err)
	}
	if got.ReplyToPostID != nil || got.QuotePostID != nil {
		t.Fatalf("expected cleared refs, got reply=%+v quote=%+v", got.ReplyToPostID, got.QuotePostID)
	}
}

func TestListReferenceCandidatesFiltersAndLimits(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "ref-candidates.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	acc := createTestAccount(t, store, domain.PlatformX)
	later := time.Now().UTC().Add(45 * time.Minute)

	sched, err := store.CreatePost(ctx, CreatePostParams{Post: domain.Post{AccountID: acc.ID, Text: "scheduled target", Status: domain.PostStatusScheduled, ScheduledAt: later, MaxAttempts: 3}})
	if err != nil {
		t.Fatalf("create scheduled: %v", err)
	}
	pubing, err := store.CreatePost(ctx, CreatePostParams{Post: domain.Post{AccountID: acc.ID, Text: "publishing target", Status: domain.PostStatusScheduled, ScheduledAt: later.Add(time.Minute), MaxAttempts: 3}})
	if err != nil {
		t.Fatalf("create publishing: %v", err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE posts SET status = ? WHERE id = ?`, domain.PostStatusPublishing, pubing.Post.ID); err != nil {
		t.Fatalf("mark publishing: %v", err)
	}
	pubOK, err := store.CreatePost(ctx, CreatePostParams{Post: domain.Post{AccountID: acc.ID, Text: "published with external id", Status: domain.PostStatusScheduled, ScheduledAt: later, MaxAttempts: 3}})
	if err != nil {
		t.Fatalf("create pubOK: %v", err)
	}
	if err := store.MarkPublished(ctx, pubOK.Post.ID, "ext_ok_1", "https://x.com/a/status/ext_ok_1"); err != nil {
		t.Fatalf("mark pubOK published: %v", err)
	}
	pubNoExt, err := store.CreatePost(ctx, CreatePostParams{Post: domain.Post{AccountID: acc.ID, Text: "published without external id", Status: domain.PostStatusScheduled, ScheduledAt: later, MaxAttempts: 3}})
	if err != nil {
		t.Fatalf("create pubNoExt: %v", err)
	}
	if err := store.MarkPublished(ctx, pubNoExt.Post.ID, "", ""); err != nil {
		t.Fatalf("mark pubNoExt published: %v", err)
	}
	draftPost, err := store.CreatePost(ctx, CreatePostParams{Post: domain.Post{AccountID: acc.ID, Text: "draft target", Status: domain.PostStatusDraft, MaxAttempts: 3}})
	if err != nil {
		t.Fatalf("create draft: %v", err)
	}
	canceledPost, err := store.CreatePost(ctx, CreatePostParams{Post: domain.Post{AccountID: acc.ID, Text: "canceled target", Status: domain.PostStatusScheduled, ScheduledAt: later, MaxAttempts: 3}})
	if err != nil {
		t.Fatalf("create canceled: %v", err)
	}
	if err := store.CancelPost(ctx, canceledPost.Post.ID); err != nil {
		t.Fatalf("cancel post: %v", err)
	}
	failedPost, err := store.CreatePost(ctx, CreatePostParams{Post: domain.Post{AccountID: acc.ID, Text: "failed target", Status: domain.PostStatusScheduled, ScheduledAt: later, MaxAttempts: 1}})
	if err != nil {
		t.Fatalf("create failed: %v", err)
	}
	if err := store.RecordPublishFailure(ctx, failedPost.Post.ID, errors.New("boom"), time.Second); err != nil {
		t.Fatalf("fail post: %v", err)
	}

	got, err := store.ListReferenceCandidates(ctx, 0)
	if err != nil {
		t.Fatalf("ListReferenceCandidates: %v", err)
	}
	gotIDs := make(map[string]bool, len(got))
	for _, post := range got {
		gotIDs[post.ID] = true
	}
	for _, wantID := range []string{sched.Post.ID, pubing.Post.ID, pubOK.Post.ID, draftPost.Post.ID} {
		if !gotIDs[wantID] {
			t.Fatalf("expected candidate %s to be returned, got=%v", wantID, gotIDs)
		}
	}
	for _, skipID := range []string{pubNoExt.Post.ID, canceledPost.Post.ID, failedPost.Post.ID} {
		if gotIDs[skipID] {
			t.Fatalf("did not expect excluded candidate %s to be returned", skipID)
		}
	}

	if got[0].ID != sched.Post.ID || got[1].ID != pubing.Post.ID || got[2].ID != pubOK.Post.ID || got[3].ID != draftPost.Post.ID {
		t.Fatalf("unexpected candidate status order: %+v", []string{got[0].ID, got[1].ID, got[2].ID, got[3].ID})
	}

	limited, err := store.ListReferenceCandidates(ctx, 2)
	if err != nil {
		t.Fatalf("ListReferenceCandidates limited: %v", err)
	}
	if len(limited) != 2 {
		t.Fatalf("expected 2 limited candidates, got %d", len(limited))
	}
}
