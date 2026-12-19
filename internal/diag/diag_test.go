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
