package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/J-1000/git-why/internal/target"
)

// RepoInfo holds metadata about the enclosing Git repository and target file.
type RepoInfo struct {
	Root        string `json:"root"`
	RelPath     string `json:"rel_path"`
	Branch      string `json:"branch"`
	HeadSHA     string `json:"head_sha"`
	RemoteURL   string `json:"remote_url,omitempty"`
	GitHubOwner string `json:"github_owner,omitempty"`
	GitHubRepo  string `json:"github_repo,omitempty"`
}

// Commit holds forensic metadata and a budgeted diff for a single commit.
type Commit struct {
	SHA          string    `json:"sha"`
	ShortSHA     string    `json:"short_sha"`
	Author       string    `json:"author"`
	Email        string    `json:"email"`
	Date         time.Time `json:"date"`
	Subject      string    `json:"subject"`
	Body         string    `json:"body,omitempty"`
	Refs         []int     `json:"refs,omitempty"`
	FilesChanged int       `json:"files_changed"`
	Insertions   int       `json:"insertions"`
	Deletions    int       `json:"deletions"`
	Diff         string    `json:"diff,omitempty"`
	IsNoise      bool      `json:"is_noise,omitempty"`
	NoiseReason  string    `json:"noise_reason,omitempty"`
	TouchedLines int       `json:"touched_lines,omitempty"`
	Sources      []string  `json:"sources,omitempty"`
}

// Evidence is the full forensic record gathered from Git for a target.
type Evidence struct {
	Repo               RepoInfo    `json:"repo"`
	Target             target.Spec `json:"target"`
	Rev                string      `json:"rev"`
	Snippet            string      `json:"snippet"`
	SnippetStart       int         `json:"snippet_start"`
	SnippetEnd         int         `json:"snippet_end"`
	UncommittedLines   int         `json:"uncommitted_lines,omitempty"`
	Commits            []Commit    `json:"commits"`
	FilteredNoiseCount int         `json:"filtered_noise_count,omitempty"`
	PRNumbers          []int       `json:"pr_numbers,omitempty"`
}

// CollectOptions configures forensic collection depth and budgets.
type CollectOptions struct {
	Rev          string
	MaxCommits   int
	Deep         bool
	ContextLines int
	MaxDiffBytes int
}

// DefaultOptions returns sensible defaults for forensic collection.
func DefaultOptions() CollectOptions {
	return CollectOptions{
		MaxCommits:   10,
		Deep:         false,
		ContextLines: 5,
		MaxDiffBytes: 2400,
	}
}

// Runner executes git commands inside a working directory.
type Runner struct {
	Dir string
}

// NewRunner creates a Runner rooted at dir (or current working directory if empty).
func NewRunner(dir string) *Runner {
	return &Runner{Dir: dir}
}

func (r *Runner) run(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	if r.Dir != "" {
		cmd.Dir = r.Dir
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return stdout.String(), nil
}

// Collect gathers Git history, blame, evolution, and code context for spec.
func (r *Runner) Collect(ctx context.Context, spec target.Spec, opts CollectOptions) (*Evidence, error) {
	if opts.MaxCommits <= 0 {
		opts.MaxCommits = 10
	}
	if opts.Deep && opts.MaxCommits < 20 {
		opts.MaxCommits = 20
	}
	if opts.ContextLines <= 0 {
		opts.ContextLines = 5
	}
	if opts.MaxDiffBytes <= 0 {
		opts.MaxDiffBytes = 2400
	}

	repo, err := r.inspectRepo(ctx, spec.Path)
	if err != nil {
		return nil, err
	}

	// Work from repo root for consistent relative path handling.
	rootRunner := &Runner{Dir: repo.Root}

	fileContent, err := rootRunner.readFileContent(ctx, repo.RelPath, opts.Rev)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", repo.RelPath, err)
	}
	lines := splitLines(fileContent)

	ev := &Evidence{
		Repo:   repo,
		Target: spec,
		Rev:    opts.Rev,
	}
	if ev.Rev == "" {
		ev.Rev = "HEAD"
	}

	// Validate line bounds against actual file.
	if spec.Kind == target.KindLine || spec.Kind == target.KindRange {
		if len(lines) == 0 {
			return nil, fmt.Errorf("file %s is empty", repo.RelPath)
		}
		if spec.StartLine > len(lines) {
			return nil, fmt.Errorf("line %d is out of range for %s (%d lines)", spec.StartLine, repo.RelPath, len(lines))
		}
		if spec.EndLine > len(lines) {
			spec.EndLine = len(lines)
			ev.Target.EndLine = spec.EndLine
		}
	}

	commitSources := make(map[string]map[string]bool)
	touchedLines := make(map[string]int)
	addSource := func(sha, src string) {
		if sha == "" || isZeroSHA(sha) {
			return
		}
		if commitSources[sha] == nil {
			commitSources[sha] = make(map[string]bool)
		}
		commitSources[sha][src] = true
	}

	// Resolve snippet window & collect SHAs based on target kind.
	switch spec.Kind {
	case target.KindLine, target.KindRange:
		ev.Snippet, ev.SnippetStart, ev.SnippetEnd = extractSnippet(lines, spec.StartLine, spec.EndLine, opts.ContextLines)

		blameCounts, uncommitted, err := rootRunner.blameRange(ctx, repo.RelPath, spec.StartLine, spec.EndLine, opts.Rev)
		if err == nil {
			ev.UncommittedLines = uncommitted
			for sha, count := range blameCounts {
				touchedLines[sha] += count
				addSource(sha, "blame")
			}
		}

		// Always trace line evolution to pierce formatting/refactoring layers.
		logDepth := opts.MaxCommits
		if !opts.Deep && logDepth > 12 {
			logDepth = 12
		}
		evoSHAs, err := rootRunner.evolutionRange(ctx, repo.RelPath, spec.StartLine, spec.EndLine, opts.Rev, logDepth)
		if err == nil {
			for _, sha := range evoSHAs {
				addSource(sha, "evolution")
			}
		}

	case target.KindSymbol:
		// First try native git log -L :symbol:file.
		evoSHAs, evoSnippet, err := rootRunner.evolutionSymbol(ctx, repo.RelPath, spec.Symbol, opts.Rev, opts.MaxCommits)
		if err == nil && len(evoSHAs) > 0 {
			for _, sha := range evoSHAs {
				addSource(sha, "symbol-evolution")
			}
			// Try locating the symbol in current file for a crisp numbered snippet.
			if start, end, ok := findSymbolRange(lines, spec.Symbol); ok {
				ev.Snippet, ev.SnippetStart, ev.SnippetEnd = extractSnippet(lines, start, end, opts.ContextLines)
				if blameCounts, uncommitted, bErr := rootRunner.blameRange(ctx, repo.RelPath, start, end, opts.Rev); bErr == nil {
					ev.UncommittedLines = uncommitted
					for sha, count := range blameCounts {
						touchedLines[sha] += count
						addSource(sha, "blame")
					}
				}
			} else {
				ev.Snippet = evoSnippet
			}
		} else {
			// Fallback: locate symbol directly in file, then trace its line range.
			start, end, ok := findSymbolRange(lines, spec.Symbol)
			if !ok {
				return nil, fmt.Errorf("symbol %q not found in %s", spec.Symbol, repo.RelPath)
			}
			ev.Snippet, ev.SnippetStart, ev.SnippetEnd = extractSnippet(lines, start, end, opts.ContextLines)
			if blameCounts, uncommitted, bErr := rootRunner.blameRange(ctx, repo.RelPath, start, end, opts.Rev); bErr == nil {
				ev.UncommittedLines = uncommitted
				for sha, count := range blameCounts {
					touchedLines[sha] += count
					addSource(sha, "blame")
				}
			}
			if fallbackSHAs, eErr := rootRunner.evolutionRange(ctx, repo.RelPath, start, end, opts.Rev, opts.MaxCommits); eErr == nil {
				for _, sha := range fallbackSHAs {
					addSource(sha, "evolution")
				}
			}
		}

	case target.KindFile:
		endPreview := len(lines)
		if endPreview > 60 {
			endPreview = 60
		}
		if endPreview > 0 {
			ev.Snippet, ev.SnippetStart, ev.SnippetEnd = extractSnippet(lines, 1, endPreview, 0)
		}
		fileSHAs, err := rootRunner.fileHistory(ctx, repo.RelPath, opts.Rev, opts.MaxCommits)
		if err != nil {
			return nil, err
		}
		for _, sha := range fileSHAs {
			addSource(sha, "file-log")
		}
	}

	// Fallback to file history if blame & evolution yielded no commits (e.g. brand new untracked or single-commit edge cases).
	if len(commitSources) == 0 {
		if fileSHAs, err := rootRunner.fileHistory(ctx, repo.RelPath, opts.Rev, opts.MaxCommits); err == nil {
			for _, sha := range fileSHAs {
				addSource(sha, "file-log")
			}
		}
	}

	// Fetch commit details for all discovered SHAs.
	commits := make([]Commit, 0, len(commitSources))
	prSet := make(map[int]bool)

	for sha, srcMap := range commitSources {
		c, err := rootRunner.inspectCommit(ctx, sha, repo.RelPath, opts.MaxDiffBytes)
		if err != nil {
			continue
		}
		c.TouchedLines = touchedLines[sha]
		c.Sources = sortedKeys(srcMap)
		for _, ref := range c.Refs {
			prSet[ref] = true
		}
		commits = append(commits, c)
	}

	// Sort chronologically (oldest -> newest) so the archaeology reads from origin to present.
	sort.Slice(commits, func(i, j int) bool {
		if commits[i].Date.Equal(commits[j].Date) {
			return commits[i].SHA < commits[j].SHA
		}
		return commits[i].Date.Before(commits[j].Date)
	})

	// If we have more commits than MaxCommits, retain origin + newest + non-noise commits.
	commits, noiseFiltered := selectCommits(commits, opts.MaxCommits)
	ev.Commits = commits
	ev.FilteredNoiseCount = noiseFiltered

	for num := range prSet {
		ev.PRNumbers = append(ev.PRNumbers, num)
	}
	sort.Ints(ev.PRNumbers)

	return ev, nil
}

func (r *Runner) inspectRepo(ctx context.Context, inputPath string) (RepoInfo, error) {
	// Resolve directory to run git from: if inputPath points into another repo, follow it!
	workDir := r.Dir
	if workDir == "" {
		var err error
		workDir, err = os.Getwd()
		if err != nil {
			return RepoInfo{}, err
		}
	}

	absInput := inputPath
	if !filepath.IsAbs(absInput) {
		absInput = filepath.Join(workDir, inputPath)
	}
	absInput = filepath.Clean(absInput)

	probeDir := workDir
	if info, err := os.Stat(absInput); err == nil {
		if info.IsDir() {
			probeDir = absInput
		} else {
			probeDir = filepath.Dir(absInput)
		}
	}

	probe := &Runner{Dir: probeDir}
	rootOut, err := probe.run(ctx, "rev-parse", "--show-toplevel")
	if err != nil {
		return RepoInfo{}, errors.New("not inside a git repository")
	}
	root := strings.TrimSpace(rootOut)

	// Canonicalize symlinks (common on macOS /var -> /private/var).
	if evalRoot, err := filepath.EvalSymlinks(root); err == nil {
		root = evalRoot
	}
	evalInput := absInput
	if evalPath, err := filepath.EvalSymlinks(absInput); err == nil {
		evalInput = evalPath
	} else {
		// File might only exist at an older --rev; canonicalize parent dir if possible.
		if evalParent, pErr := filepath.EvalSymlinks(filepath.Dir(absInput)); pErr == nil {
			evalInput = filepath.Join(evalParent, filepath.Base(absInput))
		}
	}

	relPath, err := filepath.Rel(root, evalInput)
	if err != nil || strings.HasPrefix(relPath, "..") {
		// Try interpreting inputPath directly as repo-relative.
		relPath = filepath.ToSlash(filepath.Clean(inputPath))
	} else {
		relPath = filepath.ToSlash(relPath)
	}

	rootRunner := &Runner{Dir: root}
	branch, _ := rootRunner.run(ctx, "rev-parse", "--abbrev-ref", "HEAD")
	headSHA, _ := rootRunner.run(ctx, "rev-parse", "--short", "HEAD")
	remoteURL, _ := rootRunner.run(ctx, "remote", "get-url", "origin")

	info := RepoInfo{
		Root:      root,
		RelPath:   relPath,
		Branch:    strings.TrimSpace(branch),
		HeadSHA:   strings.TrimSpace(headSHA),
		RemoteURL: strings.TrimSpace(remoteURL),
	}
	if owner, repo, ok := ParseGitHubRemote(info.RemoteURL); ok {
		info.GitHubOwner = owner
		info.GitHubRepo = repo
	}
	return info, nil
}

func (r *Runner) readFileContent(ctx context.Context, relPath, rev string) (string, error) {
	if rev != "" {
		return r.run(ctx, "show", fmt.Sprintf("%s:%s", rev, relPath))
	}
	diskPath := filepath.Join(r.Dir, filepath.FromSlash(relPath))
	data, err := os.ReadFile(diskPath)
	if err == nil {
		return string(data), nil
	}
	return r.run(ctx, "show", fmt.Sprintf("HEAD:%s", relPath))
}

func (r *Runner) blameRange(ctx context.Context, relPath string, start, end int, rev string) (map[string]int, int, error) {
	args := []string{
		"blame",
		"--porcelain",
		"-w", // ignore whitespace changes
		"-M", // detect moved/copied lines within a file
		"-C", // detect lines moved/copied from other files
		"-L", fmt.Sprintf("%d,%d", start, end),
	}
	if rev != "" {
		args = append(args, rev)
	}
	args = append(args, "--", relPath)

	out, err := r.run(ctx, args...)
	if err != nil {
		return nil, 0, err
	}
	return parsePorcelainBlame(out), countUncommittedBlame(out), nil
}

var shaHeaderRe = regexp.MustCompile(`^([0-9a-f]{40}) \d+ \d+`)

func parsePorcelainBlame(out string) map[string]int {
	counts := make(map[string]int)
	for _, line := range strings.Split(out, "\n") {
		if m := shaHeaderRe.FindStringSubmatch(line); m != nil {
			sha := m[1]
			if !isZeroSHA(sha) {
				counts[sha]++
			}
		}
	}
	return counts
}

func countUncommittedBlame(out string) int {
	uncommitted := 0
	for _, line := range strings.Split(out, "\n") {
		if m := shaHeaderRe.FindStringSubmatch(line); m != nil {
			if isZeroSHA(m[1]) {
				uncommitted++
			}
		}
	}
	return uncommitted
}

const logMarker = "===GIT_WHY_COMMIT==="

func (r *Runner) evolutionRange(ctx context.Context, relPath string, start, end int, rev string, maxDepth int) ([]string, error) {
	args := []string{
		"log",
		"-n", strconv.Itoa(maxDepth),
		fmt.Sprintf("-L%d,%d:%s", start, end, relPath),
		"--format=" + logMarker + "%H",
		"--no-patch",
	}
	if rev != "" {
		args = append(args, rev)
	}
	out, err := r.run(ctx, args...)
	if err != nil {
		// Older git versions don't allow --no-patch with -L; retry without --no-patch.
		argsNoFlag := []string{
			"log",
			"-n", strconv.Itoa(maxDepth),
			fmt.Sprintf("-L%d,%d:%s", start, end, relPath),
			"--format=" + logMarker + "%H",
		}
		if rev != "" {
			argsNoFlag = append(argsNoFlag, rev)
		}
		out, err = r.run(ctx, argsNoFlag...)
		if err != nil {
			return nil, err
		}
	}
	return parseMarkedSHAs(out), nil
}

func (r *Runner) evolutionSymbol(ctx context.Context, relPath, symbol, rev string, maxDepth int) ([]string, string, error) {
	args := []string{
		"log",
		"-n", strconv.Itoa(maxDepth),
		fmt.Sprintf("-L:%s:%s", symbol, relPath),
		"--format=" + logMarker + "%H",
	}
	if rev != "" {
		args = append(args, rev)
	}
	out, err := r.run(ctx, args...)
	if err != nil {
		return nil, "", err
	}
	shas := parseMarkedSHAs(out)
	snippet := ""
	if len(out) > 0 {
		preview := out
		if len(preview) > 1500 {
			preview = preview[:1500] + "\n... (truncated)"
		}
		snippet = preview
	}
	return shas, snippet, nil
}

func (r *Runner) fileHistory(ctx context.Context, relPath, rev string, maxDepth int) ([]string, error) {
	args := []string{
		"log",
		"--follow",
		"-n", strconv.Itoa(maxDepth),
		"--format=%H",
	}
	if rev != "" {
		args = append(args, rev)
	}
	args = append(args, "--", relPath)
	out, err := r.run(ctx, args...)
	if err != nil {
		return nil, err
	}
	var shas []string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		line = strings.TrimSpace(line)
		if len(line) >= 7 {
			shas = append(shas, line)
		}
	}
	return shas, nil
}

func parseMarkedSHAs(out string) []string {
	var shas []string
	seen := make(map[string]bool)
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, logMarker) {
			sha := strings.TrimSpace(strings.TrimPrefix(line, logMarker))
			if len(sha) >= 7 && !seen[sha] {
				seen[sha] = true
				shas = append(shas, sha)
			}
		}
	}
	return shas
}

const fieldSep = "\x1f"

func (r *Runner) inspectCommit(ctx context.Context, sha, relPath string, maxDiffBytes int) (Commit, error) {
	format := strings.Join([]string{"%H", "%h", "%an", "%ae", "%aI", "%s", "%b"}, fieldSep)
	metaOut, err := r.run(ctx, "show", "--no-patch", "--format="+format, sha)
	if err != nil {
		return Commit{}, err
	}
	parts := strings.SplitN(metaOut, fieldSep, 7)
	if len(parts) < 6 {
		return Commit{}, fmt.Errorf("unexpected git show output for %s", sha)
	}

	parsedTime, _ := time.Parse(time.RFC3339, strings.TrimSpace(parts[4]))
	body := ""
	if len(parts) == 7 {
		body = strings.TrimSpace(parts[6])
	}

	c := Commit{
		SHA:      strings.TrimSpace(parts[0]),
		ShortSHA: strings.TrimSpace(parts[1]),
		Author:   strings.TrimSpace(parts[2]),
		Email:    strings.TrimSpace(parts[3]),
		Date:     parsedTime,
		Subject:  strings.TrimSpace(parts[5]),
		Body:     body,
	}

	// Parse shortstat for noise detection and scope awareness.
	if statOut, err := r.run(ctx, "show", "--format=", "--shortstat", sha); err == nil {
		c.FilesChanged, c.Insertions, c.Deletions = parseShortStat(statOut)
	}

	// Targeted diff for the file (handles renames nicely via --follow fallback if empty).
	diffOut, err := r.run(ctx, "show", "--format=", "--unified=2", sha, "--", relPath)
	if err == nil {
		diffOut = strings.TrimSpace(diffOut)
		if len(diffOut) > maxDiffBytes {
			diffOut = diffOut[:maxDiffBytes] + "\n... [diff truncated]"
		}
		c.Diff = diffOut
	}

	c.Refs = ExtractIssueRefs(c.Subject + "\n" + c.Body)
	c.IsNoise, c.NoiseReason = classifyNoise(c)

	return c, nil
}

var (
	filesChangedRe = regexp.MustCompile(`(\d+)\s+files?\s+changed`)
	insertionsRe   = regexp.MustCompile(`(\d+)\s+insertions?\(\+\)`)
	deletionsRe    = regexp.MustCompile(`(\d+)\s+deletions?\(-\)`)
	issueRefRe     = regexp.MustCompile(`(?:^|[\s(\[/])#(\d+)\b`)
)

func parseShortStat(s string) (files, ins, del int) {
	if m := filesChangedRe.FindStringSubmatch(s); m != nil {
		files, _ = strconv.Atoi(m[1])
	}
	if m := insertionsRe.FindStringSubmatch(s); m != nil {
		ins, _ = strconv.Atoi(m[1])
	}
	if m := deletionsRe.FindStringSubmatch(s); m != nil {
		del, _ = strconv.Atoi(m[1])
	}
	return files, ins, del
}

// ExtractIssueRefs finds unique PR/issue numbers like #123 or (#45) in text.
func ExtractIssueRefs(text string) []int {
	matches := issueRefRe.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[int]bool)
	var nums []int
	for _, m := range matches {
		n, err := strconv.Atoi(m[1])
		if err == nil && n > 0 && !seen[n] {
			seen[n] = true
			nums = append(nums, n)
		}
	}
	sort.Ints(nums)
	return nums
}

var noiseSubjectPatterns = []string{
	"gofmt",
	"goimports",
	"prettier",
	"eslint",
	"clang-format",
	"rustfmt",
	"black",
	"ruff format",
	"autoformat",
	"reformat",
	"format code",
	"formatting",
	"whitespace",
	"lint fix",
	"style:",
	"chore(format)",
	"chore(lint)",
}

func classifyNoise(c Commit) (bool, string) {
	lower := strings.ToLower(c.Subject)

	if strings.HasPrefix(lower, "merge ") && c.Diff == "" {
		return true, "empty merge commit"
	}

	for _, pat := range noiseSubjectPatterns {
		if strings.Contains(lower, pat) {
			return true, fmt.Sprintf("formatting/lint commit (%s)", pat)
		}
	}

	if c.FilesChanged >= 80 && c.Insertions > 0 && absDiff(c.Insertions, c.Deletions) < c.Insertions/5 {
		return true, fmt.Sprintf("mass mechanical sweep (%d files)", c.FilesChanged)
	}

	return false, ""
}

func selectCommits(commits []Commit, maxCommits int) ([]Commit, int) {
	if len(commits) <= maxCommits {
		noiseCount := 0
		for _, c := range commits {
			if c.IsNoise {
				noiseCount++
			}
		}
		return commits, noiseCount
	}

	// Keep the earliest commit (origin), all non-noise commits up to budget, favoring newest + origin.
	var nonNoise []Commit
	var noise []Commit
	for _, c := range commits {
		if c.IsNoise {
			noise = append(noise, c)
		} else {
			nonNoise = append(nonNoise, c)
		}
	}

	if len(nonNoise) == 0 {
		// All commits are noise; return origin + most recent.
		selected := make([]Commit, 0, maxCommits)
		selected = append(selected, noise[0])
		tailStart := len(noise) - (maxCommits - 1)
		if tailStart < 1 {
			tailStart = 1
		}
		selected = append(selected, noise[tailStart:]...)
		return selected, len(noise) - len(selected)
	}

	if len(nonNoise) <= maxCommits {
		return nonNoise, len(noise)
	}

	// Retain origin (first) + most recent (maxCommits - 1) non-noise commits.
	selected := make([]Commit, 0, maxCommits)
	selected = append(selected, nonNoise[0])
	tailStart := len(nonNoise) - (maxCommits - 1)
	if tailStart < 1 {
		tailStart = 1
	}
	selected = append(selected, nonNoise[tailStart:]...)
	return selected, len(noise)
}

// ParseGitHubRemote extracts owner and repository name from common GitHub remote URLs.
func ParseGitHubRemote(remoteURL string) (owner, repo string, ok bool) {
	u := strings.TrimSpace(remoteURL)
	if u == "" {
		return "", "", false
	}

	var path string
	switch {
	case strings.HasPrefix(u, "git@github.com:"):
		path = strings.TrimPrefix(u, "git@github.com:")
	case strings.HasPrefix(u, "ssh://git@github.com/"):
		path = strings.TrimPrefix(u, "ssh://git@github.com/")
	case strings.HasPrefix(u, "https://github.com/"):
		path = strings.TrimPrefix(u, "https://github.com/")
	case strings.HasPrefix(u, "http://github.com/"):
		path = strings.TrimPrefix(u, "http://github.com/")
	default:
		return "", "", false
	}

	path = strings.TrimSuffix(path, ".git")
	path = strings.Trim(path, "/")
	parts := strings.Split(path, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return parts[0], parts[1], true
}

func extractSnippet(lines []string, start, end, ctxLines int) (string, int, int) {
	if len(lines) == 0 {
		return "", 0, 0
	}
	s := start - ctxLines
	if s < 1 {
		s = 1
	}
	e := end + ctxLines
	if e > len(lines) {
		e = len(lines)
	}

	var b strings.Builder
	width := len(strconv.Itoa(e))
	for i := s; i <= e; i++ {
		marker := " "
		if i >= start && i <= end {
			marker = ">"
		}
		fmt.Fprintf(&b, "%s %*d | %s\n", marker, width, i, lines[i-1])
	}
	return strings.TrimRight(b.String(), "\n"), s, e
}

// findSymbolRange locates a function/type/method declaration heuristically across common languages.
func findSymbolRange(lines []string, symbol string) (int, int, bool) {
	quoted := regexp.QuoteMeta(symbol)
	// Match function/method/class/type declarations first.
	declRe := regexp.MustCompile(`\b(?:func|def|function|class|type|struct|interface|fn|const|let|var)\b[^(\n]*\b` + quoted + `\b`)
	methodRe := regexp.MustCompile(`\)\s*` + quoted + `\s*\(`) // Go receiver method: func (r *Runner) Collect(
	wordRe := regexp.MustCompile(`\b` + quoted + `\b`)

	startLine := -1
	for i, line := range lines {
		if declRe.MatchString(line) || methodRe.MatchString(line) {
			startLine = i + 1
			break
		}
	}
	if startLine == -1 {
		for i, line := range lines {
			if wordRe.MatchString(line) {
				startLine = i + 1
				break
			}
		}
	}
	if startLine == -1 {
		return 0, 0, false
	}

	// Estimate block end (up to 40 lines or matching closing brace).
	endLine := startLine
	braceDepth := 0
	sawBrace := false
	maxScan := startLine + 45
	if maxScan > len(lines) {
		maxScan = len(lines)
	}
	for i := startLine; i <= maxScan; i++ {
		line := lines[i-1]
		for _, ch := range line {
			if ch == '{' {
				braceDepth++
				sawBrace = true
			} else if ch == '}' {
				braceDepth--
			}
		}
		endLine = i
		if sawBrace && braceDepth <= 0 {
			break
		}
	}
	if !sawBrace {
		// Indentation-based languages (e.g., Python): include up to 20 lines or until blank/dedent.
		if startLine+15 < len(lines) {
			endLine = startLine + 15
		} else {
			endLine = len(lines)
		}
	}
	return startLine, endLine, true
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	lines := strings.Split(s, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func isZeroSHA(sha string) bool {
	if len(sha) == 0 {
		return true
	}
	for i := 0; i < len(sha); i++ {
		if sha[i] != '0' {
			return false
		}
	}
	return true
}

func sortedKeys(m map[string]bool) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func absDiff(a, b int) int {
	if a > b {
		return a - b
	}
	return b - a
}
