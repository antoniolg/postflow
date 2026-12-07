package api

import (
	"context"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/antoniolg/postflow/internal/db"
	"github.com/antoniolg/postflow/internal/domain"
)

func duplicatePlatformMap(accounts []domain.SocialAccount) map[domain.Platform]bool {
	counts := make(map[domain.Platform]int, len(accounts))
	for _, account := range accounts {
		counts[account.Platform]++
	}
	out := make(map[domain.Platform]bool, len(counts))
	for platform, count := range counts {
		if count > 1 {
			out[platform] = true
		}
	}
	return out
}

func loadReferencedPostsMap(
	ctx context.Context,
	store *db.Store,
	threadPostsByRoot map[string][]domain.Post,
	extraIDs []string,
	uiLoc *time.Location,
) map[string]domain.Post {
	postsByID := make(map[string]domain.Post)
	wanted := make(map[string]struct{})

	collect := func(raw *string) {
		if id := ptrStringValue(raw); id != "" {
			wanted[id] = struct{}{}
		}
	}

	for _, thread := range threadPostsByRoot {
		for _, post := range thread {
			id := strings.TrimSpace(post.ID)
			if id != "" {
				postsByID[id] = post
			}
			collect(post.ReplyToPostID)
			collect(post.QuotePostID)
		}
	}
	for _, rawID := range extraIDs {
		if id := strings.TrimSpace(rawID); id != "" {
			wanted[id] = struct{}{}
		}
	}

	if store == nil {
		return postsByID
	}
	for id := range wanted {
		if _, exists := postsByID[id]; exists {
			continue
		}
		target, err := store.GetPost(ctx, id)
		if err != nil {
			continue
		}
		if !target.ScheduledAt.IsZero() && uiLoc != nil {
			target.ScheduledAt = target.ScheduledAt.In(uiLoc)
		}
		postsByID[id] = target
	}
	return postsByID
}

func attachPublicationGroupUIContext(
	groups []publicationGroupItem,
	refPosts map[string]domain.Post,
	accountLabelFor func(string) string,
	duplicatePlatforms map[domain.Platform]bool,
	uiLang string,
	uiLoc *time.Location,
) {
	for i := range groups {
		group := &groups[i]
		if len(group.AccountIDs) == 1 {
			label := ""
			if accountLabelFor != nil {
				label = strings.TrimSpace(accountLabelFor(group.AccountIDs[0]))
			}
			if label == "" {
				label = strings.TrimSpace(group.AccountIDs[0])
			}
			group.AccountLabel = label
			group.ShowAccountLabel = label != "" && !group.MultiPlatform && duplicatePlatforms[group.PrimaryPlatform]
		}
		if replyID := strings.TrimSpace(group.ReplyToPostID); replyID != "" {
			group.Reference = buildPublicationReferenceView("reply", replyID, refPosts, accountLabelFor, uiLang, uiLoc)
		} else if quoteID := strings.TrimSpace(group.QuotePostID); quoteID != "" {
			group.Reference = buildPublicationReferenceView("quote", quoteID, refPosts, accountLabelFor, uiLang, uiLoc)
		}
	}
}

func buildPublicationReferenceView(
	kind string,
	targetID string,
	refPosts map[string]domain.Post,
	accountLabelFor func(string) string,
	uiLang string,
	uiLoc *time.Location,
) *publicationReferenceView {
	targetID = strings.TrimSpace(targetID)
	if kind != "quote" {
		kind = "reply"
	}
	badgeLabel := uiMessage(uiLang, "ref.badge."+kind)
	shortBadge := uiMessage(uiLang, "ref.short."+kind)

	target, ok := refPosts[targetID]
	if !ok {
		actionKey := "ref.reply_to_unknown"
		if kind == "quote" {
			actionKey = "ref.quote_of_unknown"
		}
		return &publicationReferenceView{
			Kind:             kind,
			BadgeLabel:       badgeLabel,
			ShortBadge:       shortBadge,
			ActionLabel:      uiMessage(uiLang, actionKey),
			TargetPostID:     targetID,
			TargetText:       uiMessage(uiLang, "ref.target_missing"),
			TargetStatus:     "missing",
			TargetStatusText: uiMessage(uiLang, "ref.status.missing"),
			TargetStatusTone: "danger",
		}
	}

	targetAccount := ""
	if accountLabelFor != nil {
		targetAccount = strings.TrimSpace(accountLabelFor(target.AccountID))
	}
	if targetAccount == "" {
		targetAccount = strings.TrimSpace(target.AccountID)
	}
	actionKey := "ref.reply_to_account"
	if kind == "quote" {
		actionKey = "ref.quote_account"
	}
	statusText, statusTone := formatReferenceStatus(target, uiLang, uiLoc)
	preview := compactReferencePreview(target.Text, 110)
	if preview == "" {
		preview = targetID
	}
	targetURL := ""
	if target.Status == domain.PostStatusPublished {
		targetURL = strings.TrimSpace(ptrStringValue(target.PublishedURL))
	}

	return &publicationReferenceView{
		Kind:             kind,
		BadgeLabel:       badgeLabel,
		ShortBadge:       shortBadge,
		ActionLabel:      uiMessage(uiLang, actionKey, targetAccount),
		TargetPostID:     targetID,
		TargetPlatform:   target.Platform,
		TargetAccount:    targetAccount,
		TargetText:       preview,
		TargetStatus:     string(target.Status),
		TargetStatusText: statusText,
		TargetStatusTone: statusTone,
		TargetURL:        targetURL,
	}
}

func formatReferenceStatus(post domain.Post, uiLang string, uiLoc *time.Location) (string, string) {
	switch post.Status {
	case domain.PostStatusPublished:
		return uiMessage(uiLang, "ref.status.published"), "ok"
	case domain.PostStatusScheduled:
		if !post.ScheduledAt.IsZero() {
			return uiMessage(uiLang, "ref.status.scheduled_at", formatReferenceTimeLabel(post.ScheduledAt, uiLoc)), ""
		}
		return uiMessage(uiLang, "ref.status.scheduled"), ""
	case domain.PostStatusPublishing:
		if !post.ScheduledAt.IsZero() {
			return uiMessage(uiLang, "ref.status.publishing_at", formatReferenceTimeLabel(post.ScheduledAt, uiLoc)), ""
		}
		return uiMessage(uiLang, "ref.status.publishing"), ""
	case domain.PostStatusDraft:
		return uiMessage(uiLang, "ref.status.draft"), "warn"
	case domain.PostStatusFailed:
		return uiMessage(uiLang, "ref.status.failed"), "danger"
	case domain.PostStatusCanceled:
		return uiMessage(uiLang, "ref.status.canceled"), "danger"
	default:
		return strings.TrimSpace(string(post.Status)), ""
	}
}

func formatReferenceTimeLabel(t time.Time, uiLoc *time.Location) string {
	if t.IsZero() {
		return ""
	}
	if uiLoc != nil {
		t = t.In(uiLoc)
	}
	return t.Format("2006-01-02 15:04")
}

func compactReferencePreview(raw string, maxRunes int) string {
	compact := strings.Join(strings.Fields(raw), " ")
	if compact == "" || maxRunes <= 0 {
		return compact
	}
	if utf8.RuneCountInString(compact) <= maxRunes {
		return compact
	}
	runes := []rune(compact)
	cutoff := maxRunes - 3
	if cutoff < 1 {
		cutoff = maxRunes
	}
	return strings.TrimSpace(string(runes[:cutoff])) + "..."
}

func buildCreateReferenceCandidates(
	posts []domain.Post,
	excludeRootID string,
	pinTargetID string,
	accountLabelFor func(string) string,
	uiLang string,
	uiLoc *time.Location,
) []createReferenceCandidate {
	excludeRootID = strings.TrimSpace(excludeRootID)
	pinTargetID = strings.TrimSpace(pinTargetID)
	seen := make(map[string]struct{}, len(posts))
	sortable := make([]domain.Post, 0, len(posts))
	for _, post := range posts {
		id := strings.TrimSpace(post.ID)
		if id == "" {
			continue
		}
		if excludeRootID != "" && (id == excludeRootID || postThreadRootID(post) == excludeRootID) {
			continue
		}
		if post.ThreadPosition > 1 && id != pinTargetID {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		sortable = append(sortable, post)
	}

	statusRank := func(status domain.PostStatus) int {
		switch status {
		case domain.PostStatusScheduled:
			return 0
		case domain.PostStatusPublishing:
			return 1
		case domain.PostStatusPublished:
			return 2
		case domain.PostStatusDraft:
			return 3
		default:
			return 4
		}
	}
	sort.SliceStable(sortable, func(i, j int) bool {
		ri, rj := statusRank(sortable[i].Status), statusRank(sortable[j].Status)
		if ri != rj {
			return ri < rj
		}
		switch sortable[i].Status {
		case domain.PostStatusScheduled, domain.PostStatusPublishing:
			if !sortable[i].ScheduledAt.Equal(sortable[j].ScheduledAt) {
				return sortable[i].ScheduledAt.Before(sortable[j].ScheduledAt)
			}
		case domain.PostStatusPublished:
			if sortable[i].PublishedAt != nil && sortable[j].PublishedAt != nil && !sortable[i].PublishedAt.Equal(*sortable[j].PublishedAt) {
				return sortable[i].PublishedAt.After(*sortable[j].PublishedAt)
			}
			if !sortable[i].ScheduledAt.Equal(sortable[j].ScheduledAt) {
				return sortable[i].ScheduledAt.After(sortable[j].ScheduledAt)
			}
		}
		if !sortable[i].UpdatedAt.Equal(sortable[j].UpdatedAt) {
			return sortable[i].UpdatedAt.After(sortable[j].UpdatedAt)
		}
		return strings.TrimSpace(sortable[i].ID) < strings.TrimSpace(sortable[j].ID)
	})

	out := make([]createReferenceCandidate, 0, len(sortable))
	for _, post := range sortable {
		accountLabel := ""
		if accountLabelFor != nil {
			accountLabel = strings.TrimSpace(accountLabelFor(post.AccountID))
		}
		if accountLabel == "" {
			accountLabel = strings.TrimSpace(post.AccountID)
		}
		statusText, _ := formatReferenceStatus(post, uiLang, uiLoc)
		scheduledISO := ""
		scheduledLabel := ""
		if !post.ScheduledAt.IsZero() {
			scheduledISO = post.ScheduledAt.UTC().Format(time.RFC3339)
			scheduledLabel = formatReferenceTimeLabel(post.ScheduledAt, uiLoc)
		}
		preview := compactReferencePreview(post.Text, 96)
		if preview == "" {
			preview = post.ID
		}
		publishedURL := ""
		if post.Status == domain.PostStatusPublished {
			publishedURL = strings.TrimSpace(ptrStringValue(post.PublishedURL))
		}
		out = append(out, createReferenceCandidate{
			ID:             strings.TrimSpace(post.ID),
			AccountID:      strings.TrimSpace(post.AccountID),
			AccountLabel:   accountLabel,
			Platform:       strings.ToLower(strings.TrimSpace(string(post.Platform))),
			Status:         strings.TrimSpace(string(post.Status)),
			StatusText:     statusText,
			ScheduledAt:    scheduledISO,
			ScheduledLabel: scheduledLabel,
			TextPreview:    preview,
			PublishedURL:   publishedURL,
		})
	}
	return out
}
