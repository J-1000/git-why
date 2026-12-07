package target

import (
	"fmt"
	"strconv"
	"strings"
)

// Kind represents the granularity of a git-why target.
type Kind string

const (
	KindFile   Kind = "file"
	KindLine   Kind = "line"
	KindRange  Kind = "range"
	KindSymbol Kind = "symbol"
)

// Spec is a parsed target such as "src/auth.go:42-68" or "src/auth.go:VerifyToken".
type Spec struct {
	Raw       string `json:"raw"`
	Path      string `json:"path"`
	Kind      Kind   `json:"kind"`
	StartLine int    `json:"start_line,omitempty"`
	EndLine   int    `json:"end_line,omitempty"`
	Symbol    string `json:"symbol,omitempty"`
}

// Parse parses a target specification.
// Supported forms:
//   - path/to/file.go
//   - path/to/file.go:42
//   - path/to/file.go:42-68
//   - path/to/file.go:42,+10
//   - path/to/file.go:FunctionName
func Parse(raw string) (Spec, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return Spec{}, fmt.Errorf("empty target: expected <file>, <file>:<line>, <file>:<start>-<end>, or <file>:<symbol>")
	}

	pathPart, selector, hasSelector := splitTarget(trimmed)
	if pathPart == "" {
		return Spec{}, fmt.Errorf("invalid target %q: missing file path", raw)
	}

	spec := Spec{
		Raw:  trimmed,
		Path: pathPart,
		Kind: KindFile,
	}

	if !hasSelector || selector == "" {
		return spec, nil
	}

	// Relative range: 42,+10
	if strings.Contains(selector, ",+") {
		parts := strings.SplitN(selector, ",+", 2)
		start, err1 := strconv.Atoi(parts[0])
		delta, err2 := strconv.Atoi(parts[1])
		if err1 != nil || err2 != nil || start < 1 || delta < 0 {
			return Spec{}, fmt.Errorf("invalid line range %q in target %q", selector, raw)
		}
		spec.Kind = KindRange
		spec.StartLine = start
		spec.EndLine = start + delta
		return spec, nil
	}

	// Explicit range: 42-68
	if strings.Contains(selector, "-") {
		parts := strings.SplitN(selector, "-", 2)
		start, err1 := strconv.Atoi(parts[0])
		end, err2 := strconv.Atoi(parts[1])
		if err1 == nil && err2 == nil {
			if start < 1 || end < start {
				return Spec{}, fmt.Errorf("invalid line range %d-%d in target %q: must satisfy 1 <= start <= end", start, end, raw)
			}
			spec.Kind = KindRange
			spec.StartLine = start
			spec.EndLine = end
			return spec, nil
		}
		// Fall through if the hyphen is part of something non-numeric; reject invalid symbols with hyphens if numeric prefix.
		if err1 == nil || err2 == nil {
			return Spec{}, fmt.Errorf("invalid line range %q in target %q", selector, raw)
		}
	}

	// Single line: 42
	if line, err := strconv.Atoi(selector); err == nil {
		if line < 1 {
			return Spec{}, fmt.Errorf("invalid line number %d in target %q: must be >= 1", line, raw)
		}
		spec.Kind = KindLine
		spec.StartLine = line
		spec.EndLine = line
		return spec, nil
	}

	// Symbol / function name: VerifyToken
	spec.Kind = KindSymbol
	spec.Symbol = selector
	return spec, nil
}

// splitTarget splits on the last colon while preserving Windows drive letters like C:\foo.
func splitTarget(s string) (pathPart, selector string, ok bool) {
	idx := strings.LastIndex(s, ":")
	if idx == -1 {
		return s, "", false
	}
	// Preserve Windows drive prefix like "C:\path" or "C:/path".
	if idx == 1 && len(s) > 2 && (s[2] == '\\' || s[2] == '/') {
		return s, "", false
	}
	return s[:idx], s[idx+1:], true
}

// Display returns a human-readable target label.
func (s Spec) Display() string {
	switch s.Kind {
	case KindLine:
		return fmt.Sprintf("%s:%d", s.Path, s.StartLine)
	case KindRange:
		return fmt.Sprintf("%s:%d-%d", s.Path, s.StartLine, s.EndLine)
	case KindSymbol:
		return fmt.Sprintf("%s:%s", s.Path, s.Symbol)
	default:
		return s.Path
	}
}
