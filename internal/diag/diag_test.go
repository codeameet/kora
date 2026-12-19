package diag

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestFormatHumanIncludesLocationAndCode(t *testing.T) {
	src := "fn main() {\n    let x = 1\n    let y = x + true\n}\n"
	var bag Bag
	bag.Add(
		Span{File: "test.kora", Line: 3, Col: 5, Offset: 27, EndOffset: 43},
		"E2001",
		"cannot add i64 and bool",
		"convert bool explicitly or fix operand",
	)

	if !bag.HasErrors() {
		t.Fatalf("expected HasErrors() to be true")
	}

	got := bag.FormatHuman(src)
	checks := []string{
		"test.kora:3:5: error [E2001]: cannot add i64 and bool",
		"    let y = x + true",
		"    ^",
		"  suggestion: convert bool explicitly or fix operand",
	}
	for _, want := range checks {
		if !strings.Contains(got, want) {
			t.Errorf("FormatHuman output missing %q\nfull output:\n%s", want, got)
		}
	}
}

func TestFormatJSONSchema(t *testing.T) {
	var bag Bag
	bag.Add(
		Span{File: "main.kora", Line: 2, Col: 9, Offset: 15, EndOffset: 18},
		"E1001",
		"unterminated string literal",
		"close the string with '\"'",
	)

	raw, err := bag.FormatJSON()
	if err != nil {
		t.Fatalf("FormatJSON returned unexpected error: %v", err)
	}

	var entries []map[string]any
	if err := json.Unmarshal([]byte(raw), &entries); err != nil {
		t.Fatalf("FormatJSON output is not valid JSON array: %v\nraw: %s", err, raw)
	}
	if len(entries) != 1 {
		t.Fatalf("expected 1 diagnostic entry, got %d", len(entries))
	}

	expectedKeys := []string{"file", "line", "col", "code", "severity", "message", "suggestion"}
	entry := entries[0]
	if len(entry) != len(expectedKeys) {
		t.Fatalf("expected %d keys, got %d: %v", len(expectedKeys), len(entry), entry)
	}
	for _, k := range expectedKeys {
		if _, ok := entry[k]; !ok {
			t.Errorf("missing expected JSON key %q in %v", k, entry)
		}
	}
	if entry["file"] != "main.kora" || entry["code"] != "E1001" || entry["severity"] != "error" {
		t.Errorf("unexpected field values: %v", entry)
	}
}

func TestEmptyBagAndEdgeCases(t *testing.T) {
	var empty Bag
	if empty.HasErrors() {
		t.Errorf("empty bag should not have errors")
	}
	if len(empty.All()) != 0 {
		t.Errorf("empty bag All() should be empty")
	}
	raw, err := empty.FormatJSON()
	if err != nil {
		t.Fatalf("empty FormatJSON error: %v", err)
	}
	if strings.TrimSpace(raw) != "[]" {
		t.Errorf("expected empty JSON array [], got %q", raw)
	}
	if out := empty.FormatHuman(""); out != "" {
		t.Errorf("expected empty human output, got %q", out)
	}

	// CRLF handling, warning via NewFromSpan, and out-of-range line safety.
	var bag Bag
	warn := NewFromSpan(
		Span{File: "crlf.kora", Line: 2, Col: 3},
		"W0001",
		SeverityWarning,
		"unused variable",
		"",
	)
	bag.AddDiagnostic(warn)
	if bag.HasErrors() {
		t.Errorf("warning-only bag should not report HasErrors()")
	}

	crlfSrc := "line1\r\n  let a = 1\r\n"
	human := bag.FormatHuman(crlfSrc)
	if !strings.Contains(human, "crlf.kora:2:3: warning [W0001]: unused variable") {
		t.Errorf("unexpected warning format:\n%s", human)
	}
	if strings.Contains(human, "\r") {
		t.Errorf("FormatHuman should strip CR from CRLF lines:\n%q", human)
	}
	if strings.Contains(human, "suggestion:") {
		t.Errorf("empty suggestion should not emit suggestion line:\n%s", human)
	}
	if !strings.Contains(human, "  ^\n") && !strings.Contains(human, "  ^") {
		t.Errorf("expected caret at col 3:\n%s", human)
	}

	var oob Bag
	oob.Add(Span{File: "oob.kora", Line: 99, Col: 1}, "E9999", "eof error", "")
	if got := oob.FormatHuman("only one line"); !strings.Contains(got, "oob.kora:99:1: error [E9999]: eof error") {
		t.Errorf("out-of-range line formatting failed:\n%s", got)
	}
}

func TestFormatHumanStripsLeadingUTF8BOM(t *testing.T) {
	// Line 1 has a leading UTF-8 BOM followed by a tab and statement.
	// Col 2 points to 'l' in "let" (after the single tab, NOT shifted by BOM).
	src := "\xef\xbb\xbf\tlet x = 1\nline2\n"
	var bag Bag
	bag.Add(
		Span{File: "bom.kora", Line: 1, Col: 2, Offset: 4, EndOffset: 7},
		"E2001",
		"unexpected token",
		"",
	)

	got := bag.FormatHuman(src)
	if strings.Contains(got, "\xef\xbb\xbf") {
		t.Errorf("FormatHuman should strip leading UTF-8 BOM from line 1 snippet:\n%q", got)
	}
	wantLines := []string{
		"bom.kora:1:2: error [E2001]: unexpected token",
		"\tlet x = 1",
		"\t^",
	}
	for _, want := range wantLines {
		if !strings.Contains(got, want) {
			t.Errorf("FormatHuman output missing %q\nfull output:\n%q", want, got)
		}
	}

	// Also verify caret aligns cleanly with no tab after BOM.
	src2 := "\xef\xbb\xbflet x = @\n"
	var bag2 Bag
	bag2.Add(Span{File: "bom2.kora", Line: 1, Col: 9, Offset: 11, EndOffset: 12}, "E1004", "unexpected character '@'", "")
	got2 := bag2.FormatHuman(src2)
	if strings.Contains(got2, "\xef\xbb\xbf") {
		t.Errorf("FormatHuman should strip leading UTF-8 BOM:\n%q", got2)
	}
	if !strings.Contains(got2, "\nlet x = @\n        ^\n") {
		t.Errorf("unexpected line/caret alignment after BOM:\n%q", got2)
	}
}
