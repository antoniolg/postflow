package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/antoniolg/postflow/internal/db"
	"github.com/antoniolg/postflow/internal/domain"
)

func createNamedAccount(t *testing.T, store *db.Store, platform domain.Platform, displayName, externalID string) string {
	t.Helper()
	account, err := store.UpsertAccount(t.Context(), db.UpsertAccountParams{
		Platform:          platform,
		DisplayName:       displayName,
		ExternalAccountID: externalID,
		AuthMethod:        domain.AuthMethodStatic,
		Status:            domain.AccountStatusConnected,
	})
	if err != nil {
		t.Fatalf("create named test account: %v", err)
	}
	return account.ID
}

func getUIHTML(t *testing.T, h http.Handler, path, lang string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if lang != "" {
		req.Header.Set("Accept-Language", lang)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s expected 200, got %d body=%s", path, w.Code, w.Body.String())
	}
	return w.Body.String()
}

func TestUICrossPostVisualizationAcrossViewsAndLocales(t *testing.T) {
	store, h := setupCrossPostAPIServer(t)
	accXA := createNamedAccount(t, store, domain.PlatformX, "@antonioleivag", "x_a")
	accXB := createNamedAccount(t, store, domain.PlatformX, "@devexpert_io", "x_b")
	accLiA := createNamedAccount(t, store, domain.PlatformLinkedIn, "Antonio Leiva", "li_a")
	accLiB := createNamedAccount(t, store, domain.PlatformLinkedIn, "DevExpert", "li_b")

	ctx := t.Context()
	now := time.Now().UTC().Round(time.Second)
	scheduledAt := now.Add(2 * time.Hour)
	monthParam := scheduledAt.Format("2006-01")
	dayParam := scheduledAt.Format("2006-01-02")

	targetX, err := store.CreatePost(ctx, db.CreatePostParams{
		Post: domain.Post{
			AccountID:   accXA,
			Text:        "Lanzamos nuevo taller de arquitectura IA hoy",
			Status:      domain.PostStatusScheduled,
			ScheduledAt: scheduledAt,
			MaxAttempts: 3,
		},
	})
	if err != nil {
		t.Fatalf("create targetX: %v", err)
	}
	targetXID := targetX.Post.ID

	pubTargetX, err := store.CreatePost(ctx, db.CreatePostParams{
		Post: domain.Post{
			AccountID:   accXA,
			Text:        "Post publicado con enlace externo",
			Status:      domain.PostStatusScheduled,
			ScheduledAt: scheduledAt.Add(-30 * time.Minute),
			MaxAttempts: 3,
		},
	})
	if err != nil {
		t.Fatalf("create pubTargetX: %v", err)
	}
	if err := store.MarkPublished(ctx, pubTargetX.Post.ID, "tw_pub_1", "https://x.com/antonioleivag/status/tw_pub_1"); err != nil {
		t.Fatalf("mark pubTargetX published: %v", err)
	}
	pubTargetXID := pubTargetX.Post.ID

	// Scheduled cross-account reply + multi-segment quote on X.
	if _, err := store.CreatePost(ctx, db.CreatePostParams{
		Post: domain.Post{
			AccountID:     accXB,
			Text:          "Aquí tienes la gráfica de latencias",
			Status:        domain.PostStatusScheduled,
			ScheduledAt:   scheduledAt.Add(20 * time.Minute),
			ReplyToPostID: &targetXID,
			MaxAttempts:   3,
		},
	}); err != nil {
		t.Fatalf("create scheduled reply: %v", err)
	}
	quoteRoot, err := store.CreatePost(ctx, db.CreatePostParams{
		Post: domain.Post{
			AccountID:   accXB,
			Text:        "Mi resumen de este post publicado",
			Status:      domain.PostStatusScheduled,
			ScheduledAt: scheduledAt.Add(30 * time.Minute),
			QuotePostID: &pubTargetXID,
			MaxAttempts: 3,
		},
	})
	if err != nil {
		t.Fatalf("create scheduled quote: %v", err)
	}

	// LinkedIn cross-account draft-to-draft reply.
	liDraftTarget, err := store.CreatePost(ctx, db.CreatePostParams{
		Post: domain.Post{
			AccountID:   accLiA,
			Text:        "Borrador inicial en LinkedIn",
			Status:      domain.PostStatusDraft,
			MaxAttempts: 3,
		},
	})
	if err != nil {
		t.Fatalf("create liDraftTarget: %v", err)
	}
	liDraftTargetID := liDraftTarget.Post.ID
	if _, err := store.CreatePost(ctx, db.CreatePostParams{
		Post: domain.Post{
			AccountID:     accLiB,
			Text:          "Primer comentario borrador desde DevExpert",
			Status:        domain.PostStatusDraft,
			ReplyToPostID: &liDraftTargetID,
			MaxAttempts:   3,
		},
	}); err != nil {
		t.Fatalf("create draft reply: %v", err)
	}

	// Failed cross-account reply whose target was later deleted.
	deletedTarget, err := store.CreatePost(ctx, db.CreatePostParams{
		Post: domain.Post{
			AccountID:   accXA,
			Text:        "Target que será borrado",
			Status:      domain.PostStatusScheduled,
			ScheduledAt: scheduledAt.Add(10 * time.Minute),
			MaxAttempts: 3,
		},
	})
	if err != nil {
		t.Fatalf("create deletedTarget: %v", err)
	}
	deletedTargetID := deletedTarget.Post.ID
	if _, err := store.CreatePost(ctx, db.CreatePostParams{
		Post: domain.Post{
			AccountID:     accXB,
			Text:          "Reply fallido por borrado del origen",
			Status:        domain.PostStatusScheduled,
			ScheduledAt:   scheduledAt.Add(40 * time.Minute),
			ReplyToPostID: &deletedTargetID,
			MaxAttempts:   3,
		},
	}); err != nil {
		t.Fatalf("create dependent of deleted target: %v", err)
	}
	if err := store.DeletePostEditable(ctx, deletedTargetID); err != nil {
		t.Fatalf("delete deletedTarget: %v", err)
	}

	// Calendar + Day Detail (ES).
	calES := getUIHTML(t, h, "/?view=calendar&month="+monthParam+"&day="+dayParam, "es")
	for _, want := range []string{
		"event-ref event-ref-reply",
		"event-ref event-ref-quote",
		"publication-account-chip",
		"publication-ref-chip publication-ref-chip-reply",
		"publication-ref-chip publication-ref-chip-quote",
		"publication-ref-box publication-ref-box-reply",
		"publication-ref-box publication-ref-box-quote",
		"Respondiendo a @antonioleivag",
		"Citando a @antonioleivag",
		"https://x.com/antonioleivag/status/tw_pub_1",
		"La publicación referenciada ya no existe.",
		quoteRoot.Post.Text,
	} {
		if !strings.Contains(calES, want) {
			t.Fatalf("calendar ES view missing %q", want)
		}
	}

	// Calendar + Publications + Drafts + Failed (EN).
	pubEN := getUIHTML(t, h, "/?view=publications", "en")
	for _, want := range []string{
		"@devexpert_io",
		"Replying to @antonioleivag",
		"Quoting @antonioleivag",
		"Lanzamos nuevo taller de arquitectura IA hoy",
	} {
		if !strings.Contains(pubEN, want) {
			t.Fatalf("publications EN view missing %q", want)
		}
	}

	draftsEN := getUIHTML(t, h, "/?view=drafts", "en")
	for _, want := range []string{
		"DevExpert",
		"Replying to Antonio Leiva",
		"Borrador inicial en LinkedIn",
	} {
		if !strings.Contains(draftsEN, want) {
			t.Fatalf("drafts EN view missing %q", want)
		}
	}

	failedES := getUIHTML(t, h, "/?view=failed", "es")
	for _, want := range []string{
		"Respondiendo a publicación",
		"La publicación referenciada ya no existe.",
		"Reply fallido por borrado del origen",
	} {
		if !strings.Contains(failedES, want) {
			t.Fatalf("failed ES view missing %q", want)
		}
	}
}

func TestUICrossPostComposerCreateEditClearAndErrorRedirect(t *testing.T) {
	store, h := setupCrossPostAPIServer(t)
	accXA := createNamedAccount(t, store, domain.PlatformX, "@antonioleivag", "x_a")
	accXB := createNamedAccount(t, store, domain.PlatformX, "@devexpert_io", "x_b")

	ctx := t.Context()
	later := time.Now().UTC().Add(3 * time.Hour).Round(time.Second)

	targetSched, err := store.CreatePost(ctx, db.CreatePostParams{
		Post: domain.Post{
			AccountID:   accXA,
			Text:        "Hilo base programado desde Antonio",
			Status:      domain.PostStatusScheduled,
			ScheduledAt: later,
			MaxAttempts: 3,
		},
	})
	if err != nil {
		t.Fatalf("create targetSched: %v", err)
	}
	targetDraft, err := store.CreatePost(ctx, db.CreatePostParams{
		Post: domain.Post{
			AccountID:   accXA,
			Text:        "Borrador no programado",
			Status:      domain.PostStatusDraft,
			MaxAttempts: 3,
		},
	})
	if err != nil {
		t.Fatalf("create targetDraft: %v", err)
	}
	targetSchedID := targetSched.Post.ID

	// 1. Create view exposes named duplicate-platform chips, reference controls, and candidates.
	createHTML := getUIHTML(t, h, "/?view=create&quote_post_id="+url.QueryEscape(targetSchedID), "es")
	for _, want := range []string{
		"network-chip-named",
		"@antonioleivag",
		"@devexpert_io",
		`id="create-reference-field"`,
		`name="reply_to_post_id"`,
		`name="quote_post_id" value="` + targetSchedID + `"`,
		"preview-ref-quote",
		"Citando a @antonioleivag",
	} {
		if !strings.Contains(createHTML, want) {
			t.Fatalf("create HTML missing %q", want)
		}
	}

	// 2. Submitting form create referencing a draft target as scheduled redirects with 303 preserving reply_to_post_id.
	badForm := url.Values{}
	badForm.Set("account_id", accXB)
	badForm.Add("account_ids", accXB)
	badForm.Set("text", "Reply programado hacia borrador")
	badForm.Set("intent", "schedule")
	badForm.Set("scheduled_at_local", later.Add(20*time.Minute).Format("2006-01-02T15:04"))
	badForm.Set("reply_to_post_id", targetDraft.Post.ID)
	badReq := httptest.NewRequest(http.MethodPost, "/posts", bytes.NewBufferString(badForm.Encode()))
	badReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	badW := httptest.NewRecorder()
	h.ServeHTTP(badW, badReq)
	if badW.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 redirect on invalid cross-post form create, got %d", badW.Code)
	}
	loc := badW.Header().Get("Location")
	if !strings.Contains(loc, "reply_to_post_id="+targetDraft.Post.ID) || !strings.Contains(loc, "error=") {
		t.Fatalf("expected error redirect to preserve reply_to_post_id, got %q", loc)
	}

	// 3. Valid form create with reply_to_post_id persists and renders on edit view excluding itself from candidates.
	goodForm := url.Values{}
	goodForm.Set("account_id", accXB)
	goodForm.Add("account_ids", accXB)
	goodForm.Set("text", "Reply UI valido con referencia")
	goodForm.Set("intent", "schedule")
	goodForm.Set("scheduled_at_local", later.Add(25*time.Minute).Format("2006-01-02T15:04"))
	goodForm.Set("reply_to_post_id", targetSchedID)
	goodReq := httptest.NewRequest(http.MethodPost, "/posts", bytes.NewBufferString(goodForm.Encode()))
	goodReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	goodW := httptest.NewRecorder()
	h.ServeHTTP(goodW, goodReq)
	if goodW.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 redirect on valid cross-post form create, got %d location=%q", goodW.Code, goodW.Header().Get("Location"))
	}

	scheduled, err := store.ListSchedule(ctx, later.Add(-time.Hour), later.Add(2*time.Hour))
	if err != nil {
		t.Fatalf("list schedule: %v", err)
	}
	var createdReply domain.Post
	for _, p := range scheduled {
		if p.AccountID == accXB && p.ReplyToPostID != nil && *p.ReplyToPostID == targetSchedID {
			createdReply = p
			break
		}
	}
	if createdReply.ID == "" {
		t.Fatalf("expected form-created cross-account reply to be saved, got %+v", scheduled)
	}

	editHTML := getUIHTML(t, h, "/?view=create&edit_id="+url.QueryEscape(createdReply.ID), "en")
	for _, want := range []string{
		`data-had-reference="1"`,
		`id="create-reply-to-post-id" name="reply_to_post_id" value="` + targetSchedID + `"`,
		"preview-ref-reply",
		"Replying to @antonioleivag",
	} {
		if !strings.Contains(editHTML, want) {
			t.Fatalf("edit HTML missing %q", want)
		}
	}
	if strings.Contains(editHTML, `"id":"`+createdReply.ID+`"`) {
		t.Fatalf("expected edited post %s to be excluded from CreateReferenceCandidates", createdReply.ID)
	}

	// 4. Form edit with clear_reference=true detaches reference.
	clearForm := url.Values{}
	clearForm.Set("text", "Ya independiente")
	clearForm.Set("intent", "schedule")
	clearForm.Set("scheduled_at_local", later.Add(25*time.Minute).Format("2006-01-02T15:04"))
	clearForm.Set("clear_reference", "true")
	clearReq := httptest.NewRequest(http.MethodPost, "/posts/"+createdReply.ID+"/edit", bytes.NewBufferString(clearForm.Encode()))
	clearReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	clearW := httptest.NewRecorder()
	h.ServeHTTP(clearW, clearReq)
	if clearW.Code != http.StatusSeeOther || !strings.Contains(clearW.Header().Get("Location"), "success=") {
		t.Fatalf("expected 303 success redirect clearing reference, got %d loc=%q", clearW.Code, clearW.Header().Get("Location"))
	}
	afterClear, err := store.GetPost(ctx, createdReply.ID)
	if err != nil {
		t.Fatalf("get post after clear: %v", err)
	}
	if afterClear.ReplyToPostID != nil || afterClear.QuotePostID != nil {
		t.Fatalf("expected reference cleared via form edit, got reply=%+v quote=%+v", afterClear.ReplyToPostID, afterClear.QuotePostID)
	}
}
