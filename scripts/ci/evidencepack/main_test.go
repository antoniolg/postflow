package main

import (
	"strings"
	"testing"
)

func TestClassifyPath(t *testing.T) {
	tests := []struct {
		path string
		want RiskTier
	}{
		// HIGH
		{".github/workflows/pr-evidence-pack.yml", TierHigh},
		{"internal/secure/aesgcm.go", TierHigh},
		{"internal/api/local_auth.go", TierHigh},
		{"internal/api/accounts_oauth.go", TierHigh},
		{"internal/api/middleware.go", TierHigh},
		{"internal/db/db_migrations.go", TierHigh},
		{"internal/worker/worker.go", TierHigh},
		{"Dockerfile", TierHigh},
		{"docker-compose.yml", TierHigh},
		{"scripts/backup.sh", TierHigh},
		{"scripts/restore.sh", TierHigh},
		// MEDIUM
		{"internal/postflow/linkedin.go", TierMedium},
		{"internal/api/posts_handlers.go", TierMedium},
		{"cmd/postflow-server/main.go", TierMedium},
		{"internal/domain/domain.go", TierMedium},
		{"go.mod", TierMedium},
		{"go.sum", TierMedium},
		// LOW
		{"docs/architecture.md", TierLow},
		{"README.md", TierLow},
		{"internal/worker/worker_test.go", TierLow},
		{"internal/secure/aesgcm_test.go", TierLow},
	}

	for _, tc := range tests {
		got, _, _ := ClassifyPath(tc.path)
		if got != tc.want {
			t.Errorf("ClassifyPath(%q) = %s, want %s", tc.path, got, tc.want)
		}
	}
}

func TestBuildPackAndRenderMarkdown(t *testing.T) {
	numstat := strings.Join([]string{
		"12\t3\tREADME.md",
		"45\t2\tinternal/postflow/linkedin.go",
		"18\t0\t.github/workflows/pr-evidence-pack.yml",
	}, "\n")

	files := ParseNumstat(numstat)
	if len(files) != 3 {
		t.Fatalf("expected 3 parsed files, got %d", len(files))
	}

	checks := []CheckResult{
		{Name: "gofmt", Status: "passed", DurationMs: 240},
		{Name: "go test ./...", Status: "passed", DurationMs: 4230},
	}

	pack := BuildPack("origin/main", "abc123def456", "18", files, checks)
	if pack.Tier != TierHigh {
		t.Fatalf("expected TierHigh, got %s", pack.Tier)
	}
	if pack.TotalAdded != 75 || pack.TotalDeleted != 5 {
		t.Fatalf("unexpected totals: +%d/-%d", pack.TotalAdded, pack.TotalDeleted)
	}

	md := RenderMarkdown(pack)
	firstLine := strings.SplitN(md, "\n", 2)[0]
	if firstLine != Marker {
		t.Fatalf("first line must be %q, got %q", Marker, firstLine)
	}
	for _, needle := range []string{
		"🔴 **HIGH**",
		"`abc123def456`",
		"`gofmt` | ✅ passed | 240 ms",
		"`go test ./...` | ✅ passed | 4,2 s",
		"`.github/workflows/pr-evidence-pack.yml`",
		"Checklist para el revisor",
	} {
		if !strings.Contains(md, needle) {
			t.Errorf("expected markdown to contain %q\n%s", needle, md)
		}
	}
}

func TestBuildPackLowOnly(t *testing.T) {
	files := ParseNumstat("10\t1\tdocs/architecture.md\n5\t0\tinternal/api/api_test.go\n")
	pack := BuildPack("origin/main", "111222333444", "", files, nil)
	if pack.Tier != TierLow {
		t.Fatalf("expected TierLow, got %s", pack.Tier)
	}
	md := RenderMarkdown(pack)
	if !strings.Contains(md, "🟢 **LOW**") {
		t.Errorf("expected LOW badge in markdown:\n%s", md)
	}
	if strings.Contains(md, "Rutas críticas tocadas") {
		t.Errorf("LOW pack should not contain HIGH section")
	}
}
