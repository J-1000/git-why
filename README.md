# git-why

> **AI-powered Git archaeologist.** `git blame` tells you *who* ran `gofmt`. **`git why`** tells you *why the code actually exists*.

[![Go](https://img.shields.io/badge/Go-1.25+-00ADD8?logo=go&logoColor=white)](https://go.dev)
[![Zero Dependencies](https://img.shields.io/badge/dependencies-zero-brightgreen)](#)
[![Local-First](https://img.shields.io/badge/LLM-Ollama%20%7C%20OpenAI%20%7C%20Anthropic-blueviolet)](#llm-providers)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

Point `git why` at any **file**, **line**, **line range**, or **function name**. It excavates `git blame` + `git log -L` line-evolution history, filters out formatting/lint noise, optionally enriches commits with linked GitHub PRs and review comments, and synthesizes a concise, cited explanation—locally via **Ollama** by default.

---

## Example Output

```text
╭──────────────────────────────────────────────────────────────────╮
│ git-why  internal/auth/verify.go:42-55
│ branch main  •  4 commit(s)  •  2 PR/issue(s)  •  ollama/qwen2.5-coder:7b
╰──────────────────────────────────────────────────────────────────╯

TL;DR
  Rejects legacy padded tokens ("LEGACY_PAD") to close an authentication
  bypass discovered in v1 mobile clients (#41 / #42).

ORIGIN
  Introduced in a1b2c3d (2025-01-10) as a basic length check, then hardened
  in d4e5f6a (#42) after padded tokens slipped past length validation.

EVOLUTION TIMELINE
  ● a1b2c3d (2025-01-10)
  │   Added initial token verifier requiring length > 8.
  ● d4e5f6a (2025-03-15) #42
  │   Explicitly rejected LEGACY_PAD tokens and raised min length to 12.
  ● 9f8e7d6 (2025-05-01)
      Ignored formatting-only commit (gofmt) — no behavioral change.

CONSTRAINTS & DESIGN DECISIONS
  • Legacy mobile clients still emit padded sentinel tokens until v2 rollout.

REFACTOR RISK   HIGH    Confidence: HIGH
  Removing this check re-opens the #41 auth bypass for older mobile builds.
```

---

## Why `git-why`?

- **Native Git subcommand:** Install `git-why` on your `$PATH` and invoke it naturally as **`git why <target>`**.
- **Pierces refactoring & formatting noise:** Combines `git blame -w -M -C` with `git log -L` evolution tracing and automatically flags mechanical commits (`gofmt`, `prettier`, lint sweeps).
- **Trace functions, not just lines:** Run `git why internal/auth.go:VerifyToken` to trace a symbol's entire history.
- **Local-first & private by default:** Talks directly to your local **Ollama** instance and auto-selects the best installed coding/chat model (no API key required).
- **Optional GitHub PR & discussion context:** Concurrently fetches referenced PRs, issues, and human review comments (automatically strips bot spam; pass `--no-github` for 100% offline use).
- **Built-in MCP Server (`git why mcp`):** Give AI coding agents (Claude Desktop, Cursor, etc.) instant historical context before they refactor legacy code.
- **Zero third-party dependencies:** Pure Go standard library. Compiles into a single fast static binary.

---

## Installation

### From source (Go 1.25+)

```bash
go install github.com/J-1000/git-why/cmd/git-why@latest
```

Or clone and build locally:

```bash
git clone https://github.com/J-1000/git-why.git
cd git-why
make install
```

Once `git-why` is on your `$PATH` (typically `~/go/bin`), Git automatically discovers it so you can run `git why ...` in any repository.

---

## Quick Start (Local with Ollama)

1. Make sure [Ollama](https://ollama.com) is running and pull a local model:
   ```bash
   ollama pull qwen2.5-coder:7b   # or llama3.2, gemma3, deepseek-r1
   ```
2. Verify which model `git-why` will auto-select:
   ```bash
   git why models
   ```
3. Run archaeology on any file, line, range, or symbol:
   ```bash
   git why internal/auth.go:42
   git why internal/auth.go:42-68 --deep
   git why internal/auth.go:VerifyToken
   git why internal/auth.go
   ```

---

## Usage & Flags

```text
git why <target> [flags]

Targets:
  file.go              Whole-file history & purpose
  file.go:42           Single line + surrounding context
  file.go:42-68        Line range (also supports relative: file.go:42,+10)
  file.go:FuncName     Function / symbol evolution

Key Flags:
  --deep               Trace deeper evolution history
  --max-commits N      Cap commits in forensic dossier (default: 10)
  --rev REF            Inspect at a specific commit, branch, or tag
  --provider NAME      ollama (default), openai, anthropic
  --model NAME         Override model (default: auto-pick best Ollama model)
  --base-url URL       Custom endpoint (Ollama host, OpenRouter, LM Studio, vLLM)
  --format FMT         terminal (default), markdown (md), json
  --no-ai              Pure Git + GitHub forensics without an LLM call
  --no-github          Skip GitHub API lookups (100% offline)
  --no-color           Disable ANSI styling
```

### Pure Forensics Mode (No LLM Required)

```bash
git why cmd/server.go:10-40 --no-ai
git why cmd/server.go:10-40 --no-ai --format json
```

### LLM Providers

| Provider | How to use |
| :--- | :--- |
| **Ollama (default)** | Just run `git why <target>` (uses `OLLAMA_HOST`, default `http://localhost:11434`) |
| **OpenAI / OpenRouter / LM Studio** | `OPENAI_API_KEY=... git why <target> --provider openai --model gpt-4o-mini` (override endpoint with `--base-url` or `OPENAI_BASE_URL`) |
| **Anthropic (Claude)** | `ANTHROPIC_API_KEY=... git why <target> --provider anthropic --model claude-3-5-haiku-latest` |

Set `GITHUB_TOKEN` (or `GH_TOKEN`) to enrich private repositories and avoid GitHub's unauthenticated rate limit.

---

## MCP Server Mode

`git-why` includes a zero-dependency stdio [Model Context Protocol](https://modelcontextprotocol.io) server exposing the `git_why` tool. Add it to your MCP client config:

```json
{
  "mcpServers": {
    "git-why": {
      "command": "git-why",
      "args": ["mcp"]
    }
  }
}
```

> **Tip:** Coding agents can pass `"no_ai": true` to `git_why` to receive the raw, token-budgeted Git + GitHub forensic dossier directly without paying for a second LLM call.

---

## Architecture

```text
  git why file.go:42-68
           │
           ▼
   ┌───────────────┐
   │ Target Parser │  file | line | range | symbol
   └───────┬───────┘
           ▼
   ┌───────────────┐
   │ Git Forensics │  blame (-w -M -C) + log -L evolution + noise filter
   └───────┬───────┘
           ├──────────────────────────┐
           ▼                          ▼ (concurrent, optional)
   ┌───────────────┐         ┌────────────────┐
   │Context Builder│◄────────│ GitHub Enricher│  PRs, issues & human comments
   └───────┬───────┘         └────────────────┘
           ▼
   ┌───────────────┐
   │  LLM Layer    │  Ollama (default) │ OpenAI-compat │ Anthropic
   └───────┬───────┘
           ▼
   ┌───────────────┐
   │   Renderers   │  Terminal UI │ Markdown │ JSON │ MCP Server
   └───────────────┘
```

---

## Development

```bash
make test   # Run unit + real-Git integration tests with -race
make lint   # Run go vet & gofmt checks
make build  # Build ./bin/git-why
```

## License

[MIT](LICENSE)
