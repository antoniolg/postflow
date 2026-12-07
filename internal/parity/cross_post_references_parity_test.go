package parity_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/antoniolg/postflow/internal/domain"
)

func TestCrossPostReferencesParityAcrossSurfaces(t *testing.T) {
	env := newParityEnv(t)
	accA := env.account.ID
	accB := env.seedXOAuthAccount("parity_x_second")
	liA := mustCreateParityAccount(t, env, domain.PlatformLinkedIn, "parity_li_a")
	liB := mustCreateParityAccount(t, env, domain.PlatformLinkedIn, "parity_li_b")

	later := time.Now().UTC().Add(2 * time.Hour).Round(time.Second)
	from := later.Add(-1 * time.Hour).Format(time.RFC3339)
	to := later.Add(3 * time.Hour).Format(time.RFC3339)

	xTargetID := env.apiCreatePostForAccount(accA, "X root target", later, nil)
	liTargetID := env.apiCreatePostForAccount(liA, "LinkedIn root target", later, nil)

	// 1. Create cross-account X reply (API), X multi-segment quote (CLI), and LinkedIn reply (MCP).
	raw, status := env.apiJSON(http.MethodPost, "/posts", map[string]any{
		"account_id":       accB,
		"text":             "api x cross reply",
		"scheduled_at":     later.Add(20 * time.Minute).Format(time.RFC3339),
		"reply_to_post_id": xTargetID,
	}, "application/json")
	if status != http.StatusCreated {
		t.Fatalf("api create x reply status=%d body=%s", status, string(raw))
	}
	var apiReply parityThreadPost
	mustJSON(t, raw, &apiReply)
	if apiReply.ReplyToPostID != xTargetID || apiReply.RootPostID != apiReply.ID {
		t.Fatalf("unexpected api cross reply metadata: %+v", apiReply)
	}

	cliRaw := env.runCLI(
		"posts", "create",
		"--account-id", accB,
		"--segments-json", `[{"text":"cli x quote seg 1"},{"text":"cli x quote seg 2"}]`,
		"--scheduled-at", later.Add(25*time.Minute).Format(time.RFC3339),
		"--quote-post-id", xTargetID,
	)
	var cliQuote parityThreadCreateOutput
	mustJSON(t, cliRaw, &cliQuote)
	if len(cliQuote.Items) != 2 || cliQuote.Items[0].QuotePostID != xTargetID || cliQuote.Items[1].QuotePostID != "" {
		t.Fatalf("unexpected cli cross quote metadata: %+v", cliQuote)
	}

	mcpOut := env.mcpCallTool("postflow_create_post", map[string]any{
		"account_id":       liB,
		"text":             "mcp linkedin cross reply",
		"scheduled_at":     later.Add(15 * time.Minute).Format(time.RFC3339),
		"reply_to_post_id": liTargetID,
	})
	mcpReply := decodeMCPThreadPost(mcpOut["post"].(map[string]any))
	if mcpReply.ReplyToPostID != liTargetID {
		t.Fatalf("unexpected mcp linkedin cross reply metadata: %+v", mcpReply)
	}

	// 2. Schedule list parity (publications & posts views) shows independent publications with references.
	for label, pubs := range map[string][]parityScheduledPublication{
		"api": env.apiScheduleListPublicationsDetailed(from, to),
		"cli": env.cliScheduleListPublicationsDetailed(from, to),
		"mcp": env.mcpScheduleListPublicationsDetailed(from, to),
	} {
		byID := map[string]parityScheduledPublication{}
		for _, p := range pubs {
			byID[p.PublicationID] = p
		}
		if got, ok := byID[apiReply.ID]; !ok || got.ReplyToPostID != xTargetID {
			t.Fatalf("%s missing/invalid apiReply publication: %+v", label, got)
		}
		if got, ok := byID[cliQuote.RootID]; !ok || got.QuotePostID != xTargetID || got.SegmentCount != 2 {
			t.Fatalf("%s missing/invalid cliQuote publication: %+v", label, got)
		}
		if got, ok := byID[mcpReply.ID]; !ok || got.ReplyToPostID != liTargetID {
			t.Fatalf("%s missing/invalid mcpReply publication: %+v", label, got)
		}
	}

	for label, posts := range map[string][]parityThreadPost{
		"api": env.apiScheduleListPostsDetailed(from, to),
		"cli": env.cliScheduleListPostsDetailed(from, to),
		"mcp": env.mcpScheduleListPostsDetailed(from, to),
	} {
		byID := map[string]parityThreadPost{}
		for _, p := range posts {
			byID[p.ID] = p
		}
		if got := byID[apiReply.ID]; got.ReplyToPostID != xTargetID {
			t.Fatalf("%s posts view missing reply_to_post_id on %s: %+v", label, apiReply.ID, got)
		}
		if got := byID[cliQuote.RootID]; got.QuotePostID != xTargetID {
			t.Fatalf("%s posts view missing quote_post_id on %s: %+v", label, cliQuote.RootID, got)
		}
	}

	// 3. Validate parity (valid with warning + failure error parity).
	valRaw, status := env.apiJSON(http.MethodPost, "/posts/validate", map[string]any{
		"account_id":       accB,
		"text":             "early reply check",
		"scheduled_at":     later.Add(-5 * time.Minute).Format(time.RFC3339),
		"reply_to_post_id": xTargetID,
	}, "application/json")
	if status != http.StatusOK {
		t.Fatalf("api validate status=%d body=%s", status, string(valRaw))
	}
	cliValRaw := env.runCLI("posts", "validate", "--account-id", accB, "--text", "early reply check", "--scheduled-at", later.Add(-5*time.Minute).Format(time.RFC3339), "--reply-to-post-id", xTargetID)
	mcpVal := env.mcpCallTool("postflow_validate_post", map[string]any{
		"account_id":       accB,
		"text":             "early reply check",
		"scheduled_at":     later.Add(-5 * time.Minute).Format(time.RFC3339),
		"reply_to_post_id": xTargetID,
	})
	for label, rawPayload := range map[string]string{
		"api": string(valRaw),
		"cli": string(cliValRaw),
	} {
		if !strings.Contains(rawPayload, `"reply_to_post_id"`) || !strings.Contains(rawPayload, "scheduled later than this post") {
			t.Fatalf("%s validate missing reference/warning: %s", label, rawPayload)
		}
	}
	mcpNorm, _ := mcpVal["normalized"].(map[string]any)
	if mcpNorm["reply_to_post_id"] != xTargetID {
		t.Fatalf("mcp validate missing reply_to_post_id: %+v", mcpVal)
	}

	// 4. Failure parity across API, CLI, and MCP.
	failureCases := []struct {
		name      string
		accountID string
		apiBody   map[string]any
		cliArgs   []string
		mcpArgs   map[string]any
		wantAny   []string
	}{
		{
			name: "missing target",
			apiBody: map[string]any{
				"account_id":       accB,
				"text":             "fail",
				"scheduled_at":     later.Format(time.RFC3339),
				"reply_to_post_id": "pst_missing",
			},
			cliArgs: []string{"posts", "create", "--account-id", accB, "--text", "fail", "--scheduled-at", later.Format(time.RFC3339), "--reply-to-post-id", "pst_missing"},
			mcpArgs: map[string]any{"account_id": accB, "text": "fail", "scheduled_at": later.Format(time.RFC3339), "reply_to_post_id": "pst_missing"},
			wantAny: []string{"target post not found"},
		},
		{
			name: "platform mismatch",
			apiBody: map[string]any{
				"account_id":       accB,
				"text":             "fail",
				"scheduled_at":     later.Format(time.RFC3339),
				"reply_to_post_id": liTargetID,
			},
			cliArgs: []string{"posts", "create", "--account-id", accB, "--text", "fail", "--scheduled-at", later.Format(time.RFC3339), "--reply-to-post-id", liTargetID},
			mcpArgs: map[string]any{"account_id": accB, "text": "fail", "scheduled_at": later.Format(time.RFC3339), "reply_to_post_id": liTargetID},
			wantAny: []string{"platform does not match"},
		},
		{
			name: "quote on linkedin",
			apiBody: map[string]any{
				"account_id":    liB,
				"text":          "fail",
				"scheduled_at":  later.Format(time.RFC3339),
				"quote_post_id": liTargetID,
			},
			cliArgs: []string{"posts", "create", "--account-id", liB, "--text", "fail", "--scheduled-at", later.Format(time.RFC3339), "--quote-post-id", liTargetID},
			mcpArgs: map[string]any{"account_id": liB, "text": "fail", "scheduled_at": later.Format(time.RFC3339), "quote_post_id": liTargetID},
			wantAny: []string{"only supported on x"},
		},
		{
			name: "mutually exclusive reply and quote",
			apiBody: map[string]any{
				"account_id":       accB,
				"text":             "fail",
				"scheduled_at":     later.Format(time.RFC3339),
				"reply_to_post_id": xTargetID,
				"quote_post_id":    xTargetID,
			},
			cliArgs: []string{"posts", "create", "--account-id", accB, "--text", "fail", "--scheduled-at", later.Format(time.RFC3339), "--reply-to-post-id", xTargetID, "--quote-post-id", xTargetID},
			mcpArgs: map[string]any{"account_id": accB, "text": "fail", "scheduled_at": later.Format(time.RFC3339), "reply_to_post_id": xTargetID, "quote_post_id": xTargetID},
			wantAny: []string{"mutually exclusive"},
		},
	}
	for _, tc := range failureCases {
		t.Run(tc.name, func(t *testing.T) {
			rawErr, errStatus := env.apiJSON(http.MethodPost, "/posts", tc.apiBody, "application/json")
			if errStatus != http.StatusBadRequest {
				t.Fatalf("api expected 400, got %d body=%s", errStatus, string(rawErr))
			}
			assertContainsAny(t, "api", apiErrorMessage(rawErr), tc.wantAny...)

			code, _, stderr := env.runCLIResult(tc.cliArgs...)
			if code == 0 {
				t.Fatalf("cli expected non-zero exit")
			}
			assertContainsAny(t, "cli", stderr, tc.wantAny...)

			mcpErr := env.mcpCallToolError("postflow_create_post", tc.mcpArgs)
			assertContainsAny(t, "mcp", mcpErr, tc.wantAny...)
		})
	}

	// 5. Edit parity: preserve, switch, clear_reference across API, CLI, MCP.
	apiEditID := env.apiCreatePostForAccount(accB, "edit ref api", later.Add(40*time.Minute), nil)
	cliEditID := env.apiCreatePostForAccount(accB, "edit ref cli", later.Add(41*time.Minute), nil)
	mcpEditID := env.apiCreatePostForAccount(accB, "edit ref mcp", later.Add(42*time.Minute), nil)

	// Set reply -> switch quote -> preserve -> clear.
	if _, st := env.apiJSON(http.MethodPost, "/posts/"+apiEditID+"/edit", map[string]any{"text": "api set", "reply_to_post_id": xTargetID}, "application/json"); st != http.StatusOK {
		t.Fatalf("api set ref failed status=%d", st)
	}
	_ = env.runCLI("posts", "edit", "--id", cliEditID, "--text", "cli set", "--reply-to-post-id", xTargetID)
	_ = env.mcpCallTool("postflow_edit_post", map[string]any{"post_id": mcpEditID, "text": "mcp set", "reply_to_post_id": xTargetID})

	// Switch to quote.
	if _, st := env.apiJSON(http.MethodPost, "/posts/"+apiEditID+"/edit", map[string]any{"text": "api quote", "quote_post_id": xTargetID}, "application/json"); st != http.StatusOK {
		t.Fatalf("api switch quote failed status=%d", st)
	}
	_ = env.runCLI("posts", "edit", "--id", cliEditID, "--text", "cli quote", "--quote-post-id", xTargetID)
	_ = env.mcpCallTool("postflow_edit_post", map[string]any{"post_id": mcpEditID, "text": "mcp quote", "quote_post_id": xTargetID})

	for _, id := range []string{apiEditID, cliEditID, mcpEditID} {
		got, err := env.store.GetPost(t.Context(), id)
		if err != nil || got.QuotePostID == nil || *got.QuotePostID != xTargetID || got.ReplyToPostID != nil {
			t.Fatalf("expected quote_post_id=%s after switch on %s, got %+v err=%v", xTargetID, id, got, err)
		}
	}

	// Preserve on plain edit.
	env.apiEditPost(apiEditID, "api preserved", "", time.Time{})
	env.cliEditPost(cliEditID, "cli preserved", "", time.Time{})
	env.mcpEditPost(mcpEditID, "mcp preserved", "", time.Time{})
	for _, id := range []string{apiEditID, cliEditID, mcpEditID} {
		got, err := env.store.GetPost(t.Context(), id)
		if err != nil || got.QuotePostID == nil || *got.QuotePostID != xTargetID {
			t.Fatalf("expected quote_post_id preserved on %s, got %+v err=%v", id, got, err)
		}
	}

	// Clear reference.
	if _, st := env.apiJSON(http.MethodPost, "/posts/"+apiEditID+"/edit", map[string]any{"text": "api cleared", "clear_reference": true}, "application/json"); st != http.StatusOK {
		t.Fatalf("api clear ref failed status=%d", st)
	}
	_ = env.runCLI("posts", "edit", "--id", cliEditID, "--text", "cli cleared", "--clear-reference")
	_ = env.mcpCallTool("postflow_edit_post", map[string]any{"post_id": mcpEditID, "text": "mcp cleared", "clear_reference": true})
	for _, id := range []string{apiEditID, cliEditID, mcpEditID} {
		got, err := env.store.GetPost(t.Context(), id)
		if err != nil || got.QuotePostID != nil || got.ReplyToPostID != nil {
			t.Fatalf("expected cleared refs on %s, got %+v err=%v", id, got, err)
		}
	}
}
