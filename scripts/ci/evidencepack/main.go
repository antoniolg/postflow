package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const Marker = "<!-- postflow-evidence-pack -->"

type RiskTier string

const (
	TierLow    RiskTier = "LOW"
	TierMedium RiskTier = "MEDIUM"
	TierHigh   RiskTier = "HIGH"
)

type CheckResult struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	DurationMs int64  `json:"durationMs"`
}

type FileChange struct {
	Path      string   `json:"path"`
	Added     int      `json:"added"`
	Deleted   int      `json:"deleted"`
	Tier      RiskTier `json:"tier"`
	Reason    string   `json:"reason"`
	Checklist string   `json:"checklist,omitempty"`
}

type EvidencePack struct {
	PRNumber     string        `json:"prNumber,omitempty"`
	BaseRef      string        `json:"baseRef"`
	HeadSHA      string        `json:"headSha"`
	Tier         RiskTier      `json:"tier"`
	FilesChanged int           `json:"filesChanged"`
	TotalAdded   int           `json:"totalAdded"`
	TotalDeleted int           `json:"totalDeleted"`
	Files        []FileChange  `json:"files"`
	Checks       []CheckResult `json:"checks"`
	Checklist    []string      `json:"checklist"`
}

func tierRank(t RiskTier) int {
	switch t {
	case TierHigh:
		return 3
	case TierMedium:
		return 2
	default:
		return 1
	}
}

func tierBadge(t RiskTier) string {
	switch t {
	case TierHigh:
		return "🔴 **HIGH** (revisión humana profunda obligatoria — nunca auto-merge)"
	case TierMedium:
		return "🟡 **MEDIUM** (revisión humana estándar)"
	default:
		return "🟢 **LOW** (revisión rápida)"
	}
}

// ClassifyPath applies PostFlow's domain risk policy to a repository-relative path.
func ClassifyPath(filePath string) (RiskTier, string, string) {
	p := filepath.ToSlash(strings.TrimSpace(filePath))
	base := path.Base(p)
	lowerBase := strings.ToLower(base)

	// LOW: tests and docs (evaluated before directory fallbacks, except workflows/secure).
	if strings.HasSuffix(p, "_test.go") {
		return TierLow, "tests unitarios o de integración", ""
	}
	if strings.HasPrefix(p, "docs/") || base == "README.md" || strings.HasSuffix(lowerBase, ".md") {
		return TierLow, "documentación", ""
	}

	// HIGH: CI/CD, crypto/secrets, auth/OAuth, DB/migrations, background publisher worker, deploy/backup.
	if strings.HasPrefix(p, ".github/workflows/") {
		return TierHigh, "CI/CD y permisos de pipelines", "Verificar `permissions:` mínimos, aislamiento de secretos y Actions fijadas por SHA."
	}
	if strings.HasPrefix(p, "internal/secure/") {
		return TierHigh, "cifrado AES-GCM de credenciales", "Confirmar que no se debilitan claves, nonces ni el manejo de secretos."
	}
	if strings.HasPrefix(p, "internal/api/") &&
		(strings.Contains(lowerBase, "auth") || strings.Contains(lowerBase, "oauth") || lowerBase == "middleware.go") {
		return TierHigh, "autenticación, OAuth o middleware HTTP", "Validar control de acceso, manejo de tokens/sesiones y pruebas de seguridad."
	}
	if strings.HasPrefix(p, "internal/db/") {
		return TierHigh, "esquema SQLite, migraciones y persistencia", "Confirmar migración versionada no destructiva y backup previo en arranque."
	}
	if strings.HasPrefix(p, "internal/worker/") {
		return TierHigh, "worker de publicación externa y descifrado", "Comprobar idempotencia, reintentos/DLQ y descifrado seguro de credenciales."
	}
	if p == "Dockerfile" || p == "docker-compose.yml" || p == "scripts/backup.sh" || p == "scripts/restore.sh" {
		return TierHigh, "despliegue, contenedor o backup/restore", "Verificar superficie expuesta, variables de entorno y seguridad de copias."
	}

	// MEDIUM: platform adapters, API/MCP/UI handlers, CLI, application, domain, Go dependencies.
	if strings.HasPrefix(p, "internal/postflow/") {
		return TierMedium, "adaptadores de plataformas (X / LinkedIn / Meta)", "Comprobar paridad de errores y límites de la plataforma externa."
	}
	if strings.HasPrefix(p, "internal/api/") || strings.HasPrefix(p, "internal/cli/") || strings.HasPrefix(p, "cmd/") {
		return TierMedium, "adaptadores HTTP / MCP / UI / CLI", "Confirmar paridad API/MCP/CLI y cobertura de tests."
	}
	if strings.HasPrefix(p, "internal/application/") || strings.HasPrefix(p, "internal/domain/") {
		return TierMedium, "capa de aplicación o dominio", "Validar reglas de negocio y que no haya acoplamiento a transporte."
	}
	if p == "go.mod" || p == "go.sum" {
		return TierMedium, "dependencias Go", "Revisar nuevas dependencias y resultado de `govulncheck`."
	}

	return TierMedium, "código o configuración del proyecto", ""
}

func ParseNumstat(raw string) []FileChange {
	var out []FileChange
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) != 3 {
			continue
		}
		added, _ := strconv.Atoi(parts[0])
		deleted, _ := strconv.Atoi(parts[1])
		fp := parts[2]
		tier, reason, checklist := ClassifyPath(fp)
		out = append(out, FileChange{
			Path:      fp,
			Added:     added,
			Deleted:   deleted,
			Tier:      tier,
			Reason:    reason,
			Checklist: checklist,
		})
	}
	return out
}

func BuildPack(baseRef, headSHA, prNumber string, files []FileChange, checks []CheckResult) EvidencePack {
	pack := EvidencePack{
		PRNumber:     prNumber,
		BaseRef:      baseRef,
		HeadSHA:      headSHA,
		Tier:         TierLow,
		FilesChanged: len(files),
		Files:        files,
		Checks:       checks,
	}

	seenChecklist := map[string]bool{}
	for _, f := range files {
		pack.TotalAdded += f.Added
		pack.TotalDeleted += f.Deleted
		if tierRank(f.Tier) > tierRank(pack.Tier) {
			pack.Tier = f.Tier
		}
		if f.Checklist != "" && !seenChecklist[f.Checklist] {
			seenChecklist[f.Checklist] = true
			pack.Checklist = append(pack.Checklist, f.Checklist)
		}
	}
	sort.Strings(pack.Checklist)
	return pack
}

func formatDuration(ms int64) string {
	if ms < 1000 {
		return fmt.Sprintf("%d ms", ms)
	}
	secs := float64(ms) / 1000.0
	return strings.ReplaceAll(fmt.Sprintf("%.1f s", secs), ".", ",")
}

func RenderMarkdown(pack EvidencePack) string {
	var b strings.Builder
	b.WriteString(Marker + "\n")
	b.WriteString("## PR Evidence Pack\n\n")
	b.WriteString(fmt.Sprintf("- **Tier de riesgo:** %s\n", tierBadge(pack.Tier)))
	b.WriteString(fmt.Sprintf("- **Commit evaluado:** `%s` (base: `%s`)\n", pack.HeadSHA, pack.BaseRef))
	b.WriteString(fmt.Sprintf("- **Alcance:** %d archivo(s) · `+%d` / `-%d` líneas\n", pack.FilesChanged, pack.TotalAdded, pack.TotalDeleted))

	if len(pack.Checks) > 0 {
		b.WriteString("\n### Verificaciones deterministas\n\n")
		b.WriteString("| Check | Estado | Duración |\n")
		b.WriteString("|---|---|---:|\n")
		for _, c := range pack.Checks {
			icon := "✅ passed"
			if c.Status != "passed" {
				icon = "❌ failed"
			}
			b.WriteString(fmt.Sprintf("| `%s` | %s | %s |\n", c.Name, icon, formatDuration(c.DurationMs)))
		}
	}

	var highFiles []FileChange
	for _, f := range pack.Files {
		if f.Tier == TierHigh {
			highFiles = append(highFiles, f)
		}
	}
	if len(highFiles) > 0 {
		b.WriteString("\n### Rutas críticas tocadas (HIGH)\n\n")
		for _, f := range highFiles {
			b.WriteString(fmt.Sprintf("- `%s` — %s (`+%d` / `-%d`)\n", f.Path, f.Reason, f.Added, f.Deleted))
		}
	}

	if len(pack.Checklist) > 0 {
		b.WriteString("\n### Checklist para el revisor\n\n")
		for _, item := range pack.Checklist {
			b.WriteString(fmt.Sprintf("- [ ] %s\n", item))
		}
	}

	return b.String()
}

func runGit(args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	var out, stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

func main() {
	baseRef := flag.String("base", "origin/main", "Base git ref")
	headRef := flag.String("head", "HEAD", "Head git ref")
	prNumber := flag.String("pr-number", "", "Pull request number")
	checksJSON := flag.String("checks-json", "", "Path to JSON array of CheckResult")
	outMD := flag.String("out-md", "", "Output path for Markdown evidence pack")
	outJSON := flag.String("out-json", "", "Output path for JSON evidence pack")
	flag.Parse()

	if err := run(*baseRef, *headRef, *prNumber, *checksJSON, *outMD, *outJSON); err != nil {
		fmt.Fprintf(os.Stderr, "evidencepack error: %v\n", err)
		os.Exit(1)
	}
}

func run(baseRef, headRef, prNumber, checksJSON, outMD, outJSON string) error {
	headSHA, err := runGit("rev-parse", "--short=12", headRef)
	if err != nil {
		return err
	}
	numstat, err := runGit("diff", "--numstat", fmt.Sprintf("%s...%s", baseRef, headRef))
	if err != nil {
		return err
	}

	var checks []CheckResult
	if checksJSON != "" {
		raw, err := os.ReadFile(checksJSON)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("read checks json: %w", err)
		}
		if len(bytes.TrimSpace(raw)) > 0 {
			if err := json.Unmarshal(raw, &checks); err != nil {
				return fmt.Errorf("parse checks json: %w", err)
			}
		}
	}

	files := ParseNumstat(numstat)
	pack := BuildPack(baseRef, headSHA, prNumber, files, checks)
	md := RenderMarkdown(pack)

	if outMD != "" {
		if err := os.MkdirAll(filepath.Dir(outMD), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(outMD, []byte(md), 0o644); err != nil {
			return err
		}
	} else {
		fmt.Print(md)
	}

	if outJSON != "" {
		if err := os.MkdirAll(filepath.Dir(outJSON), 0o755); err != nil {
			return err
		}
		payload, err := json.MarshalIndent(pack, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(outJSON, append(payload, '\n'), 0o644); err != nil {
			return err
		}
	}
	return nil
}
