// Package diag provides source spans, structured diagnostics, and human/JSON formatters.
package diag

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Span represents a 1-based line/column source range and 0-based byte offsets.
type Span struct {
	File      string
	Line      int
	Col       int
	Offset    int
	EndOffset int
}

// Severity classifies a diagnostic's impact on compilation.
type Severity string

const (
	SeverityError   Severity = "error"
	SeverityWarning Severity = "warning"
)

// Diagnostic describes a compiler error or warning at a source location.
type Diagnostic struct {
	File       string   `json:"file"`
	Line       int      `json:"line"`
	Col        int      `json:"col"`
	Code       string   `json:"code"`
	Severity   Severity `json:"severity"`
	Message    string   `json:"message"`
	Suggestion string   `json:"suggestion"`
}

// NewFromSpan constructs a Diagnostic from a Span and metadata.
func NewFromSpan(span Span, code string, sev Severity, msg string, suggestion string) Diagnostic {
	return Diagnostic{
		File:       span.File,
		Line:       span.Line,
		Col:        span.Col,
		Code:       code,
		Severity:   sev,
		Message:    msg,
		Suggestion: suggestion,
	}
}

// Bag collects diagnostics emitted during compilation stages.
type Bag struct {
	items []Diagnostic
}

// Add appends an error diagnostic to the bag.
func (b *Bag) Add(span Span, code string, msg string, suggestion string) {
	b.items = append(b.items, NewFromSpan(span, code, SeverityError, msg, suggestion))
}

// AddDiagnostic appends a pre-constructed diagnostic (such as a warning) to the bag.
func (b *Bag) AddDiagnostic(d Diagnostic) {
	b.items = append(b.items, d)
}

// HasErrors reports whether any recorded diagnostic has SeverityError.
func (b *Bag) HasErrors() bool {
	for _, d := range b.items {
		if d.Severity == SeverityError {
			return true
		}
	}
	return false
}

// All returns a copy of all diagnostics in insertion order.
func (b *Bag) All() []Diagnostic {
	if len(b.items) == 0 {
		return nil
	}
	out := make([]Diagnostic, len(b.items))
	copy(out, b.items)
	return out
}

// FormatHuman renders all diagnostics with optional source line context and carets.
func (b *Bag) FormatHuman(src string) string {
	if len(b.items) == 0 {
		return ""
	}
	lines := splitLines(src)
	if len(lines) > 0 {
		lines[0] = strings.TrimPrefix(lines[0], "\xef\xbb\xbf")
	}
	var sb strings.Builder
	for _, d := range b.items {
		sev := d.Severity
		if sev == "" {
			sev = SeverityError
		}
		fmt.Fprintf(&sb, "%s:%d:%d: %s [%s]: %s\n", d.File, d.Line, d.Col, sev, d.Code, d.Message)
		if d.Line >= 1 && d.Line <= len(lines) {
			line := lines[d.Line-1]
			sb.WriteString(line)
			sb.WriteByte('\n')
			sb.WriteString(caretLine(line, d.Col))
			sb.WriteByte('\n')
		}
		if d.Suggestion != "" {
			fmt.Fprintf(&sb, "  suggestion: %s\n", d.Suggestion)
		}
	}
	return sb.String()
}

// FormatJSON serializes all diagnostics as a JSON array (returning "[]" when empty).
func (b *Bag) FormatJSON() (string, error) {
	items := b.items
	if items == nil {
		items = []Diagnostic{}
	}
	data, err := json.MarshalIndent(items, "", "  ")
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func splitLines(src string) []string {
	if src == "" {
		return nil
	}
	normalized := strings.ReplaceAll(src, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, "\r")
	}
	return lines
}

func caretLine(line string, col int) string {
	if col < 1 {
		col = 1
	}
	var sb strings.Builder
	runes := []rune(line)
	for i := 0; i < col-1; i++ {
		if i < len(runes) && runes[i] == '\t' {
			sb.WriteByte('\t')
		} else {
			sb.WriteByte(' ')
		}
	}
	sb.WriteByte('^')
	return sb.String()
}
