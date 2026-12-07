package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/J-1000/git-why/internal/target"
)

func TestParseGitHubRemote(t *testing.T) {
	tests := []struct {
		url   string
		owner string
		repo  string
		ok    bool
	}{
		{"git@github.com:octocat/hello-world.git", "octocat", "hello-world", true},
		{"https://github.com/octocat/hello-world.git", "octocat", "hello-world", true},
		{"https://github.com/octocat/hello-world", "octocat", "hello-world", true},
		{"ssh://git@github.com/octocat/hello-world.git", "octocat", "hello-world", true},
		{"https://gitlab.com/octocat/hello-world.git", "", "", false},
	}

	for _, tc := range tests {
		owner, repo, ok := ParseGitHubRemote(tc.url)
		if ok != tc.ok || owner != tc.owner || repo != tc.repo {
			t.Errorf("ParseGitHubRemote(%q) = (%q, %q, %v), want (%q, %q, %v)",
				tc.url, owner, repo, ok, tc.owner, tc.repo, tc.ok)
		}
	}
}

func TestExtractIssueRefs(t *testing.T) {
	got := ExtractIssueRefs("Fix token race (#42)\n\nCloses #17 and relates to #42 and #108.")
	want := []int{17, 42, 108}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ExtractIssueRefs() = %v, want %v", got, want)
	}
}

func TestCollectIntegration(t *testing.T) {
	dir := t.TempDir()
	runGit := func(env []string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), env...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}

	runGit(nil, "init", "-b", "main")
	runGit(nil, "config", "user.name", "Ada Lovelace")
	runGit(nil, "config", "user.email", "ada@example.com")
	runGit(nil, "remote", "add", "origin", "git@github.com:acme/auth-service.git")

	filePath := filepath.Join(dir, "auth.go")

	// Commit 1: Origin
	v1 := `package auth

func VerifyToken(tok string) bool {
	if tok == "" {
		return false
	}
	return len(tok) > 8
}
`
	if err := os.WriteFile(filePath, []byte(v1), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit([]string{"GIT_AUTHOR_DATE=2025-01-10T10:00:00Z", "GIT_COMMITTER_DATE=2025-01-10T10:00:00Z"}, "add", "auth.go")
	runGit([]string{"GIT_AUTHOR_DATE=2025-01-10T10:00:00Z", "GIT_COMMITTER_DATE=2025-01-10T10:00:00Z"},
		"commit", "-m", "feat: add initial token verifier")

	// Commit 2: Bugfix with PR ref
	v2 := `package auth

func VerifyToken(tok string) bool {
	// Reject legacy padding tokens that bypassed length check (see #42).
	if tok == "" || tok == "LEGACY_PAD" {
		return false
	}
	return len(tok) > 12
}
`
	if err := os.WriteFile(filePath, []byte(v2), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit([]string{"GIT_AUTHOR_DATE=2025-03-15T12:00:00Z", "GIT_COMMITTER_DATE=2025-03-15T12:00:00Z"}, "add", "auth.go")
	runGit([]string{"GIT_AUTHOR_DATE=2025-03-15T12:00:00Z", "GIT_COMMITTER_DATE=2025-03-15T12:00:00Z"},
		"commit", "-m", "fix: reject legacy padding token (#42)", "-m", "Fixes #41 where padded tokens slipped through.")

	// Commit 3: Formatting noise commit
	v3 := `package auth

func VerifyToken(tok string) bool {
	// Reject legacy padding tokens that bypassed length check (see #42).
	if tok == "" || tok == "LEGACY_PAD" {
		return false
	}

	return len(tok) > 12
}
`
	if err := os.WriteFile(filePath, []byte(v3), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit([]string{"GIT_AUTHOR_DATE=2025-05-01T15:00:00Z", "GIT_COMMITTER_DATE=2025-05-01T15:00:00Z"}, "add", "auth.go")
	runGit([]string{"GIT_AUTHOR_DATE=2025-05-01T15:00:00Z", "GIT_COMMITTER_DATE=2025-05-01T15:00:00Z"},
		"commit", "-m", "style: run gofmt across repo")

	runner := NewRunner(dir)
	ctx := context.Background()

	// 1. Line range investigation
	spec, err := target.Parse("auth.go:4-9")
	if err != nil {
		t.Fatal(err)
	}
	ev, err := runner.Collect(ctx, spec, DefaultOptions())
	if err != nil {
		t.Fatalf("Collect range failed: %v", err)
	}

	if ev.Repo.GitHubOwner != "acme" || ev.Repo.GitHubRepo != "auth-service" {
		t.Fatalf("unexpected repo info: %+v", ev.Repo)
	}
	if len(ev.Commits) < 2 {
		t.Fatalf("expected at least 2 commits in evolution history, got %d", len(ev.Commits))
	}
	if ev.Commits[0].Subject != "feat: add initial token verifier" {
		t.Fatalf("expected earliest commit first (origin), got %q", ev.Commits[0].Subject)
	}
	if !reflect.DeepEqual(ev.PRNumbers, []int{41, 42}) {
		t.Fatalf("expected PR/issue numbers [41 42], got %v", ev.PRNumbers)
	}

	sawNoise := false
	for _, c := range ev.Commits {
		if c.Subject == "style: run gofmt across repo" && c.IsNoise {
			sawNoise = true
		}
	}
	if !sawNoise {
		t.Fatalf("expected gofmt commit to be flagged as noise; commits=%+v", ev.Commits)
	}

	// 2. Symbol investigation
	symSpec, err := target.Parse("auth.go:VerifyToken")
	if err != nil {
		t.Fatal(err)
	}
	symEv, err := runner.Collect(ctx, symSpec, DefaultOptions())
	if err != nil {
		t.Fatalf("Collect symbol failed: %v", err)
	}
	if len(symEv.Commits) < 2 {
		t.Fatalf("expected symbol history >= 2 commits, got %d", len(symEv.Commits))
	}
}
