package ui

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/J-1000/git-why/internal/archaeology"
)

// ANSI styles.
const (
	reset   = "\033[0m"
	bold    = "\033[1m"
	dim     = "\033[2m"
	cyan    = "\033[36m"
	blue    = "\033[34m"
	green   = "\033[32m"
	yellow  = "\033[33m"
	red     = "\033[31m"
	magenta = "\033[35m"
	bgRed   = "\033[41;97m"
	bgYel   = "\033[43;30m"
	bgGrn   = "\033[42;30m"
	bgCyan  = "\033[46;30m"
)

// IsTTY returns true if f is connected to an interactive terminal.
func IsTTY(f *os.File) bool {
	if f == nil {
		return false
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

// ShouldUseColor determines whether ANSI color codes should be emitted.
func ShouldUseColor(noColorFlag bool, out *os.File) bool {
	if noColorFlag || os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return false
	}
	return IsTTY(out)
}

type styler struct {
	color bool
}

func (s styler) wrap(code, text string) string {
	if !s.color || text == "" {
		return text
	}
	return code + text + reset
}

func (s styler) riskBadge(level string) string {
	upper := strings.ToUpper(strings.TrimSpace(level))
	if upper == "" {
		upper = "UNKNOWN"
	}
	if !s.color {
		return "[" + upper + "]"
	}
	switch upper {
	case "HIGH":
		return bgRed + bold + " " + upper + " " + reset
	case "MEDIUM":
		return bgYel + bold + " " + upper + " " + reset
	case "LOW":
		return bgGrn + bold + " " + upper + " " + reset
	default:
		return bgCyan + bold + " " + upper + " " + reset
	}
}

// RenderTerminal formats a Report into a crisp, readable terminal presentation.
func RenderTerminal(r *archaeology.Report, useColor bool, showSnippet bool) string {
	st := styler{color: useColor}
	var b strings.Builder

	// Header banner.
	title := fmt.Sprintf(" git-why  %s ", r.Target.Display())
	rule := strings.Repeat("─", 66)
	b.WriteString(st.wrap(cyan, "╭"+rule+"╮") + "\n")
	b.WriteString(st.wrap(cyan, "│") + st.wrap(bold+cyan, title) + "\n")

	metaParts := []string{}
	if r.Repo.Branch != "" {
		metaParts = append(metaParts, "branch "+r.Repo.Branch)
	}
	if r.Evidence != nil {
		metaParts = append(metaParts, fmt.Sprintf("%d commit(s)", len(r.Evidence.Commits)))
	}
	if len(r.PRs) > 0 {
		metaParts = append(metaParts, fmt.Sprintf("%d PR/issue(s)", len(r.PRs)))
	}
	if r.Provider != "" && r.Model != "" {
		metaParts = append(metaParts, r.Provider+"/"+r.Model)
	} else {
		metaParts = append(metaParts, "forensics only (--no-ai)")
	}
	b.WriteString(st.wrap(cyan, "│") + " " + st.wrap(dim, strings.Join(metaParts, "  •  ")) + "\n")
	b.WriteString(st.wrap(cyan, "╰"+rule+"╯") + "\n")

	if r.Evidence != nil && r.Evidence.UncommittedLines > 0 {
		b.WriteString("\n" + st.wrap(yellow, fmt.Sprintf("⚠  %d line(s) in this target have uncommitted local modifications.", r.Evidence.UncommittedLines)) + "\n")
	}

	if showSnippet && r.Evidence != nil && r.Evidence.Snippet != "" {
		b.WriteString("\n" + st.wrap(bold+blue, "CODE CONTEXT") + "\n")
		for _, line := range strings.Split(r.Evidence.Snippet, "\n") {
			if strings.HasPrefix(line, ">") {
				b.WriteString("  " + st.wrap(bold+yellow, line) + "\n")
			} else {
				b.WriteString("  " + st.wrap(dim, line) + "\n")
			}
		}
	}

	// AI Analysis section.
	if r.Analysis != nil {
		a := r.Analysis
		if a.RawFallback != "" {
			b.WriteString("\n" + st.wrap(bold+cyan, "ANALYSIS") + "\n")
			b.WriteString(indentBlock(a.RawFallback, "  ") + "\n")
		} else {
			if a.TLDR != "" {
				b.WriteString("\n" + st.wrap(bold+cyan, "TL;DR") + "\n")
				b.WriteString(indentBlock(st.wrap(bold, wrapText(a.TLDR, 78)), "  ") + "\n")
			}

			if a.Origin != "" {
				b.WriteString("\n" + st.wrap(bold+green, "ORIGIN") + "\n")
				b.WriteString(indentBlock(wrapText(a.Origin, 78), "  ") + "\n")
			}

			if len(a.Evolution) > 0 {
				b.WriteString("\n" + st.wrap(bold+magenta, "EVOLUTION TIMELINE") + "\n")
				for i, ev := range a.Evolution {
					connector := "│"
					if i == len(a.Evolution)-1 {
						connector = " "
					}
					header := st.wrap(yellow+bold, ev.Commit)
					if ev.Date != "" {
						header += " " + st.wrap(dim, "("+ev.Date+")")
					}
					if ev.PR != "" {
						header += " " + st.wrap(cyan, ev.PR)
					}
					b.WriteString("  " + st.wrap(magenta, "●") + " " + header + "\n")
					wrapped := wrapText(ev.Impact, 74)
					for _, wl := range strings.Split(wrapped, "\n") {
						b.WriteString("  " + st.wrap(dim, connector) + "   " + wl + "\n")
					}
				}
			}

			if len(a.DesignDecisions) > 0 {
				b.WriteString("\n" + st.wrap(bold+blue, "CONSTRAINTS & DESIGN DECISIONS") + "\n")
				for _, d := range a.DesignDecisions {
					wrapped := wrapText(d, 74)
					lines := strings.Split(wrapped, "\n")
					b.WriteString("  " + st.wrap(blue, "•") + " " + lines[0] + "\n")
					for _, cont := range lines[1:] {
						b.WriteString("    " + cont + "\n")
					}
				}
			}

			b.WriteString("\n" + st.wrap(bold, "REFACTOR RISK  ") + st.riskBadge(a.RiskLevel) +
				"   " + st.wrap(dim, "Confidence: "+a.Confidence) + "\n")
			if a.RiskExplanation != "" {
				b.WriteString(indentBlock(wrapText(a.RiskExplanation, 78), "  ") + "\n")
			}
		}
	}

	// Linked GitHub PRs / Issues.
	if len(r.PRs) > 0 {
		b.WriteString("\n" + st.wrap(bold+cyan, "LINKED GITHUB CONTEXT") + "\n")
		for _, pr := range r.PRs {
			kind := "Issue"
			if pr.IsPR {
				kind = "PR"
			}
			b.WriteString(fmt.Sprintf("  %s %s %s\n",
				st.wrap(cyan+bold, fmt.Sprintf("%s #%d", kind, pr.Number)),
				pr.Title,
				st.wrap(dim, "("+pr.URL+")"),
			))
		}
	}

	// Raw forensic commits (detailed in --no-ai mode, compact sources list in AI mode).
	if r.Evidence != nil && len(r.Evidence.Commits) > 0 {
		heading := "SOURCES (COMMITS)"
		if r.Analysis == nil {
			heading = "COMMIT HISTORY (OLDEST → NEWEST)"
		}
		b.WriteString("\n" + st.wrap(bold+dim, heading) + "\n")
		for i, c := range r.Evidence.Commits {
			dateStr := "unknown"
			if !c.Date.IsZero() {
				dateStr = c.Date.Format("2006-01-02")
			}
			tag := ""
			if i == 0 {
				tag += " " + st.wrap(green, "[origin]")
			}
			if c.IsNoise {
				tag += " " + st.wrap(dim, "[noise: "+c.NoiseReason+"]")
			}
			b.WriteString(fmt.Sprintf("  %s  %s  %s  %s%s\n",
				st.wrap(yellow, c.ShortSHA),
				st.wrap(dim, dateStr),
				c.Subject,
				st.wrap(dim, "— "+c.Author),
				tag,
			))
			if r.Analysis == nil && c.Body != "" {
				b.WriteString(indentBlock(st.wrap(dim, wrapText(c.Body, 72)), "    ") + "\n")
			}
		}
	}

	if len(r.Warnings) > 0 {
		b.WriteString("\n")
		for _, w := range r.Warnings {
			b.WriteString(st.wrap(dim, "note: "+w) + "\n")
		}
	}

	return b.String()
}

// RenderMarkdown formats a Report as clean GitHub-flavored Markdown.
func RenderMarkdown(r *archaeology.Report) string {
	var b strings.Builder

	fmt.Fprintf(&b, "## `git why %s`\n\n", r.Target.Display())
	meta := []string{fmt.Sprintf("**File:** `%s`", r.Repo.RelPath)}
	if r.Repo.Branch != "" {
		meta = append(meta, fmt.Sprintf("**Branch:** `%s`", r.Repo.Branch))
	}
	if r.Provider != "" && r.Model != "" {
		meta = append(meta, fmt.Sprintf("**Model:** `%s/%s`", r.Provider, r.Model))
	}
	b.WriteString(strings.Join(meta, " | ") + "\n\n")

	if r.Analysis != nil {
		a := r.Analysis
		if a.RawFallback != "" {
			b.WriteString(a.RawFallback + "\n\n")
		} else {
			if a.TLDR != "" {
				fmt.Fprintf(&b, "> **TL;DR:** %s\n\n", a.TLDR)
			}
			if a.Origin != "" {
				fmt.Fprintf(&b, "### Origin\n%s\n\n", a.Origin)
			}
			if len(a.Evolution) > 0 {
				b.WriteString("### Evolution\n")
				for _, ev := range a.Evolution {
					prStr := ""
					if ev.PR != "" {
						prStr = " (" + ev.PR + ")"
					}
					fmt.Fprintf(&b, "- **`%s`** (%s)%s — %s\n", ev.Commit, ev.Date, prStr, ev.Impact)
				}
				b.WriteString("\n")
			}
			if len(a.DesignDecisions) > 0 {
				b.WriteString("### Constraints & Design Decisions\n")
				for _, d := range a.DesignDecisions {
					fmt.Fprintf(&b, "- %s\n", d)
				}
				b.WriteString("\n")
			}
			fmt.Fprintf(&b, "### Refactor Risk: **%s** *(Confidence: %s)*\n%s\n\n", a.RiskLevel, a.Confidence, a.RiskExplanation)
		}
	}

	if len(r.PRs) > 0 {
		b.WriteString("### Linked GitHub PRs / Issues\n")
		for _, pr := range r.PRs {
			fmt.Fprintf(&b, "- [#%d %s](%s) (`%s`)\n", pr.Number, pr.Title, pr.URL, pr.State)
		}
		b.WriteString("\n")
	}

	if r.Evidence != nil && len(r.Evidence.Commits) > 0 {
		b.WriteString("### Commits Analyzed\n")
		for _, c := range r.Evidence.Commits {
			dateStr := "unknown"
			if !c.Date.IsZero() {
				dateStr = c.Date.Format("2006-01-02")
			}
			noise := ""
			if c.IsNoise {
				noise = fmt.Sprintf(" *(noise: %s)*", c.NoiseReason)
			}
			fmt.Fprintf(&b, "- `%s` (%s) %s — *%s*%s\n", c.ShortSHA, dateStr, c.Subject, c.Author, noise)
		}
	}

	return b.String()
}

// RenderJSON serializes a Report as pretty-printed JSON.
func RenderJSON(r *archaeology.Report) (string, error) {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return "", err
	}
	return string(data) + "\n", nil
}

// Spinner renders a lightweight status spinner on stderr when interactive.
type Spinner struct {
	out     io.Writer
	enabled bool
	mu      sync.Mutex
	msg     string
	stopCh  chan struct{}
	doneCh  chan struct{}
}

// NewSpinner starts a spinner if enabled is true.
func NewSpinner(out io.Writer, enabled bool, initialMsg string) *Spinner {
	s := &Spinner{
		out:     out,
		enabled: enabled,
		msg:     initialMsg,
		stopCh:  make(chan struct{}),
		doneCh:  make(chan struct{}),
	}
	if !enabled {
		close(s.doneCh)
		return s
	}
	go s.loop()
	return s
}

func (s *Spinner) loop() {
	defer close(s.doneCh)
	frames := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	ticker := time.NewTicker(80 * time.Millisecond)
	defer ticker.Stop()

	i := 0
	for {
		select {
		case <-s.stopCh:
			fmt.Fprintf(s.out, "\r\033[K")
			return
		case <-ticker.C:
			s.mu.Lock()
			msg := s.msg
			s.mu.Unlock()
			fmt.Fprintf(s.out, "\r\033[K%s%s%s %s", cyan, frames[i%len(frames)], reset, msg)
			i++
		}
	}
}

// Update changes the displayed spinner message.
func (s *Spinner) Update(msg string) {
	s.mu.Lock()
	s.msg = msg
	s.mu.Unlock()
}

// Stop halts and clears the spinner line.
func (s *Spinner) Stop() {
	if !s.enabled {
		return
	}
	select {
	case <-s.stopCh:
	default:
		close(s.stopCh)
	}
	<-s.doneCh
}

func indentBlock(s, prefix string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = prefix + l
	}
	return strings.Join(lines, "\n")
}

func wrapText(text string, width int) string {
	if width <= 10 {
		return text
	}
	var out []string
	for _, para := range strings.Split(text, "\n") {
		words := strings.Fields(para)
		if len(words) == 0 {
			out = append(out, "")
			continue
		}
		var line strings.Builder
		line.WriteString(words[0])
		for _, w := range words[1:] {
			if line.Len()+1+len(w) > width {
				out = append(out, line.String())
				line.Reset()
				line.WriteString(w)
			} else {
				line.WriteByte(' ')
				line.WriteString(w)
			}
		}
		out = append(out, line.String())
	}
	return strings.Join(out, "\n")
}
