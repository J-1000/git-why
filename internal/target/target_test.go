package target

import "testing"

func TestParse(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		wantKind  Kind
		wantPath  string
		wantStart int
		wantEnd   int
		wantSym   string
		wantErr   bool
	}{
		{
			name:     "plain file",
			input:    "internal/auth.go",
			wantKind: KindFile,
			wantPath: "internal/auth.go",
		},
		{
			name:      "single line",
			input:     "internal/auth.go:42",
			wantKind:  KindLine,
			wantPath:  "internal/auth.go",
			wantStart: 42,
			wantEnd:   42,
		},
		{
			name:      "explicit line range",
			input:     "internal/auth.go:10-25",
			wantKind:  KindRange,
			wantPath:  "internal/auth.go",
			wantStart: 10,
			wantEnd:   25,
		},
		{
			name:      "relative line range",
			input:     "internal/auth.go:10,+5",
			wantKind:  KindRange,
			wantPath:  "internal/auth.go",
			wantStart: 10,
			wantEnd:   15,
		},
		{
			name:     "symbol name",
			input:    "internal/auth.go:VerifyToken",
			wantKind: KindSymbol,
			wantPath: "internal/auth.go",
			wantSym:  "VerifyToken",
		},
		{
			name:     "windows path without selector",
			input:    `C:\repo\main.go`,
			wantKind: KindFile,
			wantPath: `C:\repo\main.go`,
		},
		{
			name:      "windows path with line",
			input:     `C:\repo\main.go:12`,
			wantKind:  KindLine,
			wantPath:  `C:\repo\main.go`,
			wantStart: 12,
			wantEnd:   12,
		},
		{
			name:    "empty target",
			input:   "   ",
			wantErr: true,
		},
		{
			name:    "reversed range",
			input:   "a.go:30-10",
			wantErr: true,
		},
		{
			name:    "zero line",
			input:   "a.go:0",
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Parse(tc.input)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q, got %+v", tc.input, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for %q: %v", tc.input, err)
			}
			if got.Kind != tc.wantKind || got.Path != tc.wantPath || got.StartLine != tc.wantStart || got.EndLine != tc.wantEnd || got.Symbol != tc.wantSym {
				t.Fatalf("Parse(%q) = %+v, want kind=%s path=%s start=%d end=%d sym=%s",
					tc.input, got, tc.wantKind, tc.wantPath, tc.wantStart, tc.wantEnd, tc.wantSym)
			}
		})
	}
}
