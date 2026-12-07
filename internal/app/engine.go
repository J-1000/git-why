package app

import (
	"context"
	"fmt"
	"time"

	"github.com/J-1000/git-why/internal/archaeology"
	gitpkg "github.com/J-1000/git-why/internal/git"
	"github.com/J-1000/git-why/internal/github"
	"github.com/J-1000/git-why/internal/llm"
	"github.com/J-1000/git-why/internal/target"
)

// Request configures a single git-why investigation.
type Request struct {
	Target     string
	WorkDir    string
	Rev        string
	Deep       bool
	MaxCommits int
	NoGitHub   bool
	NoAI       bool
	Provider   string
	Model      string
	BaseURL    string
	APIKey     string
	MaxChars   int
}

// Engine coordinates Git forensics, GitHub enrichment, and LLM synthesis.
type Engine struct {
	GitHubClient *github.Client
	LLMOverride  llm.Provider // optional, useful for testing
}

// NewEngine returns an Engine with default clients.
func NewEngine() *Engine {
	return &Engine{
		GitHubClient: github.NewClient(),
	}
}

// Analyze runs the full git-why pipeline and returns a structured Report.
func (e *Engine) Analyze(ctx context.Context, req Request, onStage func(string)) (*archaeology.Report, error) {
	notify := func(msg string) {
		if onStage != nil {
			onStage(msg)
		}
	}

	spec, err := target.Parse(req.Target)
	if err != nil {
		return nil, err
	}

	notify("Excavating Git history...")
	opts := gitpkg.DefaultOptions()
	opts.Rev = req.Rev
	opts.Deep = req.Deep
	if req.MaxCommits > 0 {
		opts.MaxCommits = req.MaxCommits
	}

	runner := gitpkg.NewRunner(req.WorkDir)
	evidence, err := runner.Collect(ctx, spec, opts)
	if err != nil {
		return nil, err
	}

	report := &archaeology.Report{
		Target:      evidence.Target,
		Repo:        evidence.Repo,
		Rev:         evidence.Rev,
		GeneratedAt: time.Now().UTC(),
		Evidence:    evidence,
	}

	// Optional GitHub PR/Issue enrichment.
	if !req.NoGitHub && evidence.Repo.GitHubOwner != "" && evidence.Repo.GitHubRepo != "" {
		notify("Fetching linked GitHub PRs & issues...")
		ghClient := e.GitHubClient
		if ghClient == nil {
			ghClient = github.NewClient()
		}
		prs, warnings := ghClient.Enrich(ctx, evidence.Repo.GitHubOwner, evidence.Repo.GitHubRepo, evidence.Commits, evidence.PRNumbers)
		report.PRs = prs
		report.Warnings = append(report.Warnings, warnings...)
	}

	if req.NoAI {
		return report, nil
	}

	provider := e.LLMOverride
	if provider == nil {
		notify("Connecting to LLM provider...")
		provider, err = llm.New(ctx, llm.Config{
			Provider: req.Provider,
			Model:    req.Model,
			BaseURL:  req.BaseURL,
			APIKey:   req.APIKey,
		})
		if err != nil {
			return nil, err
		}
	}

	report.Provider = provider.Name()
	report.Model = provider.Model()

	notify(fmt.Sprintf("Analyzing history with %s (%s)...", provider.Name(), provider.Model()))
	userPrompt := archaeology.BuildUserPrompt(evidence, report.PRs, req.MaxChars)
	rawResp, err := provider.Complete(ctx, archaeology.SystemPrompt, userPrompt)
	if err != nil {
		return nil, fmt.Errorf("LLM synthesis failed (%s/%s): %w", provider.Name(), provider.Model(), err)
	}

	report.Analysis = archaeology.ParseAnalysis(rawResp)
	return report, nil
}
