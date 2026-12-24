// Package testrunner discovers and executes @test functions in Kora source files.
package testrunner

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"kora/internal/checker"
	"kora/internal/codegen/c11"
	"kora/internal/diag"
	"kora/internal/driver"
	"kora/internal/ir"
	"kora/internal/loader"
	"kora/internal/parser"
)

// Result represents the outcome of a single @test function.
type Result struct {
	File    string `json:"file"`
	Name    string `json:"name"`
	Status  string `json:"status"` // "PASS" or "FAIL"
	Message string `json:"message,omitempty"`
}

// Options configures test discovery and execution.
type Options struct {
	ProjectRoot string
	Links       []string
}

// DiscoverFiles finds all .kora files from paths (files or directories).
func DiscoverFiles(paths []string) ([]string, error) {
	seen := make(map[string]bool)
	var out []string
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		if !info.IsDir() {
			if strings.HasSuffix(strings.ToLower(p), ".kora") {
				clean := filepath.Clean(p)
				if !seen[clean] {
					seen[clean] = true
					out = append(out, clean)
				}
			}
			continue
		}
		err = filepath.Walk(p, func(fp string, fi os.FileInfo, werr error) error {
			if werr != nil {
				return werr
			}
			if fi.IsDir() {
				return nil
			}
			if strings.HasSuffix(strings.ToLower(fp), ".kora") {
				clean := filepath.Clean(fp)
				if !seen[clean] {
					seen[clean] = true
					out = append(out, clean)
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Strings(out)
	return out, nil
}

// Run discovers and executes all @test functions in files, returning per-test results.
func Run(files []string, opts Options) ([]Result, error) {
	var results []Result
	var cc driver.Compiler
	ccLoaded := false

	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		src := string(data)

		var parseDiags diag.Bag
		prog := parser.Parse(file, src, &parseDiags)
		if parseDiags.HasErrors() {
			results = append(results, Result{
				File:    file,
				Name:    "<parse>",
				Status:  "FAIL",
				Message: strings.TrimSpace(parseDiags.FormatHuman(src)),
			})
			continue
		}

		var testNames []string
		hasMain := false
		for _, fn := range prog.Funcs {
			if fn.Name == "main" {
				hasMain = true
			}
			if fn.IsTest {
				testNames = append(testNames, fn.Name)
			}
		}
		if len(testNames) == 0 {
			continue
		}

		if !ccLoaded {
			var cerr error
			cc, cerr = driver.FindCC()
			if cerr != nil {
				return nil, cerr
			}
			ccLoaded = true
		}

		for _, name := range testNames {
			res := runSingleTest(file, src, name, hasMain, cc, opts)
			results = append(results, res)
		}
	}

	return results, nil
}

func runSingleTest(file, src, testName string, hasMain bool, cc driver.Compiler, opts Options) Result {
	harnessSrc := src
	if !hasMain {
		harnessSrc = src + fmt.Sprintf("\nfn main() {\n    %s()\n}\n", testName)
	}

	var diags diag.Bag
	loaded, err := loader.LoadSource(file, harnessSrc, &diags, loader.Options{ProjectRoot: opts.ProjectRoot})
	if err != nil {
		return Result{File: file, Name: testName, Status: "FAIL", Message: err.Error()}
	}
	if diags.HasErrors() {
		return Result{File: file, Name: testName, Status: "FAIL", Message: strings.TrimSpace(diags.FormatHuman(harnessSrc))}
	}

	// If the source file already defines fn main(), replace its body to invoke this @test function.
	if hasMain {
		for _, fn := range loaded.Program.Funcs {
			if fn.Name == "main" {
				fn.Params = nil
				fn.ReturnType = nil
				var callDiags diag.Bag
				tmpProg := parser.Parse(file, fmt.Sprintf("fn main() {\n    %s()\n}\n", testName), &callDiags)
				if len(tmpProg.Funcs) == 1 {
					fn.Body = tmpProg.Funcs[0].Body
				}
				break
			}
		}
	}

	info := checker.CheckWithOptions(loaded.Program, &diags, checker.CheckOptions{TestMode: true})
	if diags.HasErrors() {
		errSrc := harnessSrc
		for _, d := range diags.All() {
			if s, ok := loaded.Sources[d.File]; ok {
				errSrc = s
				break
			}
		}
		return Result{File: file, Name: testName, Status: "FAIL", Message: strings.TrimSpace(diags.FormatHuman(errSrc))}
	}

	mod := ir.Lower(loaded.Program, info)
	cSource := c11.Emit(mod, file)

	tmpDir, err := os.MkdirTemp("", "kora-test-*")
	if err != nil {
		return Result{File: file, Name: testName, Status: "FAIL", Message: err.Error()}
	}
	defer os.RemoveAll(tmpDir)

	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	outBin := filepath.Join(tmpDir, "test"+ext)
	if err := driver.BuildCWithOptions(cSource, outBin, cc, driver.BuildOptions{Links: opts.Links}); err != nil {
		return Result{File: file, Name: testName, Status: "FAIL", Message: err.Error()}
	}

	cmd := exec.Command(outBin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				msg = fmt.Sprintf("exited with code %d", exitErr.ExitCode())
			} else {
				msg = err.Error()
			}
		}
		return Result{File: file, Name: testName, Status: "FAIL", Message: msg}
	}
	return Result{File: file, Name: testName, Status: "PASS"}
}

// WriteHuman prints human-readable test results and returns true if all passed.
func WriteHuman(w io.Writer, results []Result) bool {
	passed := 0
	failed := 0
	for _, r := range results {
		if r.Status == "PASS" {
			passed++
			fmt.Fprintf(w, "PASS %s::%s\n", r.File, r.Name)
		} else {
			failed++
			fmt.Fprintf(w, "FAIL %s::%s\n", r.File, r.Name)
			if r.Message != "" {
				fmt.Fprintf(w, "     %s\n", strings.ReplaceAll(r.Message, "\n", "\n     "))
			}
		}
	}
	fmt.Fprintf(w, "\n%d passed, %d failed\n", passed, failed)
	return failed == 0
}

// WriteJSON prints structured JSON test results and returns true if all passed.
func WriteJSON(w io.Writer, results []Result) (bool, error) {
	if results == nil {
		results = []Result{}
	}
	data, err := json.MarshalIndent(results, "", "  ")
	if err != nil {
		return false, err
	}
	fmt.Fprintln(w, string(data))
	for _, r := range results {
		if r.Status != "PASS" {
			return false, nil
		}
	}
	return true, nil
}
