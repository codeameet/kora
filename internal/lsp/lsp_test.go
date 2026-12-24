package lsp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"testing"
)

func sendRPC(t *testing.T, buf *bytes.Buffer, msg any) {
	t.Helper()
	if err := writeMessage(buf, msg); err != nil {
		t.Fatal(err)
	}
}

func TestLSPDiagnosticsAndFormatting(t *testing.T) {
	var in bytes.Buffer
	sendRPC(t, &in, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{}})
	sendRPC(t, &in, map[string]any{
		"jsonrpc": "2.0",
		"method":  "textDocument/didOpen",
		"params": map[string]any{
			"textDocument": map[string]any{
				"uri":  "file:///demo.kora",
				"text": "fn main() {\n    let x: i64 = \"bad\"\n}\n",
			},
		},
	})
	sendRPC(t, &in, map[string]any{
		"jsonrpc": "2.0",
		"method":  "textDocument/didChange",
		"params": map[string]any{
			"textDocument":   map[string]any{"uri": "file:///demo.kora"},
			"contentChanges": []map[string]any{{"text": "fn   main(){\nlet x:i64=1\n}\n"}},
		},
	})
	sendRPC(t, &in, map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "textDocument/formatting",
		"params":  map[string]any{"textDocument": map[string]any{"uri": "file:///demo.kora"}},
	})
	sendRPC(t, &in, map[string]any{"jsonrpc": "2.0", "id": 3, "method": "shutdown"})
	sendRPC(t, &in, map[string]any{"jsonrpc": "2.0", "method": "exit"})

	var out bytes.Buffer
	if err := NewServer(&in, &out).Serve(); err != nil {
		t.Fatalf("Serve failed: %v", err)
	}

	r := bufio.NewReader(&out)
	var msgs []rpcMessage
	for {
		raw, err := readMessage(r)
		if err != nil {
			break
		}
		var m rpcMessage
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		msgs = append(msgs, m)
	}
	if len(msgs) != 5 {
		t.Fatalf("got %d responses, want 5", len(msgs))
	}

	// Message 1: diagnostics with E2004.
	var p1 publishDiagnosticsParams
	if err := json.Unmarshal(msgs[1].Params, &p1); err != nil {
		t.Fatal(err)
	}
	if len(p1.Diagnostics) != 1 || p1.Diagnostics[0].Code != "E2004" {
		t.Fatalf("expected E2004 diagnostic, got %+v", p1.Diagnostics)
	}

	// Message 2: diagnostics cleared after fix.
	var p2 publishDiagnosticsParams
	if err := json.Unmarshal(msgs[2].Params, &p2); err != nil {
		t.Fatal(err)
	}
	if len(p2.Diagnostics) != 0 {
		t.Fatalf("expected 0 diagnostics after fix, got %+v", p2.Diagnostics)
	}

	// Message 3: formatting edit.
	rawRes, _ := json.Marshal(msgs[3].Result)
	var edits []textEdit
	if err := json.Unmarshal(rawRes, &edits); err != nil {
		t.Fatal(err)
	}
	if len(edits) != 1 || edits[0].NewText != "fn main() {\n    let x: i64=1\n}\n" {
		t.Fatalf("unexpected formatting edits: %+v", edits)
	}
}
