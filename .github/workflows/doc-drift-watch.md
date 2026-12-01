---
description: Detect documentation drift between PostFlow HTTP/MCP/CLI surfaces and README/docs
on:
  workflow_dispatch:
permissions:
  contents: read
engine:
  id: codex
  api-target: ${{ vars.INFERENCE_HOST }}
  env:
    OPENAI_BASE_URL: ${{ vars.INFERENCE_BASE_URL }}
  config: |
    model_context_window = 1048576
model: ${{ vars.INFERENCE_MODEL }}
max-turns: 20
network:
  allowed:
    - defaults
safe-outputs:
  create-issue:
    github-app:
      app-id: ${{ vars.AGENT_APP_ID }}
      private-key: ${{ secrets.AGENT_APP_PRIVATE_KEY }}
    title-prefix: "[doc-drift] "
    labels: [documentation]
    max: 1
---

# PostFlow Surface & Documentation Drift Check

Inspect the repository in read-only mode to detect undocumented HTTP routes, MCP tools, or CLI commands compared against `README.md` and `docs/architecture.md`.

## Scope

1. Compare HTTP routes registered in `internal/api/` against `README.md`.
2. Compare MCP tools registered in `internal/api/mcp*.go` against `README.md`.
3. Compare CLI subcommands in `internal/cli/` against `README.md` and `docs/architecture.md`.

## Instructions

- Extract routes, MCP tool names, and CLI commands in a **single** shell command (e.g., `grep -rnE 'HandleFunc|AddTool|case "[a-z-]+":' internal/api internal/cli`) instead of opening files one by one.
- Read `README.md` and `docs/architecture.md` and verify whether each public HTTP route, MCP tool, or CLI command is accurately documented.
- Ignore internal test files (`*_test.go`) and purely internal helper routes/assets.
- If **no drift** is found, do **not** create an issue (finish cleanly with `noop`).
- If drift **is** found, call `create_issue` **once** with:
  - A concise title summarizing the affected surface(s).
  - A Markdown table listing each missing or mismatched item (`Surface`, `Code location`, `Doc file`, `Observed drift`).
- Do not modify files or suggest unrelated refactors.
