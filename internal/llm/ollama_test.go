package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func jsonResponse(status int, body any) *http.Response {
	b, _ := json.Marshal(body)
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(b)),
	}
}

func TestPickBestOllamaModel(t *testing.T) {
	models := []OllamaModel{
		{Name: "nomic-embed-text:latest"},
		{Name: "mistral:7b"},
		{Name: "qwen2.5-coder:7b"},
	}
	got := PickBestOllamaModel(models)
	if got != "qwen2.5-coder:7b" {
		t.Fatalf("PickBestOllamaModel() = %q, want qwen2.5-coder:7b", got)
	}

	onlyEmbed := []OllamaModel{{Name: "nomic-embed-text:latest"}}
	if got := PickBestOllamaModel(onlyEmbed); got != "" {
		t.Fatalf("expected empty model when only embeddings installed, got %q", got)
	}
}

func TestOllamaProviderAutoDiscoverAndComplete(t *testing.T) {
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/api/tags":
				return jsonResponse(http.StatusOK, map[string]any{
					"models": []map[string]any{
						{"name": "nomic-embed-text:latest", "size": 274000000},
						{"name": "llama3.2:latest", "size": 2000000000},
					},
				}), nil
			case "/api/chat":
				var req map[string]any
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Errorf("decode chat req: %v", err)
				}
				if req["model"] != "llama3.2:latest" {
					t.Errorf("expected llama3.2:latest, got %v", req["model"])
				}
				return jsonResponse(http.StatusOK, map[string]any{
					"message": map[string]string{
						"content": `{"tldr":"ok","risk_level":"LOW","confidence":"HIGH"}`,
					},
				}), nil
			default:
				return jsonResponse(http.StatusNotFound, map[string]string{"error": "not found"}), nil
			}
		}),
	}

	ctx := context.Background()
	models, err := listOllamaModels(ctx, "http://ollama.local", client)
	if err != nil {
		t.Fatalf("listOllamaModels failed: %v", err)
	}
	picked := PickBestOllamaModel(models)
	if picked != "llama3.2:latest" {
		t.Fatalf("expected llama3.2:latest, got %s", picked)
	}

	p := &OllamaProvider{
		Host:       "http://ollama.local",
		ModelName:  picked,
		HTTPClient: client,
	}
	out, err := p.Complete(ctx, "sys", "user")
	if err != nil {
		t.Fatalf("Complete failed: %v", err)
	}
	if out == "" {
		t.Fatal("expected non-empty completion output")
	}
}
