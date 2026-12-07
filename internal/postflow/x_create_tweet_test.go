package postflow

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCreateStatusUsesV2TweetsEndpoint(t *testing.T) {
	var gotPath string
	var gotAuth string
	var gotContentType string
	var gotBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotContentType = r.Header.Get("Content-Type")
		bodyBytes, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(bodyBytes, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"id":"123456"}}`))
	}))
	defer srv.Close()

	client, err := NewXClient(XConfig{
		APIBaseURL:    srv.URL,
		UploadBaseURL: srv.URL,
		AccessToken:   "bearer-token",
	})
	if err != nil {
		t.Fatalf("NewXClient() error = %v", err)
	}

	id, err := client.createStatus(context.Background(), "hola", []string{"111", "222"}, PublishOptions{})
	if err != nil {
		t.Fatalf("createStatus() error = %v", err)
	}
	if id != "123456" {
		t.Fatalf("id = %q, want %q", id, "123456")
	}
	if gotPath != "/2/tweets" {
		t.Fatalf("path = %q, want %q", gotPath, "/2/tweets")
	}
	if gotAuth == "" {
		t.Fatalf("Authorization header is empty")
	}
	if gotContentType != "application/json" {
		t.Fatalf("content-type = %q, want %q", gotContentType, "application/json")
	}
	if gotBody["text"] != "hola" {
		t.Fatalf("body text = %v, want %q", gotBody["text"], "hola")
	}
	media, ok := gotBody["media"].(map[string]any)
	if !ok {
		t.Fatalf("body media missing or invalid: %#v", gotBody["media"])
	}
	ids, ok := media["media_ids"].([]any)
	if !ok || len(ids) != 2 || ids[0] != "111" || ids[1] != "222" {
		t.Fatalf("media_ids = %#v, want [111 222]", media["media_ids"])
	}
}

func TestCreateStatusSupportsLegacyResponseID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id_str":"legacy-1"}`))
	}))
	defer srv.Close()

	client, err := NewXClient(XConfig{
		APIBaseURL:    srv.URL,
		UploadBaseURL: srv.URL,
		AccessToken:   "bearer-token",
	})
	if err != nil {
		t.Fatalf("NewXClient() error = %v", err)
	}

	id, err := client.createStatus(context.Background(), "hola", nil, PublishOptions{})
	if err != nil {
		t.Fatalf("createStatus() error = %v", err)
	}
	if id != "legacy-1" {
		t.Fatalf("id = %q, want %q", id, "legacy-1")
	}
}

func TestCreateStatusSupportsBearerAuth(t *testing.T) {
	var gotAuth string
	var gotBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		bodyBytes, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(bodyBytes, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"id":"bearer-123"}}`))
	}))
	defer srv.Close()

	client, err := NewXClient(XConfig{
		APIBaseURL:  srv.URL,
		AccessToken: "bearer-token",
	})
	if err != nil {
		t.Fatalf("NewXClient() error = %v", err)
	}

	id, err := client.createStatus(context.Background(), "hola bearer", nil, PublishOptions{})
	if err != nil {
		t.Fatalf("createStatus() error = %v", err)
	}
	if id != "bearer-123" {
		t.Fatalf("id = %q, want %q", id, "bearer-123")
	}
	if gotAuth != "Bearer bearer-token" {
		t.Fatalf("authorization = %q, want %q", gotAuth, "Bearer bearer-token")
	}
	if gotBody["text"] != "hola bearer" {
		t.Fatalf("body text = %v, want %q", gotBody["text"], "hola bearer")
	}
}

func TestCreateStatusSupportsReplyAndQuoteModes(t *testing.T) {
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		bodyBytes, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(bodyBytes, &body)
		bodies = append(bodies, body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"id":"tw_created"}}`))
	}))
	defer srv.Close()

	client, err := NewXClient(XConfig{
		APIBaseURL:  srv.URL,
		AccessToken: "bearer-token",
	})
	if err != nil {
		t.Fatalf("NewXClient() error = %v", err)
	}

	if _, err := client.createStatus(context.Background(), "reply text", []string{"m1"}, PublishOptions{
		Mode:             PublishModeReply,
		ParentExternalID: "111222",
	}); err != nil {
		t.Fatalf("reply createStatus error = %v", err)
	}
	if _, err := client.createStatus(context.Background(), "quote text", []string{"m2"}, PublishOptions{
		Mode:             PublishModeQuote,
		ParentExternalID: "333444",
	}); err != nil {
		t.Fatalf("quote createStatus error = %v", err)
	}
	if _, err := client.createStatus(context.Background(), "quote without media", nil, PublishOptions{
		Mode:             PublishModeQuote,
		ParentExternalID: "555666",
	}); err != nil {
		t.Fatalf("quote no-media createStatus error = %v", err)
	}
	if _, err := client.createStatus(context.Background(), "missing quote target", nil, PublishOptions{
		Mode: PublishModeQuote,
	}); err == nil {
		t.Fatalf("expected error for quote mode without target external id")
	}

	if len(bodies) != 3 {
		t.Fatalf("expected 3 HTTP calls, got %d", len(bodies))
	}
	replyObj, ok := bodies[0]["reply"].(map[string]any)
	if !ok || replyObj["in_reply_to_tweet_id"] != "111222" {
		t.Fatalf("unexpected reply payload: %#v", bodies[0])
	}
	if _, hasQuote := bodies[0]["quote_tweet_id"]; hasQuote {
		t.Fatalf("did not expect quote_tweet_id on reply: %#v", bodies[0])
	}

	if bodies[1]["quote_tweet_id"] != "333444" {
		t.Fatalf("unexpected quote_tweet_id: %#v", bodies[1])
	}
	if _, hasReply := bodies[1]["reply"]; hasReply {
		t.Fatalf("did not expect reply block on quote: %#v", bodies[1])
	}
	mediaObj, ok := bodies[1]["media"].(map[string]any)
	if !ok {
		t.Fatalf("expected media on quote with media: %#v", bodies[1])
	}
	if ids, _ := mediaObj["media_ids"].([]any); len(ids) != 1 || ids[0] != "m2" {
		t.Fatalf("unexpected media_ids on quote: %#v", mediaObj)
	}

	if bodies[2]["quote_tweet_id"] != "555666" {
		t.Fatalf("unexpected quote_tweet_id on no-media quote: %#v", bodies[2])
	}
}
