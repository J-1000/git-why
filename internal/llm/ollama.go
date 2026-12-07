package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

const DefaultOllamaHost = "http://localhost:11434"

// OllamaModel describes a locally installed Ollama model from /api/tags.
type OllamaModel struct {
	Name       string    `json:"name"`
	Size       int64     `json:"size"`
	ModifiedAt time.Time `json:"modified_at"`
}

// OllamaProvider calls a local (or remote) Ollama server via /api/chat.
type OllamaProvider struct {
	Host       string
	ModelName  string
	HTTPClient *http.Client
}

// ResolveOllamaHost returns the configured Ollama URL with scheme normalization.
func ResolveOllamaHost(override string) string {
	host := strings.TrimSpace(override)
	if host == "" {
		host = strings.TrimSpace(os.Getenv("OLLAMA_HOST"))
	}
	if host == "" {
		host = DefaultOllamaHost
	}
	if !strings.HasPrefix(host, "http://") && !strings.HasPrefix(host, "https://") {
		host = "http://" + host
	}
	return strings.TrimRight(host, "/")
}

// ListOllamaModels queries /api/tags on the Ollama host.
func ListOllamaModels(ctx context.Context, host string) ([]OllamaModel, error) {
	return listOllamaModels(ctx, host, &http.Client{Timeout: 4 * time.Second})
}

func listOllamaModels(ctx context.Context, host string, client *http.Client) ([]OllamaModel, error) {
	host = ResolveOllamaHost(host)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, host+"/api/tags", nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("cannot connect to Ollama at %s (is it running? Try `ollama serve`, or pass `--no-ai` for pure Git forensics): %w", host, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("ollama /api/tags returned %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var payload struct {
		Models []OllamaModel `json:"models"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, fmt.Errorf("decode ollama /api/tags: %w", err)
	}
	return payload.Models, nil
}

// PickBestOllamaModel selects the strongest general/coding chat model from installed Ollama models.
func PickBestOllamaModel(models []OllamaModel) string {
	// Filter out pure embedding models.
	var candidates []OllamaModel
	for _, m := range models {
		lower := strings.ToLower(m.Name)
		if strings.Contains(lower, "embed") || strings.Contains(lower, "bge-") || strings.Contains(lower, "minilm") {
			continue
		}
		candidates = append(candidates, m)
	}
	if len(candidates) == 0 {
		return ""
	}

	preferredPrefixes := []string{
		"qwen2.5-coder",
		"qwen3",
		"qwen2.5",
		"llama3.3",
		"llama3.2",
		"llama3.1",
		"gemma3",
		"deepseek-r1",
		"deepseek-coder",
		"mistral",
		"phi4",
		"codellama",
	}
	for _, pref := range preferredPrefixes {
		for _, m := range candidates {
			if strings.HasPrefix(strings.ToLower(m.Name), pref) {
				return m.Name
			}
		}
	}
	return candidates[0].Name
}

// NewOllamaProvider creates an Ollama provider, auto-selecting an installed model if model is empty.
func NewOllamaProvider(ctx context.Context, hostOverride, model string, timeout time.Duration) (*OllamaProvider, error) {
	host := ResolveOllamaHost(hostOverride)
	if model == "" {
		models, err := ListOllamaModels(ctx, host)
		if err != nil {
			return nil, err
		}
		model = PickBestOllamaModel(models)
		if model == "" {
			return nil, fmt.Errorf("no chat models found in Ollama at %s — pull one first, e.g.:\n  ollama pull qwen2.5-coder:7b\n  ollama pull llama3.2", host)
		}
	}
	return &OllamaProvider{
		Host:      host,
		ModelName: model,
		HTTPClient: &http.Client{
			Timeout: timeout,
		},
	}, nil
}

func (p *OllamaProvider) Name() string  { return "ollama" }
func (p *OllamaProvider) Model() string { return p.ModelName }

func (p *OllamaProvider) Complete(ctx context.Context, systemPrompt, userPrompt string) (string, error) {
	payload := map[string]any{
		"model":  p.ModelName,
		"stream": false,
		"format": "json",
		"options": map[string]any{
			"temperature": 0.2,
		},
		"messages": []map[string]string{
			{"role": "system", "content": systemPrompt},
			{"role": "user", "content": userPrompt},
		},
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.Host+"/api/chat", bytes.NewReader(bodyBytes))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")

	client := p.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 120 * time.Second}
	}

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("ollama request failed (%s): %w", p.Host, err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("ollama error (%d): %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}

	var parsed struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return "", fmt.Errorf("parse ollama response: %w", err)
	}
	if parsed.Error != "" {
		return "", fmt.Errorf("ollama error: %s", parsed.Error)
	}
	return strings.TrimSpace(parsed.Message.Content), nil
}
