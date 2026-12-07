package github

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	gitpkg "github.com/J-1000/git-why/internal/git"
)

// Comment represents a relevant discussion comment on a GitHub PR or issue.
type Comment struct {
	Author string `json:"author"`
	Body   string `json:"body"`
}

// PRContext holds enriched context for a GitHub PR or Issue linked to a commit.
type PRContext struct {
	Number   int       `json:"number"`
	Title    string    `json:"title"`
	URL      string    `json:"url"`
	State    string    `json:"state"`
	Author   string    `json:"author"`
	IsPR     bool      `json:"is_pr"`
	Labels   []string  `json:"labels,omitempty"`
	Body     string    `json:"body,omitempty"`
	Comments []Comment `json:"comments,omitempty"`
}

// Client fetches PR and issue metadata from the GitHub REST API.
type Client struct {
	BaseURL    string
	Token      string
	HTTPClient *http.Client
}

// NewClient constructs a GitHub API client using GITHUB_TOKEN or GH_TOKEN if present.
func NewClient() *Client {
	token := strings.TrimSpace(os.Getenv("GITHUB_TOKEN"))
	if token == "" {
		token = strings.TrimSpace(os.Getenv("GH_TOKEN"))
	}
	return &Client{
		BaseURL: "https://api.github.com",
		Token:   token,
		HTTPClient: &http.Client{
			Timeout: 5 * time.Second,
		},
	}
}

// Enrich concurrently retrieves PRs/issues referenced by commits or associated with commit SHAs.
// Errors are returned as non-fatal warnings so git-why stays usable offline or when rate-limited.
func (c *Client) Enrich(ctx context.Context, owner, repo string, commits []gitpkg.Commit, prNumbers []int) ([]PRContext, []string) {
	if owner == "" || repo == "" {
		return nil, nil
	}

	numSet := make(map[int]bool)
	for _, n := range prNumbers {
		numSet[n] = true
	}

	var warnings []string
	var warnMu sync.Mutex
	addWarn := func(msg string) {
		warnMu.Lock()
		defer warnMu.Unlock()
		for _, w := range warnings {
			if w == msg {
				return
			}
		}
		warnings = append(warnings, msg)
	}

	// If few or no PR numbers were mentioned in commit messages, look up associated PRs for key commits.
	if len(numSet) < 3 && len(commits) > 0 {
		candidateSHAs := pickKeyCommitSHAs(commits, 3)
		var wg sync.WaitGroup
		var numMu sync.Mutex
		for _, sha := range candidateSHAs {
			wg.Add(1)
			go func(sha string) {
				defer wg.Done()
				found, err := c.fetchCommitPRNumbers(ctx, owner, repo, sha)
				if err != nil {
					addWarn(formatAPIWarning(err))
					return
				}
				numMu.Lock()
				for _, n := range found {
					numSet[n] = true
				}
				numMu.Unlock()
			}(sha)
		}
		wg.Wait()
	}

	if len(numSet) == 0 {
		return nil, warnings
	}

	numbers := make([]int, 0, len(numSet))
	for n := range numSet {
		numbers = append(numbers, n)
	}
	sort.Ints(numbers)
	if len(numbers) > 6 {
		numbers = numbers[:6]
	}

	var (
		results = make([]PRContext, 0, len(numbers))
		resMu   sync.Mutex
		sem     = make(chan struct{}, 4)
		wg      sync.WaitGroup
	)

	for _, num := range numbers {
		wg.Add(1)
		go func(num int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			pr, err := c.fetchIssueOrPR(ctx, owner, repo, num)
			if err != nil {
				addWarn(formatAPIWarning(err))
				return
			}

			// Fetch up to 3 human discussion comments for additional design rationale.
			if comments, cErr := c.fetchComments(ctx, owner, repo, num, 3); cErr == nil {
				pr.Comments = comments
			}

			resMu.Lock()
			results = append(results, pr)
			resMu.Unlock()
		}(num)
	}
	wg.Wait()

	sort.Slice(results, func(i, j int) bool {
		return results[i].Number < results[j].Number
	})
	return results, warnings
}

func pickKeyCommitSHAs(commits []gitpkg.Commit, limit int) []string {
	var nonNoise []gitpkg.Commit
	for _, c := range commits {
		if !c.IsNoise {
			nonNoise = append(nonNoise, c)
		}
	}
	if len(nonNoise) == 0 {
		nonNoise = commits
	}
	var shas []string
	seen := make(map[string]bool)
	add := func(sha string) {
		if sha != "" && !seen[sha] && len(shas) < limit {
			seen[sha] = true
			shas = append(shas, sha)
		}
	}
	// Prioritize origin commit, then most recent commits.
	if len(nonNoise) > 0 {
		add(nonNoise[0].SHA)
	}
	for i := len(nonNoise) - 1; i >= 0 && len(shas) < limit; i-- {
		add(nonNoise[i].SHA)
	}
	return shas
}

func (c *Client) getJSON(ctx context.Context, path string, dst any) error {
	base := strings.TrimRight(c.BaseURL, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "git-why-cli")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}

	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 5 * time.Second}
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
		return fmt.Errorf("github API rate limited (status %d); set GITHUB_TOKEN for higher limits", resp.StatusCode)
	}
	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("github resource not found (status 404)")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("github API error %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	return json.NewDecoder(resp.Body).Decode(dst)
}

func (c *Client) fetchCommitPRNumbers(ctx context.Context, owner, repo, sha string) ([]int, error) {
	var prs []struct {
		Number int `json:"number"`
	}
	path := fmt.Sprintf("/repos/%s/%s/commits/%s/pulls", owner, repo, sha)
	if err := c.getJSON(ctx, path, &prs); err != nil {
		return nil, err
	}
	nums := make([]int, 0, len(prs))
	for _, p := range prs {
		if p.Number > 0 {
			nums = append(nums, p.Number)
		}
	}
	return nums, nil
}

func (c *Client) fetchIssueOrPR(ctx context.Context, owner, repo string, number int) (PRContext, error) {
	var raw struct {
		Number      int    `json:"number"`
		Title       string `json:"title"`
		HTMLURL     string `json:"html_url"`
		State       string `json:"state"`
		Body        string `json:"body"`
		PullRequest *struct {
			URL string `json:"url"`
		} `json:"pull_request"`
		User struct {
			Login string `json:"login"`
		} `json:"user"`
		Labels []struct {
			Name string `json:"name"`
		} `json:"labels"`
	}
	path := fmt.Sprintf("/repos/%s/%s/issues/%d", owner, repo, number)
	if err := c.getJSON(ctx, path, &raw); err != nil {
		return PRContext{}, err
	}

	labels := make([]string, 0, len(raw.Labels))
	for _, l := range raw.Labels {
		if l.Name != "" {
			labels = append(labels, l.Name)
		}
	}

	return PRContext{
		Number: raw.Number,
		Title:  strings.TrimSpace(raw.Title),
		URL:    raw.HTMLURL,
		State:  raw.State,
		Author: raw.User.Login,
		IsPR:   raw.PullRequest != nil,
		Labels: labels,
		Body:   truncateText(cleanWhitespace(raw.Body), 900),
	}, nil
}

func (c *Client) fetchComments(ctx context.Context, owner, repo string, number, limit int) ([]Comment, error) {
	var raw []struct {
		Body string `json:"body"`
		User struct {
			Login string `json:"login"`
			Type  string `json:"type"`
		} `json:"user"`
	}
	path := fmt.Sprintf("/repos/%s/%s/issues/%d/comments?per_page=10", owner, repo, number)
	if err := c.getJSON(ctx, path, &raw); err != nil {
		return nil, err
	}
	comments := make([]Comment, 0, limit)
	for _, item := range raw {
		if len(comments) >= limit {
			break
		}
		login := strings.ToLower(item.User.Login)
		if item.User.Type == "Bot" || strings.HasSuffix(login, "[bot]") || strings.HasSuffix(login, "-bot") {
			continue
		}
		body := truncateText(cleanWhitespace(item.Body), 350)
		if body == "" {
			continue
		}
		comments = append(comments, Comment{
			Author: item.User.Login,
			Body:   body,
		})
	}
	return comments, nil
}

func formatAPIWarning(err error) string {
	msg := err.Error()
	if strings.Contains(msg, "rate limited") {
		return msg
	}
	if strings.Contains(msg, "404") {
		return "GitHub PR/issue enrichment skipped (private repo or missing token — set GITHUB_TOKEN to enable)"
	}
	return "GitHub enrichment unavailable (offline or network blocked); continuing with local Git history"
}

func cleanWhitespace(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.TrimSpace(s)
}

func truncateText(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return strings.TrimSpace(s[:max]) + "..."
}
