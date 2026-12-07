Read when: looking up the selected PostFlow command or its flags

Resolve command paths and bare `scripts/`, `assets/`, `resources/`, and `references/` paths from this skill directory, not from this reference directory. Preserve the operation's authorization and verification requirements.

## Core Commands

For inspection commands, use `--json` by default so states, ids, and timestamps are unambiguous. This applies especially to `schedule list`, `drafts list`, and any status lookup. Only fall back to human-readable output if the user explicitly wants it.

List schedule:

```bash
go run ./cmd/postflow --json schedule list \
  --from 2026-03-01T00:00:00Z \
  --to 2026-03-31T23:59:59Z

go run ./cmd/postflow --json schedule list \
  --view posts \
  --from 2026-03-01T00:00:00Z \
  --to 2026-03-31T23:59:59Z
```

Create a scheduled post:

```bash
go run ./cmd/postflow posts create \
  --account-id acc_xxx \
  --text "New launch post" \
  --scheduled-at 2026-03-10T09:00:00Z \
  --idempotency-key launch-2026-03-10
```

Create a scheduled post with media:

```bash
go run ./cmd/postflow media upload --file /path/to/card.jpg --kind image

go run ./cmd/postflow posts create \
  --account-id acc_xxx \
  --text "New launch post" \
  --media-id med_xxx \
  --scheduled-at 2026-03-10T09:00:00Z \
  --idempotency-key launch-2026-03-10
```

Create a multi-step post (root + follow-up/comment):

```bash
go run ./cmd/postflow posts create \
  --account-id acc_xxx \
  --segments-json '[{"text":"root post","media_ids":["med_x"]},{"text":"follow-up link https://example.com"}]' \
  --scheduled-at 2026-03-10T09:00:00Z \
  --idempotency-key launch-2026-03-10-thread
```

Create a scheduled cross-account reply (X supports media; LinkedIn/Facebook/Instagram publish as comments without media):

```bash
go run ./cmd/postflow posts create \
  --account-id acc_b \
  --text "Chart breakdown from our run" \
  --media-id med_chart \
  --scheduled-at 2026-03-10T11:20:00Z \
  --reply-to-post-id pst_target
```

Create a multi-segment cross-account quote post (X only; segment 1 quotes the target, segment 2 follows up):

```bash
go run ./cmd/postflow posts create \
  --account-id acc_a \
  --segments-json '[{"text":"Why this matters"},{"text":"Details in https://example.com"}]' \
  --scheduled-at 2026-03-10T10:15:00Z \
  --quote-post-id pst_target
```

Validate payload without persisting:

```bash
go run ./cmd/postflow posts validate \
  --account-id acc_xxx \
  --text "Check this content" \
  --scheduled-at 2026-03-10T09:00:00Z
```

Validate a multi-step post:

```bash
go run ./cmd/postflow posts validate \
  --account-id acc_xxx \
  --segments-json '[{"text":"root post"},{"text":"follow-up link https://example.com"}]' \
  --scheduled-at 2026-03-10T09:00:00Z
```

Validate a cross-account reply (checks platform match, reference cycles, and timing warnings):

```bash
go run ./cmd/postflow posts validate \
  --account-id acc_b \
  --text "Follow-up take" \
  --scheduled-at 2026-03-10T11:20:00Z \
  --reply-to-post-id pst_target
```

Edit a scheduled post:

```bash
go run ./cmd/postflow posts edit \
  --id pst_xxx \
  --text "Updated post text" \
  --intent schedule \
  --scheduled-at 2026-03-10T09:30:00Z
```

Replace a scheduled post with multi-step segments:

```bash
go run ./cmd/postflow posts edit \
  --id pst_xxx \
  --segments-json '[{"text":"root updated"},{"text":"follow-up updated"}]' \
  --intent schedule \
  --scheduled-at 2026-03-10T09:30:00Z
```

Detach an existing `reply_to_post_id` or `quote_post_id` on an editable post:

```bash
go run ./cmd/postflow posts edit \
  --id pst_xxx \
  --text "Standalone post copy" \
  --clear-reference
```

Inspect and requeue dead letters:

```bash
go run ./cmd/postflow dlq list --limit 50
go run ./cmd/postflow dlq requeue --id dlq_xxx
```

Clean up media that no pending post uses (published or canceled posts, or no post). Deletion is permanent, so preview first:

```bash
go run ./cmd/postflow media prune --dry-run
go run ./cmd/postflow media prune
```

Find the URN to mention a LinkedIn member: someone mentions the person by hand in a post published as a connected LinkedIn page, then read the mentions in that page's latest posts. Use the `urn` from the output in `@[Name](urn)`:

```bash
go run ./cmd/postflow --json linkedin mentions --account-id acc_page --limit 20
```
