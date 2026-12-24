// Package fmt implements a deterministic, idempotent, comment-preserving
// canonical formatter for Kora source files using only the Go stdlib and
// Kora's own parser for syntax validation.
package fmt

import (
	"fmt"
	"strings"

	"kora/internal/diag"
	"kora/internal/parser"
)

// Format returns the canonically formatted Kora source code.
// It refuses to format source with syntax errors, returning an error instead.
func Format(file, src string) (string, error) {
	var diags diag.Bag
	parser.Parse(file, src, &diags)
	if diags.HasErrors() {
		return "", fmt.Errorf("cannot format %s: source contains syntax errors\n%s", file, diags.FormatHuman(src))
	}

	// Normalize CRLF/CR to LF and strip UTF-8 BOM only if not present (keep clean LF).
	norm := strings.ReplaceAll(src, "\r\n", "\n")
	norm = strings.ReplaceAll(norm, "\r", "\n")
	lines := strings.Split(norm, "\n")

	var out []string
	indent := 0
	prevBlank := true // avoid leading blank lines
	inBlockComment := false

	for _, raw := range lines {
		if inBlockComment {
			out = append(out, strings.TrimRight(raw, " \t"))
			if strings.Contains(raw, "*/") {
				inBlockComment = false
			}
			prevBlank = false
			continue
		}

		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			if !prevBlank {
				out = append(out, "")
				prevBlank = true
			}
			continue
		}

		if strings.HasPrefix(trimmed, "/*") && !strings.Contains(trimmed, "*/") {
			out = append(out, strings.Repeat("    ", indent)+strings.TrimRight(trimmed, " \t"))
			inBlockComment = true
			prevBlank = false
			continue
		}

		// Dedent lines that begin with '}'.
		leadClose := 0
		for leadClose < len(trimmed) && trimmed[leadClose] == '}' {
			leadClose++
		}
		if leadClose > 0 {
			indent -= leadClose
			if indent < 0 {
				indent = 0
			}
		}

		formatted := canonicalizeLineSpacing(trimmed)
		out = append(out, strings.Repeat("    ", indent)+formatted)
		prevBlank = false

		// Update brace depth for subsequent lines (ignoring strings & comments).
		opens, closes := countBraces(trimmed)
		// Leading closes were already applied above.
		indent += opens - (closes - leadClose)
		if indent < 0 {
			indent = 0
		}
	}

	// Trim trailing blank lines and guarantee a single trailing '\n'.
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	if len(out) == 0 {
		return "\n", nil
	}
	return strings.Join(out, "\n") + "\n", nil
}

func countBraces(line string) (opens, closes int) {
	inStr := false
	escaped := false
	inBlock := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if inBlock {
			if ch == '*' && i+1 < len(line) && line[i+1] == '/' {
				inBlock = false
				i++
			}
			continue
		}
		if inStr {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				inStr = false
			}
			continue
		}
		if ch == '"' {
			inStr = true
			continue
		}
		if ch == '/' && i+1 < len(line) {
			if line[i+1] == '/' {
				break
			}
			if line[i+1] == '*' {
				inBlock = true
				i++
				continue
			}
		}
		if ch == '{' {
			opens++
		} else if ch == '}' {
			closes++
		}
	}
	return opens, closes
}

// canonicalizeLineSpacing normalizes whitespace around '->' / '=>' / ',' / ':'
// outside string literals and comments, while collapsing redundant interior
// spaces and preserving exact comment/string text.
func canonicalizeLineSpacing(line string) string {
	var b strings.Builder
	b.Grow(len(line) + 4)

	inStr := false
	escaped := false
	for i := 0; i < len(line); {
		ch := line[i]
		if inStr {
			b.WriteByte(ch)
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inStr = false
			}
			i++
			continue
		}
		if ch == '"' {
			inStr = true
			b.WriteByte(ch)
			i++
			continue
		}
		if ch == '/' && i+1 < len(line) && line[i+1] == '/' {
			// Preserve trailing line comment verbatim after a single space if preceded by code.
			cur := b.String()
			if len(cur) > 0 && cur[len(cur)-1] != ' ' {
				b.WriteByte(' ')
			}
			b.WriteString(strings.TrimRight(line[i:], " \t"))
			break
		}
		if ch == '/' && i+1 < len(line) && line[i+1] == '*' {
			end := strings.Index(line[i+2:], "*/")
			if end < 0 {
				b.WriteString(line[i:])
				break
			}
			b.WriteString(line[i : i+2+end+2])
			i = i + 2 + end + 2
			continue
		}
		// Collapse multiple horizontal spaces/tabs to a single space.
		if ch == ' ' || ch == '\t' {
			cur := b.String()
			if len(cur) > 0 && cur[len(cur)-1] != ' ' {
				b.WriteByte(' ')
			}
			for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
				i++
			}
			continue
		}
		// Ensure single space after ',' and ':' when followed by non-space.
		if ch == ',' || ch == ':' {
			// Remove space before ',' or ':'.
			cur := b.String()
			if len(cur) > 0 && cur[len(cur)-1] == ' ' {
				s := strings.TrimRight(cur, " ")
				b.Reset()
				b.WriteString(s)
			}
			b.WriteByte(ch)
			if i+1 < len(line) && line[i+1] != ' ' && line[i+1] != '\t' {
				b.WriteByte(' ')
			}
			i++
			continue
		}
		// Canonicalize '->' and '=>' with single surrounding spaces.
		if (ch == '-' && i+1 < len(line) && line[i+1] == '>') || (ch == '=' && i+1 < len(line) && line[i+1] == '>') {
			cur := b.String()
			if len(cur) > 0 && cur[len(cur)-1] != ' ' {
				b.WriteByte(' ')
			}
			b.WriteByte(ch)
			b.WriteByte('>')
			i += 2
			if i < len(line) && line[i] != ' ' && line[i] != '\t' {
				b.WriteByte(' ')
			}
			continue
		}
		// Ensure a single space before '{' when preceded by code.
		if ch == '{' {
			cur := b.String()
			if len(cur) > 0 && cur[len(cur)-1] != ' ' && cur[len(cur)-1] != '(' && cur[len(cur)-1] != '{' {
				b.WriteByte(' ')
			}
			b.WriteByte('{')
			i++
			continue
		}
		b.WriteByte(ch)
		i++
	}
	return strings.TrimRight(b.String(), " \t")
}
