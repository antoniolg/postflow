package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRunPostsCreateValidateEditWithCrossPostFlags(t *testing.T) {
	var seenPaths []string
	var seenPayloads []map[string]any

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPaths = append(seenPaths, r.URL.Path)
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		seenPayloads = append(seenPayloads, payload)
		switch r.URL.Path {
		case "/posts":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":               "pst_new",
				"reply_to_post_id": payload["reply_to_post_id"],
			})
		case "/posts/validate":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"valid": true,
				"normalized": map[string]any{
					"quote_post_id": payload["quote_post_id"],
				},
				"warnings": []string{},
			})
		case "/posts/pst_new/edit":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":     "pst_new",
				"status": "scheduled",
				"post":   map[string]any{"id": "pst_new"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{
		"--base-url", server.URL, "--json",
		"posts", "create",
		"--account-id", "acc_b",
		"--text", "reply text",
		"--reply-to-post-id", "pst_target_1",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("posts create failed code=%d stderr=%s", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{
		"--base-url", server.URL, "--json",
		"posts", "validate",
		"--account-id", "acc_b",
		"--text", "quote text",
		"--quote-post-id", "pst_target_2",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("posts validate failed code=%d stderr=%s", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{
		"--base-url", server.URL, "--json",
		"posts", "edit",
		"--id", "pst_new",
		"--text", "cleared text",
		"--clear-reference",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("posts edit failed code=%d stderr=%s", code, stderr.String())
	}

	if len(seenPayloads) != 3 {
		t.Fatalf("expected 3 HTTP calls, got %d", len(seenPayloads))
	}
	if seenPayloads[0]["reply_to_post_id"] != "pst_target_1" {
		t.Fatalf("expected reply_to_post_id in create payload, got %+v", seenPayloads[0])
	}
	if seenPayloads[1]["quote_post_id"] != "pst_target_2" {
		t.Fatalf("expected quote_post_id in validate payload, got %+v", seenPayloads[1])
	}
	if clearVal, _ := seenPayloads[2]["clear_reference"].(bool); !clearVal {
		t.Fatalf("expected clear_reference=true in edit payload, got %+v", seenPayloads[2])
	}
}

func TestRunScheduleAndDraftsHumanOutputIncludesReferences(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/schedule":
			if r.URL.Query().Get("view") == "posts" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"count": 1,
					"from":  "2026-03-01T00:00:00Z",
					"to":    "2026-03-31T23:59:59Z",
					"items": []map[string]any{{
						"id":               "pst_reply",
						"status":           "scheduled",
						"scheduled_at":     "2026-03-10T09:20:00Z",
						"text":             "reply body",
						"reply_to_post_id": "pst_target_a",
					}},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"count": 1,
				"from":  "2026-03-01T00:00:00Z",
				"to":    "2026-03-31T23:59:59Z",
				"items": []map[string]any{{
					"publication_id": "pst_quote",
					"platform":       "x",
					"status":         "scheduled",
					"scheduled_at":   "2026-03-10T09:15:00Z",
					"segment_count":  1,
					"media_count":    0,
					"quote_post_id":  "pst_target_b",
				}},
			})
		case "/drafts":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"count": 1,
				"drafts": []map[string]any{{
					"id":               "pst_draft_reply",
					"platform":         "linkedin",
					"text":             "draft comment",
					"reply_to_post_id": "pst_target_li",
				}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	if code := Run(context.Background(), []string{"--base-url", server.URL, "schedule", "list"}, &stdout, &stderr); code != 0 {
		t.Fatalf("schedule list pubs failed: %s", stderr.String())
	}
	if !strings.Contains(stdout.String(), "quote=pst_target_b") {
		t.Fatalf("expected quote suffix in human schedule list, got %q", stdout.String())
	}

	stdout.Reset()
	if code := Run(context.Background(), []string{"--base-url", server.URL, "schedule", "list", "--view", "posts"}, &stdout, &stderr); code != 0 {
		t.Fatalf("schedule list posts failed: %s", stderr.String())
	}
	if !strings.Contains(stdout.String(), "reply_to=pst_target_a") {
		t.Fatalf("expected reply_to suffix in human schedule posts list, got %q", stdout.String())
	}

	stdout.Reset()
	if code := Run(context.Background(), []string{"--base-url", server.URL, "drafts", "list"}, &stdout, &stderr); code != 0 {
		t.Fatalf("drafts list failed: %s", stderr.String())
	}
	if !strings.Contains(stdout.String(), "reply_to=pst_target_li") {
		t.Fatalf("expected reply_to suffix in human drafts list, got %q", stdout.String())
	}
}
