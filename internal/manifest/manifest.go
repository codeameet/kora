// Package manifest parses Kora's minimal stdlib-only kora.toml project manifest.
package manifest

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// FileName is the standard project manifest filename.
const FileName = "kora.toml"

// DefaultEntry is the default entry file when [package].entry is omitted.
const DefaultEntry = "src/main.kora"

// Manifest represents a parsed kora.toml file.
type Manifest struct {
	Root         string   // directory containing kora.toml
	Name         string   // [package].name (required)
	Version      string   // [package].version
	Entry        string   // [package].entry (default: src/main.kora)
	Target       string   // [package].target
	Freestanding bool     // [package].freestanding
	Links        []string // [package].links
}

// EntryPath returns the absolute/joined path to the manifest's entry file.
func (m *Manifest) EntryPath() string {
	entry := m.Entry
	if entry == "" {
		entry = DefaultEntry
	}
	return filepath.Join(m.Root, filepath.FromSlash(entry))
}

// ResolvedLinks returns each link path joined with m.Root when relative.
func (m *Manifest) ResolvedLinks() []string {
	if len(m.Links) == 0 {
		return nil
	}
	out := make([]string, len(m.Links))
	for i, l := range m.Links {
		if filepath.IsAbs(l) {
			out[i] = l
		} else {
			out[i] = filepath.Join(m.Root, filepath.FromSlash(l))
		}
	}
	return out
}

// Discover loads kora.toml from dir if it exists. Returns (nil, nil) when no
// kora.toml is present.
func Discover(dir string) (*Manifest, error) {
	path := filepath.Join(dir, FileName)
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%s is a directory, expected a file", path)
	}
	return Load(path)
}

// Load reads and parses a kora.toml file from path.
func Load(path string) (*Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	m, err := Parse(string(data))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	m.Root = filepath.Dir(path)
	return m, nil
}

// Parse parses the contents of a kora.toml file.
func Parse(src string) (*Manifest, error) {
	m := &Manifest{
		Entry: DefaultEntry,
	}
	section := ""
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	for i, raw := range lines {
		lineNo := i + 1
		line := strings.TrimSpace(stripTOMLComment(raw))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") {
			if !strings.HasSuffix(line, "]") {
				return nil, fmt.Errorf("line %d: unclosed section header %q", lineNo, line)
			}
			sec := strings.TrimSpace(line[1 : len(line)-1])
			if sec != "package" {
				return nil, fmt.Errorf("line %d: unsupported section [%s] (only [package] is supported)", lineNo, sec)
			}
			section = sec
			continue
		}
		if section != "package" {
			return nil, fmt.Errorf("line %d: expected [package] section before key-value pair", lineNo)
		}
		eq := strings.IndexByte(line, '=')
		if eq < 0 {
			return nil, fmt.Errorf("line %d: expected 'key = value', got %q", lineNo, line)
		}
		key := strings.TrimSpace(line[:eq])
		val := strings.TrimSpace(line[eq+1:])
		switch key {
		case "name":
			s, err := parseTOMLString(val)
			if err != nil {
				return nil, fmt.Errorf("line %d: invalid 'name': %w", lineNo, err)
			}
			m.Name = s
		case "version":
			s, err := parseTOMLString(val)
			if err != nil {
				return nil, fmt.Errorf("line %d: invalid 'version': %w", lineNo, err)
			}
			m.Version = s
		case "entry":
			s, err := parseTOMLString(val)
			if err != nil {
				return nil, fmt.Errorf("line %d: invalid 'entry': %w", lineNo, err)
			}
			m.Entry = s
		case "target":
			s, err := parseTOMLString(val)
			if err != nil {
				return nil, fmt.Errorf("line %d: invalid 'target': %w", lineNo, err)
			}
			m.Target = s
		case "freestanding":
			b, err := strconv.ParseBool(val)
			if err != nil {
				return nil, fmt.Errorf("line %d: invalid 'freestanding' boolean %q", lineNo, val)
			}
			m.Freestanding = b
		case "links":
			arr, err := parseTOMLStringArray(val)
			if err != nil {
				return nil, fmt.Errorf("line %d: invalid 'links': %w", lineNo, err)
			}
			m.Links = arr
		default:
			return nil, fmt.Errorf("line %d: unknown [package] key %q", lineNo, key)
		}
	}
	if strings.TrimSpace(m.Name) == "" {
		return nil, fmt.Errorf("missing required [package].name")
	}
	return m, nil
}

func stripTOMLComment(line string) string {
	inQuote := false
	escaped := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if inQuote {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				inQuote = false
			}
			continue
		}
		if ch == '"' {
			inQuote = true
			continue
		}
		if ch == '#' {
			return line[:i]
		}
	}
	return line
}

func parseTOMLString(val string) (string, error) {
	if len(val) < 2 || val[0] != '"' || val[len(val)-1] != '"' {
		return "", fmt.Errorf("expected double-quoted string, got %q", val)
	}
	return strconv.Unquote(val)
}

func parseTOMLStringArray(val string) ([]string, error) {
	if len(val) < 2 || val[0] != '[' || val[len(val)-1] != ']' {
		return nil, fmt.Errorf("expected array [...], got %q", val)
	}
	inner := strings.TrimSpace(val[1 : len(val)-1])
	if inner == "" {
		return nil, nil
	}
	var out []string
	var cur strings.Builder
	inQuote := false
	escaped := false
	flush := func() error {
		tok := strings.TrimSpace(cur.String())
		cur.Reset()
		if tok == "" {
			return nil
		}
		s, err := parseTOMLString(tok)
		if err != nil {
			return err
		}
		out = append(out, s)
		return nil
	}
	for i := 0; i < len(inner); i++ {
		ch := inner[i]
		if inQuote {
			cur.WriteByte(ch)
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				inQuote = false
			}
			continue
		}
		if ch == '"' {
			inQuote = true
			cur.WriteByte(ch)
			continue
		}
		if ch == ',' {
			if err := flush(); err != nil {
				return nil, err
			}
			continue
		}
		cur.WriteByte(ch)
	}
	if inQuote {
		return nil, fmt.Errorf("unterminated string in array")
	}
	if err := flush(); err != nil {
		return nil, err
	}
	return out, nil
}
