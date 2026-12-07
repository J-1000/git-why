package llm

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"
)

// Provider abstracts an LLM chat completion backend.
type Provider interface {
	Name() string
	Model() string
	Complete(ctx context.Context, systemPrompt, userPrompt string) (string, error)
}

// Config configures provider selection and credentials.
type Config struct {
	Provider string
	Model    string
	BaseURL  string
	APIKey   string
	Timeout  time.Duration
}

// New resolves configuration from flags + environment variables and initializes a Provider.
// Defaults to local Ollama with automatic model discovery.
func New(ctx context.Context, cfg Config) (Provider, error) {
	providerName := strings.ToLower(strings.TrimSpace(cfg.Provider))
	if providerName == "" {
		providerName = strings.ToLower(strings.TrimSpace(os.Getenv("GIT_WHY_PROVIDER")))
	}
	if providerName == "" {
		providerName = "ollama"
	}

	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		model = strings.TrimSpace(os.Getenv("GIT_WHY_MODEL"))
	}

	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 120 * time.Second
	}

	switch providerName {
	case "ollama", "local":
		return NewOllamaProvider(ctx, cfg.BaseURL, model, timeout)
	case "openai", "openai-compatible", "openrouter":
		return NewOpenAIProvider(cfg.BaseURL, cfg.APIKey, model, timeout)
	case "anthropic", "claude":
		return NewAnthropicProvider(cfg.BaseURL, cfg.APIKey, model, timeout)
	default:
		return nil, fmt.Errorf("unknown LLM provider %q (supported: ollama, openai, anthropic)", providerName)
	}
}
