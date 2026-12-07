package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/antoniolg/postflow/internal/db"
	"github.com/antoniolg/postflow/internal/domain"
	"github.com/antoniolg/postflow/internal/postflow"
)

func setupCrossPostAPIServer(t *testing.T) (*db.Store, http.Handler) {
	t.Helper()
	tempDir := t.TempDir()
	store, err := db.Open(filepath.Join(tempDir, "api-cross.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	srv := Server{
		Store:             store,
		DataDir:           tempDir,
		DefaultMaxRetries: 3,
		Registry: postflow.NewProviderRegistry(
			postflow.NewXProvider(postflow.XConfig{}),
			postflow.NewLinkedInProvider(postflow.LinkedInProviderConfig{}),
			postflow.NewFacebookProvider(postflow.MetaProviderConfig{}),
			postflow.NewInstagramProvider(postflow.MetaProviderConfig{}),
		),
	}
	return store, srv.Handler()
}

func doJSONReq(t *testing.T, h http.Handler, method, path string, body any) (int, []byte) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode request: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w.Code, w.Body.Bytes()
}

func TestAPICrossPostCreateValidateEditScheduleAndList(t *testing.T) {
	store, h := setupCrossPostAPIServer(t)
	accXA := createConnectedAccountForPlatform(t, store, domain.PlatformX, "antonioleivag")
	accXB := createConnectedAccountForPlatform(t, store, domain.PlatformX, "devexpert_io")
	accLiA := createConnectedAccountForPlatform(t, store, domain.PlatformLinkedIn, "li_a")
	accLiB := createConnectedAccountForPlatform(t, store, domain.PlatformLinkedIn, "li_b")

	media := createMCPTestMedia(t, store, "chart.png")
	later := time.Now().UTC().Add(2 * time.Hour).Round(time.Second)

	// Target X post.
	code, raw := doJSONReq(t, h, http.MethodPost, "/posts", map[string]any{
		"account_id":   accXA.ID,
		"text":         "Account A launch",
		"scheduled_at": later.Format(time.RFC3339),
	})
	if code != http.StatusCreated {
		t.Fatalf("create X target status=%d body=%s", code, string(raw))
	}
	var targetPost domain.Post
	if err := json.Unmarshal(raw, &targetPost); err != nil {
		t.Fatalf("decode X target: %v", err)
	}

	// Validate cross-account reply scheduled earlier than target -> valid with warning.
	code, raw = doJSONReq(t, h, http.MethodPost, "/posts/validate", map[string]any{
		"account_id":       accXB.ID,
		"text":             "chart reply",
		"media_ids":        []string{media.ID},
		"scheduled_at":     later.Add(-15 * time.Minute).Format(time.RFC3339),
		"reply_to_post_id": targetPost.ID,
	})
	if code != http.StatusOK {
		t.Fatalf("validate reply status=%d body=%s", code, string(raw))
	}
	var valResp validatePostResponse
	if err := json.Unmarshal(raw, &valResp); err != nil {
		t.Fatalf("decode validate resp: %v", err)
	}
	if !valResp.Valid || valResp.Normalized.ReplyToPostID != targetPost.ID {
		t.Fatalf("unexpected validate response: %+v", valResp)
	}

	// Create cross-account X reply via HTTP JSON.
	code, raw = doJSONReq(t, h, http.MethodPost, "/posts", map[string]any{
		"account_id":       accXB.ID,
		"text":             "Account B reply with chart",
		"media_ids":        []string{media.ID},
		"scheduled_at":     later.Add(20 * time.Minute).Format(time.RFC3339),
		"reply_to_post_id": targetPost.ID,
	})
	if code != http.StatusCreated {
		t.Fatalf("create X reply status=%d body=%s", code, string(raw))
	}
	var replyPost domain.Post
	if err := json.Unmarshal(raw, &replyPost); err != nil {
		t.Fatalf("decode X reply: %v", err)
	}
	if replyPost.ReplyToPostID == nil || *replyPost.ReplyToPostID != targetPost.ID {
		t.Fatalf("expected reply_to_post_id=%s, got %+v", targetPost.ID, replyPost.ReplyToPostID)
	}
	if replyPost.ThreadGroupID == targetPost.ThreadGroupID || (replyPost.RootPostID != nil && *replyPost.RootPostID == targetPost.ID) {
		t.Fatalf("expected thread isolation, got reply=%+v target=%+v", replyPost, targetPost)
	}

	// Create draft quote via form submission.
	form := url.Values{}
	form.Set("account_id", accXB.ID)
	form.Set("text", "form quote draft")
	form.Set("intent", "draft")
	form.Set("quote_post_id", targetPost.ID)
	formReq := httptest.NewRequest(http.MethodPost, "/posts", strings.NewReader(form.Encode()))
	formReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	formW := httptest.NewRecorder()
	h.ServeHTTP(formW, formReq)
	if formW.Code != http.StatusSeeOther {
		t.Fatalf("form create status=%d body=%s", formW.Code, formW.Body.String())
	}

	// Verify draft appears in /drafts with quote_post_id.
	code, raw = doJSONReq(t, h, http.MethodGet, "/drafts", nil)
	if code != http.StatusOK {
		t.Fatalf("get drafts status=%d body=%s", code, string(raw))
	}
	var draftsResp struct {
		Drafts []domain.Post `json:"drafts"`
	}
	if err := json.Unmarshal(raw, &draftsResp); err != nil {
		t.Fatalf("decode drafts: %v", err)
	}
	if len(draftsResp.Drafts) != 1 || draftsResp.Drafts[0].QuotePostID == nil || *draftsResp.Drafts[0].QuotePostID != targetPost.ID {
		t.Fatalf("expected quote draft in /drafts, got %+v", draftsResp.Drafts)
	}
	draftQuoteID := draftsResp.Drafts[0].ID

	// Edit draft to switch quote -> reply, preserve on plain edit, clear via clear_reference.
	code, raw = doJSONReq(t, h, http.MethodPost, "/posts/"+draftQuoteID+"/edit", map[string]any{
		"text":             "switched to reply",
		"reply_to_post_id": targetPost.ID,
	})
	if code != http.StatusOK {
		t.Fatalf("edit switch to reply status=%d body=%s", code, string(raw))
	}
	editedGot, err := store.GetPost(t.Context(), draftQuoteID)
	if err != nil || editedGot.ReplyToPostID == nil || *editedGot.ReplyToPostID != targetPost.ID || editedGot.QuotePostID != nil {
		t.Fatalf("expected switched ref, got post=%+v err=%v", editedGot, err)
	}

	// Cycle edit rejected with 400.
	code, raw = doJSONReq(t, h, http.MethodPost, "/posts/"+targetPost.ID+"/edit", map[string]any{
		"text":          "cycle",
		"quote_post_id": replyPost.ID,
	})
	if code != http.StatusBadRequest {
		t.Fatalf("expected 400 on cycle edit, got %d body=%s", code, string(raw))
	}

	// Clear reference and schedule draft.
	code, raw = doJSONReq(t, h, http.MethodPost, "/posts/"+draftQuoteID+"/edit", map[string]any{
		"text":            "cleared ref",
		"clear_reference": true,
	})
	if code != http.StatusOK {
		t.Fatalf("edit clear ref status=%d body=%s", code, string(raw))
	}
	code, raw = doJSONReq(t, h, http.MethodPost, "/posts/"+draftQuoteID+"/schedule", map[string]any{
		"scheduled_at": later.Add(30 * time.Minute).Format(time.RFC3339),
	})
	if code != http.StatusOK {
		t.Fatalf("schedule cleared draft status=%d body=%s", code, string(raw))
	}

	// Reject quote on LinkedIn.
	code, raw = doJSONReq(t, h, http.MethodPost, "/posts", map[string]any{
		"account_id":   accLiA.ID,
		"text":         "li target",
		"scheduled_at": later.Format(time.RFC3339),
	})
	if code != http.StatusCreated {
		t.Fatalf("create li target status=%d body=%s", code, string(raw))
	}
	var liTarget domain.Post
	_ = json.Unmarshal(raw, &liTarget)
	code, raw = doJSONReq(t, h, http.MethodPost, "/posts", map[string]any{
		"account_id":    accLiB.ID,
		"text":          "li quote fail",
		"scheduled_at":  later.Add(10 * time.Minute).Format(time.RFC3339),
		"quote_post_id": liTarget.ID,
	})
	if code != http.StatusBadRequest {
		t.Fatalf("expected 400 on linkedin quote, got %d body=%s", code, string(raw))
	}

	// Check /schedule?view=publications and /schedule?view=posts include reply_to_post_id.
	from := later.Add(-1 * time.Hour).Format(time.RFC3339)
	to := later.Add(2 * time.Hour).Format(time.RFC3339)
	code, raw = doJSONReq(t, h, http.MethodGet, "/schedule?from="+url.QueryEscape(from)+"&to="+url.QueryEscape(to), nil)
	if code != http.StatusOK {
		t.Fatalf("schedule publications status=%d body=%s", code, string(raw))
	}
	if !strings.Contains(string(raw), `"reply_to_post_id":"`+targetPost.ID+`"`) {
		t.Fatalf("expected reply_to_post_id in schedule publications output: %s", string(raw))
	}
}

func TestUIGroupingSeparatesPostsWithDistinctCrossPostReferences(t *testing.T) {
	tA := "pst_target_a"
	tB := "pst_target_b"
	scheduledAt := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	posts := []domain.Post{
		{ID: "pst_1", AccountID: "acc_1", Platform: domain.PlatformX, Text: "Great point!", Status: domain.PostStatusScheduled, ScheduledAt: scheduledAt, ThreadGroupID: "thd_1", ThreadPosition: 1, ReplyToPostID: &tA},
		{ID: "pst_2", AccountID: "acc_2", Platform: domain.PlatformX, Text: "Great point!", Status: domain.PostStatusScheduled, ScheduledAt: scheduledAt, ThreadGroupID: "thd_2", ThreadPosition: 1, ReplyToPostID: &tB},
	}

	byContent := groupPublicationsByContent(posts, func(domain.Post) string { return "1 post" })
	if len(byContent) != 2 {
		t.Fatalf("expected groupPublicationsByContent to keep posts with distinct reply_to_post_id separate, got %d", len(byContent))
	}

	threads := [][]domain.Post{{posts[0]}, {posts[1]}}
	byThread := groupPublicationThreads(threads, nil, func(id string) string { return id }, time.UTC, func(int) string { return "1 post" }, func(int, int) string { return "" }, "no date")
	if len(byThread) != 2 {
		t.Fatalf("expected groupPublicationThreads to keep threads with distinct reply_to_post_id separate, got %d", len(byThread))
	}
}
