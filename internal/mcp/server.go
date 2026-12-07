package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/J-1000/git-why/internal/app"
	"github.com/J-1000/git-why/internal/ui"
)

// Server implements a lightweight stdio JSON-RPC 2.0 MCP server exposing git_why.
type Server struct {
	Engine  *app.Engine
	Version string
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Serve runs the stdio MCP loop until EOF or context cancellation.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(out)

	for scanner.Scan() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}

		var req rpcRequest
		if err := json.Unmarshal(line, &req); err != nil {
			_ = enc.Encode(rpcResponse{
				JSONRPC: "2.0",
				ID:      json.RawMessage("null"),
				Error:   &rpcError{Code: -32700, Message: "parse error: " + err.Error()},
			})
			continue
		}

		// JSON-RPC notifications have no ID and expect no response.
		if len(req.ID) == 0 || string(req.ID) == "null" {
			continue
		}

		resp := s.handleRequest(ctx, req)
		if err := enc.Encode(resp); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func (s *Server) handleRequest(ctx context.Context, req rpcRequest) rpcResponse {
	switch req.Method {
	case "initialize":
		ver := s.Version
		if ver == "" {
			ver = "dev"
		}
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": "2024-11-05",
				"capabilities": map[string]any{
					"tools": map[string]any{},
				},
				"serverInfo": map[string]any{
					"name":    "git-why",
					"version": ver,
				},
			},
		}

	case "ping":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{},
		}

	case "tools/list":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"tools": []map[string]any{
					{
						"name":        "git_why",
						"description": "Explain why a file, line, line range, or function exists using Git blame/evolution forensics, linked GitHub PRs, and optional local LLM synthesis.",
						"inputSchema": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"target": map[string]any{
									"type":        "string",
									"description": "Target specification: <file>, <file>:<line>, <file>:<start>-<end>, or <file>:<symbol>",
								},
								"repo_dir": map[string]any{
									"type":        "string",
									"description": "Optional repository working directory path.",
								},
								"rev": map[string]any{
									"type":        "string",
									"description": "Optional git revision (commit, branch, tag). Defaults to HEAD.",
								},
								"deep": map[string]any{
									"type":        "boolean",
									"description": "Trace deeper history beyond default commit cap.",
								},
								"no_ai": map[string]any{
									"type":        "boolean",
									"description": "Return structured Git + GitHub forensic evidence without calling a local LLM (recommended when an AI coding agent is already reasoning over the output).",
								},
								"no_github": map[string]any{
									"type":        "boolean",
									"description": "Skip GitHub API PR/issue enrichment for 100% offline execution.",
								},
								"model": map[string]any{
									"type":        "string",
									"description": "Optional LLM model override when no_ai is false.",
								},
							},
							"required": []string{"target"},
						},
					},
				},
			},
		}

	case "tools/call":
		return s.handleToolCall(ctx, req)

	default:
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: fmt.Sprintf("method not found: %s", req.Method)},
		}
	}
}

func (s *Server) handleToolCall(ctx context.Context, req rpcRequest) rpcResponse {
	var params struct {
		Name      string `json:"name"`
		Arguments struct {
			Target   string `json:"target"`
			RepoDir  string `json:"repo_dir"`
			Rev      string `json:"rev"`
			Deep     bool   `json:"deep"`
			NoAI     bool   `json:"no_ai"`
			NoGitHub bool   `json:"no_github"`
			Model    string `json:"model"`
		} `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil {
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32602, Message: "invalid tool call params: " + err.Error()},
		}
	}
	if params.Name != "git_why" {
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32602, Message: "unknown tool: " + params.Name},
		}
	}

	engine := s.Engine
	if engine == nil {
		engine = app.NewEngine()
	}

	report, err := engine.Analyze(ctx, app.Request{
		Target:   params.Arguments.Target,
		WorkDir:  params.Arguments.RepoDir,
		Rev:      params.Arguments.Rev,
		Deep:     params.Arguments.Deep,
		NoAI:     params.Arguments.NoAI,
		NoGitHub: params.Arguments.NoGitHub,
		Model:    params.Arguments.Model,
	}, nil)
	if err != nil {
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"isError": true,
				"content": []map[string]any{
					{"type": "text", "text": "git-why error: " + err.Error()},
				},
			},
		}
	}

	return rpcResponse{
		JSONRPC: "2.0",
		ID:      req.ID,
		Result: map[string]any{
			"content": []map[string]any{
				{"type": "text", "text": ui.RenderMarkdown(report)},
			},
		},
	}
}
