package github

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	gitpkg "github.com/J-1000/git-why/internal/git"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func makeJSONResp(status int, payload any) *http.Response {
	b, _ := json.Marshal(payload)
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(b)),
	}
}

func TestEnrichFiltersBotsAndFetchesPRs(t *testing.T) {
	client := &Client{
		BaseURL: "https://api.github.test",
		HTTPClient: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case "/repos/acme/app/commits/abc1234/pulls":
					return makeJSONResp(http.StatusOK, []map[string]any{{"number": 42}}), nil
				case "/repos/acme/app/issues/42":
					return makeJSONResp(http.StatusOK, map[string]any{
						"number":       42,
						"title":        "Reject legacy padding tokens",
						"html_url":     "https://github.com/acme/app/pull/42",
						"state":        "closed",
						"body":         "Fixes auth bypass reported in #41.",
						"pull_request": map[string]any{"url": "https://api.github.test/pulls/42"},
						"user":         map[string]any{"login": "ada"},
						"labels":       []map[string]any{{"name": "security"}},
					}), nil
				case "/repos/acme/app/issues/42/comments":
					return makeJSONResp(http.StatusOK, []map[string]any{
						{"body": "Coverage report: 98%", "user": map[string]any{"login": "codecov[bot]", "type": "Bot"}},
						{"body": "Do not remove until legacy mobile clients upgrade.", "user": map[string]any{"login": "grace", "type": "User"}},
					}), nil
				default:
					return makeJSONResp(http.StatusNotFound, map[string]string{"message": "not found"}), nil
				}
			}),
		},
	}

	commits := []gitpkg.Commit{{SHA: "abc1234", ShortSHA: "abc1234", Subject: "fix auth"}}
	prs, warnings := client.Enrich(context.Background(), "acme", "app", commits, nil)
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}
	if len(prs) != 1 {
		t.Fatalf("expected 1 PR, got %d", len(prs))
	}
	pr := prs[0]
	if !pr.IsPR || pr.Number != 42 || pr.Title != "Reject legacy padding tokens" {
		t.Fatalf("unexpected PR: %+v", pr)
	}
	if len(pr.Comments) != 1 || pr.Comments[0].Author != "grace" {
		t.Fatalf("expected bot comment filtered out, got %+v", pr.Comments)
	}
}
