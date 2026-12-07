package archaeology

import (
	"strings"
	"testing"
	"time"

	gitpkg "github.com/J-1000/git-why/internal/git"
	"github.com/J-1000/git-why/internal/target"
)

func TestParseAnalysisVariants(t *testing.T) {
	t.Run("strips think tags and markdown fences", func(t *testing.T) {
		raw := `<think>
Let me inspect the commit timestamps and PR #42.
</think>
` + "```json\n" + `{
  "tldr": "Rejects legacy padded tokens to prevent an auth bypass.",
  "origin": "Introduced in a1b2c3d and hardened in d4e5f6a (#42).",
  "evolution": [
    {"commit": "d4e5f6a", "date": "2025-03-15", "pr": "#42", "impact": "Blocked LEGACY_PAD tokens."}
  ],
  "design_decisions": ["Must stay until v1 tokens expire."],
  "risk_level": "high",
  "risk_explanation": "Removing this re-opens #41 auth bypass.",
  "confidence": "high"
}
` + "```"

		got := ParseAnalysis(raw)
		if got.RawFallback != "" {
			t.Fatalf("expected structured JSON parse, got fallback: %q", got.RawFallback)
		}
		if got.RiskLevel != "HIGH" || got.Confidence != "HIGH" {
			t.Fatalf("expected normalized HIGH/HIGH, got %s/%s", got.RiskLevel, got.Confidence)
		}
		if len(got.Evolution) != 1 || got.Evolution[0].PR != "#42" {
			t.Fatalf("unexpected evolution: %+v", got.Evolution)
		}
	})

	t.Run("graceful fallback for prose", func(t *testing.T) {
		got := ParseAnalysis("This code was added to handle a timeout bug on older kernels.")
		if got.RawFallback == "" {
			t.Fatal("expected RawFallback to be populated for non-JSON output")
		}
		if got.RiskLevel != "UNKNOWN" {
			t.Fatalf("expected UNKNOWN risk level, got %s", got.RiskLevel)
		}
	})
}

func TestBuildUserPromptIncludesOriginAndNoise(t *testing.T) {
	ev := &gitpkg.Evidence{
		Repo: gitpkg.RepoInfo{
			RelPath:     "auth.go",
			GitHubOwner: "acme",
			GitHubRepo:  "auth",
		},
		Target: target.Spec{
			Path:      "auth.go",
			Kind:      target.KindLine,
			StartLine: 5,
			EndLine:   5,
		},
		Rev:          "HEAD",
		Snippet:      "> 5 | if tok == \"\" { return false }",
		SnippetStart: 5,
		SnippetEnd:   5,
		Commits: []gitpkg.Commit{
			{
				ShortSHA: "111aaaa",
				Author:   "Ada",
				Date:     time.Date(2025, 1, 10, 0, 0, 0, 0, time.UTC),
				Subject:  "feat: initial verifier",
				Diff:     "+if tok == \"\" { return false }",
			},
			{
				ShortSHA:    "222bbbb",
				Author:      "Bob",
				Date:        time.Date(2025, 2, 10, 0, 0, 0, 0, time.UTC),
				Subject:     "style: gofmt",
				IsNoise:     true,
				NoiseReason: "formatting/lint commit (gofmt)",
				Diff:        "huge formatting diff that should be omitted",
			},
		},
	}

	prompt := BuildUserPrompt(ev, nil, 8000)
	if !strings.Contains(prompt, "[ORIGIN]") {
		t.Fatalf("expected [ORIGIN] marker in prompt:\n%s", prompt)
	}
	if !strings.Contains(prompt, "[NOISE:") {
		t.Fatalf("expected [NOISE:] marker in prompt:\n%s", prompt)
	}
	if strings.Contains(prompt, "huge formatting diff") {
		t.Fatalf("expected noise commit diff to be omitted from prompt")
	}
}
