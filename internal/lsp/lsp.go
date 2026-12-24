// Package lsp implements a minimal stdlib-only stdio Language Server Protocol
// (JSON-RPC 2.0) server for Kora, providing live diagnostics and document
// formatting powered directly by Kora's frontend and formatter.
package lsp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"kora/internal/checker"
	"kora/internal/diag"
	korafmt "kora/internal/fmt"
	"kora/internal/parser"
)

// Server serves LSP requests over an io.Reader/io.Writer pair.
type Server struct {
	r        *bufio.Reader
	w        io.Writer
	docs     map[string]string // uri -> text
	shutdown bool
}

// NewServer creates a new LSP server reading from r and writing to w.
func NewServer(r io.Reader, w io.Writer) *Server {
	return &Server{
		r:    bufio.NewReader(r),
		w:    w,
		docs: make(map[string]string),
	}
}

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type textDocID struct {
	URI string `json:"uri"`
}

type textDocItem struct {
	URI  string `json:"uri"`
	Text string `json:"text"`
}

type didOpenParams struct {
	TextDocument textDocItem `json:"textDocument"`
}

type contentChange struct {
	Text string `json:"text"`
}

type didChangeParams struct {
	TextDocument   textDocID       `json:"textDocument"`
	ContentChanges []contentChange `json:"contentChanges"`
}

type didCloseParams struct {
	TextDocument textDocID `json:"textDocument"`
}

type formattingParams struct {
	TextDocument textDocID `json:"textDocument"`
}

type lspPosition struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

type lspRange struct {
	Start lspPosition `json:"start"`
	End   lspPosition `json:"end"`
}

type lspDiagnostic struct {
	Range    lspRange `json:"range"`
	Severity int      `json:"severity"`
	Code     string   `json:"code,omitempty"`
	Source   string   `json:"source"`
	Message  string   `json:"message"`
}

type publishDiagnosticsParams struct {
	URI         string          `json:"uri"`
	Diagnostics []lspDiagnostic `json:"diagnostics"`
}

type textEdit struct {
	Range   lspRange `json:"range"`
	NewText string   `json:"newText"`
}

// Serve runs the JSON-RPC message loop until exit or EOF.
func (s *Server) Serve() error {
	for {
		payload, err := readMessage(s.r)
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		var msg rpcMessage
		if err := json.Unmarshal(payload, &msg); err != nil {
			continue
		}
		if msg.Method == "exit" {
			return nil
		}
		if err := s.handle(msg); err != nil {
			return err
		}
	}
}

func (s *Server) handle(msg rpcMessage) error {
	switch msg.Method {
	case "initialize":
		return s.reply(msg.ID, map[string]any{
			"capabilities": map[string]any{
				"textDocumentSync":           1, // Full
				"documentFormattingProvider": true,
			},
			"serverInfo": map[string]any{
				"name":    "kora-lsp",
				"version": "0.5b",
			},
		})
	case "initialized":
		return nil
	case "shutdown":
		s.shutdown = true
		return s.reply(msg.ID, nil)
	case "textDocument/didOpen":
		var p didOpenParams
		if err := json.Unmarshal(msg.Params, &p); err != nil {
			return nil
		}
		s.docs[p.TextDocument.URI] = p.TextDocument.Text
		return s.publishDiagnostics(p.TextDocument.URI, p.TextDocument.Text)
	case "textDocument/didChange":
		var p didChangeParams
		if err := json.Unmarshal(msg.Params, &p); err != nil || len(p.ContentChanges) == 0 {
			return nil
		}
		text := p.ContentChanges[len(p.ContentChanges)-1].Text
		s.docs[p.TextDocument.URI] = text
		return s.publishDiagnostics(p.TextDocument.URI, text)
	case "textDocument/didClose":
		var p didCloseParams
		if err := json.Unmarshal(msg.Params, &p); err != nil {
			return nil
		}
		delete(s.docs, p.TextDocument.URI)
		return s.notify("textDocument/publishDiagnostics", publishDiagnosticsParams{
			URI:         p.TextDocument.URI,
			Diagnostics: []lspDiagnostic{},
		})
	case "textDocument/formatting":
		var p formattingParams
		if err := json.Unmarshal(msg.Params, &p); err != nil {
			return s.reply(msg.ID, []textEdit{})
		}
		src, ok := s.docs[p.TextDocument.URI]
		if !ok {
			return s.reply(msg.ID, []textEdit{})
		}
		formatted, err := korafmt.Format(uriToPath(p.TextDocument.URI), src)
		if err != nil || formatted == src {
			return s.reply(msg.ID, []textEdit{})
		}
		return s.reply(msg.ID, []textEdit{{
			Range:   fullDocRange(src),
			NewText: formatted,
		}})
	default:
		if len(msg.ID) > 0 {
			return s.replyError(msg.ID, -32601, fmt.Sprintf("method not found: %s", msg.Method))
		}
		return nil
	}
}

func (s *Server) publishDiagnostics(uri, src string) error {
	path := uriToPath(uri)
	var bag diag.Bag
	prog := parser.Parse(path, src, &bag)
	checker.CheckWithOptions(prog, &bag, checker.CheckOptions{
		Freestanding: true,
		TestMode:     true,
	})
	diags := make([]lspDiagnostic, 0, len(bag.All()))
	for _, d := range bag.All() {
		line := d.Line - 1
		if line < 0 {
			line = 0
		}
		col := d.Col - 1
		if col < 0 {
			col = 0
		}
		msg := d.Message
		if d.Suggestion != "" {
			msg += " (" + d.Suggestion + ")"
		}
		diags = append(diags, lspDiagnostic{
			Range: lspRange{
				Start: lspPosition{Line: line, Character: col},
				End:   lspPosition{Line: line, Character: col + 1},
			},
			Severity: 1, // Error
			Code:     d.Code,
			Source:   "kora",
			Message:  msg,
		})
	}
	return s.notify("textDocument/publishDiagnostics", publishDiagnosticsParams{
		URI:         uri,
		Diagnostics: diags,
	})
}

func (s *Server) reply(id json.RawMessage, result any) error {
	return writeMessage(s.w, map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"result":  result,
	})
}

func (s *Server) replyError(id json.RawMessage, code int, message string) error {
	return writeMessage(s.w, map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error":   rpcError{Code: code, Message: message},
	})
}

func (s *Server) notify(method string, params any) error {
	return writeMessage(s.w, map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
	})
}

func readMessage(r *bufio.Reader) ([]byte, error) {
	contentLen := -1
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		if strings.HasPrefix(strings.ToLower(line), "content-length:") {
			val := strings.TrimSpace(line[len("content-length:"):])
			n, err := strconv.Atoi(val)
			if err == nil {
				contentLen = n
			}
		}
	}
	if contentLen < 0 {
		return nil, fmt.Errorf("missing Content-Length header")
	}
	buf := make([]byte, contentLen)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

func writeMessage(w io.Writer, msg any) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	header := fmt.Sprintf("Content-Length: %d\r\n\r\n", len(data))
	if _, err := io.WriteString(w, header); err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}

func uriToPath(uri string) string {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" {
		return uri
	}
	p := u.Path
	if runtime.GOOS == "windows" && len(p) >= 3 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}
	return filepath.FromSlash(p)
}

func fullDocRange(src string) lspRange {
	lines := strings.Split(src, "\n")
	lastLine := len(lines) - 1
	if lastLine < 0 {
		lastLine = 0
	}
	return lspRange{
		Start: lspPosition{Line: 0, Character: 0},
		End:   lspPosition{Line: lastLine, Character: len(lines[lastLine])},
	}
}
