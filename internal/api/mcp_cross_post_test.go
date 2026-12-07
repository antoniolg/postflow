package api

import (
	"strings"
	"testing"
	"time"

	"github.com/antoniolg/postflow/internal/domain"
)

func TestMCPCrossPostCreateValidateEditAndList(t *testing.T) {
	store, mcpURL, sessionID := setupMCPMediaEditTest(t)
	accA := createConnectedAccountForPlatform(t, store, domain.PlatformX, "x_mcp_a")
	accB := createConnectedAccountForPlatform(t, store, domain.PlatformX, "x_mcp_b")

	later := time.Now().UTC().Add(2 * time.Hour).Round(time.Second)

	targetCall := mcpCallTool(t, mcpURL, sessionID, "postflow_create_post", map[string]any{
		"account_id":   accA.ID,
		"text":         "MCP target post",
		"scheduled_at": later.Format(time.RFC3339),
	})
	if targetCall.Error != nil || targetCall.Result.IsError {
		t.Fatalf("create target via mcp failed: %s", mcpToolErrorMessage(targetCall))
	}
	targetPost, _ := targetCall.Result.StructuredContent["post"].(map[string]any)
	targetID, _ := targetPost["id"].(string)
	if strings.TrimSpace(targetID) == "" {
		t.Fatalf("missing target id in mcp output: %+v", targetCall.Result.StructuredContent)
	}

	// Validate quote via MCP.
	valCall := mcpCallTool(t, mcpURL, sessionID, "postflow_validate_post", map[string]any{
		"account_id":    accB.ID,
		"text":          "quoting via mcp",
		"scheduled_at":  later.Add(15 * time.Minute).Format(time.RFC3339),
		"quote_post_id": targetID,
	})
	if valCall.Error != nil || valCall.Result.IsError {
		t.Fatalf("validate quote via mcp failed: %s", mcpToolErrorMessage(valCall))
	}
	normalized, _ := valCall.Result.StructuredContent["normalized"].(map[string]any)
	if normalized["quote_post_id"] != targetID {
		t.Fatalf("expected normalized quote_post_id=%s, got %+v", targetID, normalized)
	}

	// Create 2-segment cross-account reply via MCP.
	replyCall := mcpCallTool(t, mcpURL, sessionID, "postflow_create_post", map[string]any{
		"account_id":       accB.ID,
		"text":             "reply seg 1",
		"scheduled_at":     later.Add(20 * time.Minute).Format(time.RFC3339),
		"reply_to_post_id": targetID,
		"segments": []map[string]any{
			{"text": "reply seg 1"},
			{"text": "reply seg 2"},
		},
	})
	if replyCall.Error != nil || replyCall.Result.IsError {
		t.Fatalf("create cross reply via mcp failed: %s", mcpToolErrorMessage(replyCall))
	}
	replyPost, _ := replyCall.Result.StructuredContent["post"].(map[string]any)
	if replyPost["reply_to_post_id"] != targetID {
		t.Fatalf("expected reply_to_post_id=%s in mcp create summary, got %+v", targetID, replyPost)
	}
	replyID, _ := replyPost["id"].(string)

	// List schedule publications view and posts view via MCP.
	from := later.Add(-1 * time.Hour).Format(time.RFC3339)
	to := later.Add(2 * time.Hour).Format(time.RFC3339)
	pubList := mcpCallTool(t, mcpURL, sessionID, "postflow_list_schedule", map[string]any{"from": from, "to": to})
	items, _ := pubList.Result.StructuredContent["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("expected 2 publications in mcp schedule list, got %d", len(items))
	}
	secondPub, _ := items[1].(map[string]any)
	if secondPub["reply_to_post_id"] != targetID {
		t.Fatalf("expected reply_to_post_id on mcp publication, got %+v", secondPub)
	}

	// Create draft quote, then edit -> switch -> clear_reference.
	draftCall := mcpCallTool(t, mcpURL, sessionID, "postflow_create_post", map[string]any{
		"account_id":    accB.ID,
		"text":          "mcp draft quote",
		"quote_post_id": targetID,
	})
	if draftCall.Error != nil || draftCall.Result.IsError {
		t.Fatalf("create draft quote failed: %s", mcpToolErrorMessage(draftCall))
	}
	draftPost, _ := draftCall.Result.StructuredContent["post"].(map[string]any)
	draftID, _ := draftPost["id"].(string)

	draftsList := mcpCallTool(t, mcpURL, sessionID, "postflow_list_drafts", map[string]any{"limit": 10})
	draftItems, _ := draftsList.Result.StructuredContent["drafts"].([]any)
	if len(draftItems) != 1 || draftItems[0].(map[string]any)["quote_post_id"] != targetID {
		t.Fatalf("expected quote_post_id in mcp list drafts, got %+v", draftItems)
	}

	// Cycle check through MCP edit: targetID cannot reference replyID.
	cycleCall := mcpCallTool(t, mcpURL, sessionID, "postflow_edit_post", map[string]any{
		"post_id":       targetID,
		"text":          "create cycle",
		"quote_post_id": replyID,
	})
	if !cycleCall.Result.IsError && cycleCall.Error == nil {
		t.Fatalf("expected mcp edit cycle to fail")
	}

	// Clear reference through MCP edit.
	clearCall := mcpCallTool(t, mcpURL, sessionID, "postflow_edit_post", map[string]any{
		"post_id":         draftID,
		"text":            "cleared draft",
		"clear_reference": true,
	})
	if clearCall.Error != nil || clearCall.Result.IsError {
		t.Fatalf("clear reference via mcp failed: %s", mcpToolErrorMessage(clearCall))
	}
	clearedPost, _ := clearCall.Result.StructuredContent["post"].(map[string]any)
	if clearedPost["quote_post_id"] != nil && clearedPost["quote_post_id"] != "" {
		t.Fatalf("expected cleared quote_post_id, got %+v", clearedPost)
	}
}
