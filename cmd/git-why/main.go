package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"

	"github.com/J-1000/git-why/internal/app"
	"github.com/J-1000/git-why/internal/llm"
	"github.com/J-1000/git-why/internal/mcp"
	"github.com/J-1000/git-why/internal/ui"
)

// Populated at build time via -ldflags.
var (
	version = "0.1.0-dev"
	commit  = "local"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if len(args) == 0 {
		printUsage()
		return 0
	}

	switch args[0] {
	case "-h", "--help", "help":
		printUsage()
		return 0
	case "-v", "--version", "version":
		fmt.Printf("git-why %s (%s, %s/%s)\n", version, commit, runtime.GOOS, runtime.GOARCH)
		return 0
	case "models":
		return runModels(ctx, args[1:])
	case "mcp":
		return runMCP(ctx)
	}

	return runExplain(ctx, args)
}

func runExplain(ctx context.Context, rawArgs []string) int {
	fs := flag.NewFlagSet("git-why", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = printUsage

	var (
		rev        = fs.String("rev", "", "Git revision to inspect (commit, branch, or tag; default HEAD)")
		deep       = fs.Bool("deep", false, "Trace deeper line evolution history")
		maxCommits = fs.Int("max-commits", 10, "Maximum number of commits to include in forensic analysis")
		provider   = fs.String("provider", "", "LLM provider: ollama (default), openai, anthropic")
		model      = fs.String("model", "", "Model name (default: auto-detect best local Ollama model)")
		baseURL    = fs.String("base-url", "", "Custom LLM API base URL (e.g. OLLAMA_HOST or OpenRouter URL)")
		format     = fs.String("format", "terminal", "Output format: terminal, markdown (md), json")
		noAI       = fs.Bool("no-ai", false, "Skip LLM synthesis and output pure Git/GitHub forensics")
		noGitHub   = fs.Bool("no-github", false, "Skip GitHub API PR/issue enrichment (100% offline)")
		noColor    = fs.Bool("no-color", false, "Disable ANSI colors in terminal output")
		showCode   = fs.Bool("code", true, "Include target code snippet in terminal output")
	)

	// Reorder arguments so flags work both before and after the positional target
	// (e.g., `git why src/auth.go:42 --deep --no-ai`).
	reordered := reorderFlagsFirst(rawArgs, map[string]bool{
		"deep": true, "no-ai": true, "no-github": true, "no-color": true, "code": true,
		"h": true, "help": true,
	})
	if err := fs.Parse(reordered); err != nil {
		return 2
	}

	pos := fs.Args()
	if len(pos) == 0 {
		fmt.Fprintln(os.Stderr, "error: missing target (e.g. `git why path/to/file.go:42`)")
		fmt.Fprintln(os.Stderr, "Run `git why --help` for usage.")
		return 2
	}

	outFormat := strings.ToLower(strings.TrimSpace(*format))
	switch outFormat {
	case "terminal", "term", "text", "markdown", "md", "json":
	default:
		fmt.Fprintf(os.Stderr, "error: unsupported --format %q (use terminal, markdown, or json)\n", *format)
		return 2
	}

	spinner := ui.NewSpinner(os.Stderr, ui.IsTTY(os.Stderr) && !*noColor, "Starting git-why...")

	engine := app.NewEngine()
	report, err := engine.Analyze(ctx, app.Request{
		Target:     pos[0],
		Rev:        *rev,
		Deep:       *deep,
		MaxCommits: *maxCommits,
		NoGitHub:   *noGitHub,
		NoAI:       *noAI,
		Provider:   *provider,
		Model:      *model,
		BaseURL:    *baseURL,
	}, spinner.Update)

	spinner.Stop()

	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}

	switch outFormat {
	case "json":
		out, err := ui.RenderJSON(report)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		fmt.Print(out)
	case "markdown", "md":
		fmt.Print(ui.RenderMarkdown(report))
	default:
		useColor := ui.ShouldUseColor(*noColor, os.Stdout)
		fmt.Print(ui.RenderTerminal(report, useColor, *showCode))
	}

	return 0
}

func runModels(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("git-why models", flag.ContinueOnError)
	host := fs.String("host", "", "Ollama host URL (defaults to OLLAMA_HOST or http://localhost:11434)")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	resolved := llm.ResolveOllamaHost(*host)
	models, err := llm.ListOllamaModels(ctx, resolved)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}

	if len(models) == 0 {
		fmt.Printf("Ollama is reachable at %s, but no models are installed yet.\n", resolved)
		fmt.Println("Recommended models to pull:")
		fmt.Println("  ollama pull qwen2.5-coder:7b")
		fmt.Println("  ollama pull llama3.2")
		return 0
	}

	best := llm.PickBestOllamaModel(models)
	fmt.Printf("Installed Ollama models (%s):\n\n", resolved)
	for _, m := range models {
		marker := "  "
		note := ""
		if m.Name == best {
			marker = "* "
			note = "  (auto-selected default)"
		}
		sizeGB := float64(m.Size) / (1024 * 1024 * 1024)
		fmt.Printf("%s%-30s %5.1f GB%s\n", marker, m.Name, sizeGB, note)
	}
	return 0
}

func runMCP(ctx context.Context) int {
	srv := &mcp.Server{
		Engine:  app.NewEngine(),
		Version: version,
	}
	if err := srv.Serve(ctx, os.Stdin, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "mcp server error: %v\n", err)
		return 1
	}
	return 0
}

// reorderFlagsFirst moves flag tokens ahead of positional arguments so Go's stdlib
// flag parser accepts flags placed after the target (e.g. `git why file.go:42 --deep`).
func reorderFlagsFirst(args []string, boolFlags map[string]bool) []string {
	var flagsPart, posPart []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			posPart = append(posPart, args[i:]...)
			break
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			flagsPart = append(flagsPart, a)
			if !strings.Contains(a, "=") {
				name := strings.TrimLeft(a, "-")
				if !boolFlags[name] && i+1 < len(args) {
					i++
					flagsPart = append(flagsPart, args[i])
				}
			}
		} else {
			posPart = append(posPart, a)
		}
	}
	return append(flagsPart, posPart...)
}

func printUsage() {
	fmt.Print(`git-why — AI-powered Git archaeologist. Ask why any line, range, or function exists.

USAGE:
  git why <target> [flags]
  git why models [--host URL]
  git why mcp
  git why version

TARGETS:
  path/to/file.go              Whole-file history & purpose
  path/to/file.go:42           Single line + surrounding context
  path/to/file.go:42-68        Explicit line range (or 42,+10)
  path/to/file.go:FuncName     Trace a function/symbol across its evolution

FLAGS:
  --deep                       Trace deeper evolution history (past refactors)
  --max-commits N              Max commits in dossier (default: 10)
  --rev REF                    Inspect at a specific commit, branch, or tag
  --provider NAME              LLM provider: ollama (default), openai, anthropic
  --model NAME                 Model override (auto-detects best Ollama model by default)
  --base-url URL               Custom API base URL (Ollama, OpenRouter, LM Studio, etc.)
  --format FMT                 Output format: terminal (default), markdown, json
  --no-ai                      Pure Git + GitHub forensics without calling an LLM
  --no-github                  Skip GitHub PR/issue enrichment (100% offline)
  --no-color                   Disable ANSI colors
  --code=false                 Hide target code snippet in terminal output

ENVIRONMENT:
  OLLAMA_HOST                  Ollama server URL (default: http://localhost:11434)
  GIT_WHY_PROVIDER             Default provider override
  GIT_WHY_MODEL                Default model override
  GITHUB_TOKEN / GH_TOKEN      Optional token for private repos & higher GitHub rate limits
  OPENAI_API_KEY               API key for --provider openai
  OPENAI_BASE_URL              Custom base URL for OpenAI-compatible APIs
  ANTHROPIC_API_KEY            API key for --provider anthropic

EXAMPLES:
  git why internal/auth.go:42
  git why internal/auth.go:VerifyToken --deep
  git why cmd/server.go:10-40 --model qwen2.5-coder:7b
  git why src/billing.ts:88 --no-ai --format markdown
  git why mcp
`)
}
