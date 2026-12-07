package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/antoniolg/postflow/internal/domain"
)

type crossPostDependentRow struct {
	ID             string
	RootPostID     string
	ThreadPosition int
}

type dependencyQueueItem struct {
	postID      string
	reason      string
	causeDetail string
}

func failBlockedCrossPostDependentsTx(ctx context.Context, tx *sql.Tx, seedPostIDs []string, reason, causeDetail, attemptedAt string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "target_dependency_failed"
	}
	causeDetail = strings.TrimSpace(causeDetail)

	queue := make([]dependencyQueueItem, 0, len(seedPostIDs))
	seen := make(map[string]struct{}, len(seedPostIDs))
	enqueue := func(postID, itemReason, itemDetail string) {
		trimmed := strings.TrimSpace(postID)
		if trimmed == "" {
			return
		}
		if _, ok := seen[trimmed]; ok {
			return
		}
		seen[trimmed] = struct{}{}
		queue = append(queue, dependencyQueueItem{
			postID:      trimmed,
			reason:      itemReason,
			causeDetail: strings.TrimSpace(itemDetail),
		})
	}

	for _, seedID := range seedPostIDs {
		enqueue(seedID, reason, causeDetail)
	}

	for idx := 0; idx < len(queue); idx++ {
		current := queue[idx]
		dependents, err := listScheduledCrossPostDependentsTx(ctx, tx, current.postID)
		if err != nil {
			return err
		}
		for _, dependent := range dependents {
			depErr := formatCrossPostDependencyError(current.reason, current.postID, current.causeDetail)
			marked, err := markPostFailedDependencyTx(ctx, tx, dependent.ID, current.reason, depErr, attemptedAt)
			if err != nil {
				return err
			}
			if marked {
				enqueue(dependent.ID, "target_dependency_failed", depErr)
			}

			descendants, err := listScheduledThreadDescendantsTx(ctx, tx, dependent.RootPostID, dependent.ThreadPosition, dependent.ID)
			if err != nil {
				return err
			}
			for _, descendantID := range descendants {
				descMarked, err := markPostFailedDependencyTx(ctx, tx, descendantID, current.reason, depErr, attemptedAt)
				if err != nil {
					return err
				}
				if descMarked {
					enqueue(descendantID, "target_dependency_failed", depErr)
				}
			}
		}
	}
	return nil
}

func listScheduledCrossPostDependentsTx(ctx context.Context, tx *sql.Tx, targetPostID string) ([]crossPostDependentRow, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT id, COALESCE(NULLIF(TRIM(root_post_id), ''), id), thread_position
		FROM posts
		WHERE (reply_to_post_id = ? OR quote_post_id = ?)
		  AND status IN (?, ?)
		ORDER BY scheduled_at ASC, created_at ASC, id ASC
	`, targetPostID, targetPostID, domain.PostStatusScheduled, domain.PostStatusPublishing)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]crossPostDependentRow, 0, 4)
	for rows.Next() {
		var item crossPostDependentRow
		if err := rows.Scan(&item.ID, &item.RootPostID, &item.ThreadPosition); err != nil {
			return nil, err
		}
		item.ID = strings.TrimSpace(item.ID)
		item.RootPostID = strings.TrimSpace(item.RootPostID)
		if item.RootPostID == "" {
			item.RootPostID = item.ID
		}
		if item.ThreadPosition <= 0 {
			item.ThreadPosition = 1
		}
		if item.ID != "" {
			out = append(out, item)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func listScheduledThreadDescendantsTx(ctx context.Context, tx *sql.Tx, rootPostID string, minPosition int, excludePostID string) ([]string, error) {
	rootPostID = strings.TrimSpace(rootPostID)
	excludePostID = strings.TrimSpace(excludePostID)
	if rootPostID == "" || minPosition <= 0 {
		return nil, nil
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT id
		FROM posts
		WHERE id != ?
		  AND COALESCE(NULLIF(TRIM(root_post_id), ''), id) = ?
		  AND thread_position > ?
		  AND status IN (?, ?)
		ORDER BY thread_position ASC, created_at ASC, id ASC
	`, excludePostID, rootPostID, minPosition, domain.PostStatusScheduled, domain.PostStatusPublishing)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]string, 0, 4)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func markPostFailedDependencyTx(ctx context.Context, tx *sql.Tx, postID, reason, errMsg, attemptedAt string) (bool, error) {
	postID = strings.TrimSpace(postID)
	if postID == "" {
		return false, nil
	}
	result, err := tx.ExecContext(ctx, `
		UPDATE posts
		SET status = ?, attempts = max_attempts, error = ?, next_retry_at = NULL, updated_at = ?
		WHERE id = ?
		  AND status IN (?, ?)
	`, domain.PostStatusFailed, strings.TrimSpace(errMsg), attemptedAt, postID, domain.PostStatusScheduled, domain.PostStatusPublishing)
	if err != nil {
		return false, err
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		return false, nil
	}
	if err := insertDeadLetterTx(ctx, tx, postID, reason, errMsg, attemptedAt); err != nil {
		return false, err
	}
	return true, nil
}

func formatCrossPostDependencyError(reason, sourceID, causeDetail string) string {
	sourceID = strings.TrimSpace(sourceID)
	causeDetail = strings.TrimSpace(causeDetail)
	switch strings.TrimSpace(reason) {
	case "target_dependency_canceled":
		return fmt.Sprintf("blocked because target post %s was canceled", sourceID)
	case "target_dependency_deleted":
		return fmt.Sprintf("blocked because target post %s was deleted", sourceID)
	default:
		if causeDetail == "" {
			return fmt.Sprintf("blocked because target post %s failed", sourceID)
		}
		return fmt.Sprintf("blocked because target post %s failed: %s", sourceID, causeDetail)
	}
}

// ListReferenceCandidates returns posts eligible as cross-account reply or quote targets.
func (s *Store) ListReferenceCandidates(ctx context.Context, limit int) ([]domain.Post, error) {
	if limit <= 0 {
		limit = 150
	}
	if limit > 300 {
		limit = 300
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id
		FROM posts
		WHERE status IN (?, ?, ?)
		   OR (status = ? AND COALESCE(TRIM(external_id), '') != '')
		ORDER BY
			CASE status
				WHEN ? THEN 0
				WHEN ? THEN 1
				WHEN ? THEN 2
				WHEN ? THEN 3
				ELSE 4
			END ASC,
			COALESCE(NULLIF(TRIM(published_at), ''), NULLIF(TRIM(scheduled_at), ''), updated_at) DESC
		LIMIT ?
	`,
		domain.PostStatusScheduled,
		domain.PostStatusPublishing,
		domain.PostStatusDraft,
		domain.PostStatusPublished,
		domain.PostStatusScheduled,
		domain.PostStatusPublishing,
		domain.PostStatusPublished,
		domain.PostStatusDraft,
		limit,
	)
	if err != nil {
		return nil, err
	}

	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			ids = append(ids, trimmed)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	out := make([]domain.Post, 0, len(ids))
	for _, id := range ids {
		post, err := s.GetPost(ctx, id)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return nil, err
		}
		out = append(out, post)
	}
	return out, nil
}
