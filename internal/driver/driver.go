// Package driver orchestrates Kora's frontend pipeline, C11 compiler discovery,
// temporary build management, and program execution.
package driver

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"kora/internal/checker"
	"kora/internal/codegen/c11"
	"kora/internal/diag"
	"kora/internal/ir"
	"kora/internal/parser"
)

// Compiler describes a C11 compiler executable and any required leading args
// (for example, Command="zig", Args=[]string{"cc"}).
type Compiler struct {
	Command string
	Args    []string
}

// FindCC locates a C11 compiler, preferring zig cc, then clang, then gcc.
// On Windows, it also checks %LOCALAPPDATA%\Microsoft\WinGet\Links\zig.exe
// when PATH has not yet been refreshed in the current shell.
func FindCC() (Compiler, error) {
	if path, err := exec.LookPath("zig"); err == nil {
		return Compiler{Command: path, Args: []string{"cc"}}, nil
	}
	if runtime.GOOS == "windows" {
		if localAppData := os.Getenv("LOCALAPPDATA"); localAppData != "" {
			winGetZig := filepath.Join(localAppData, "Microsoft", "WinGet", "Links", "zig.exe")
			if info, err := os.Stat(winGetZig); err == nil && !info.IsDir() {
				return Compiler{Command: winGetZig, Args: []string{"cc"}}, nil
			}
		}
	}
	if path, err := exec.LookPath("clang"); err == nil {
		return Compiler{Command: path}, nil
	}
	if path, err := exec.LookPath("gcc"); err == nil {
		return Compiler{Command: path}, nil
	}
	return Compiler{}, errors.New("no C11 compiler found: install zig, clang, or gcc and ensure it is on PATH")
}

// BuildC compiles cSource as strict ISO C11 into outPath using cc.
// Intermediate files are written inside a temporary directory that is always
// removed before BuildC returns.
func BuildC(cSource string, outPath string, cc Compiler) error {
	if cc.Command == "" {
		return errors.New("no C11 compiler command specified")
	}

	tmpDir, err := os.MkdirTemp("", "kora-build-*")
	if err != nil {
		return fmt.Errorf("create temp build dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	srcPath := filepath.Join(tmpDir, "main.c")
	if err := os.WriteFile(srcPath, []byte(cSource), 0o644); err != nil {
		return fmt.Errorf("write generated C source: %w", err)
	}

	args := make([]string, 0, len(cc.Args)+9)
	args = append(args, cc.Args...)
	args = append(args, "-std=c11", "-O2", "-Wall", "-Wextra", "-Werror", srcPath, "-o", outPath)
	if runtime.GOOS != "windows" {
		args = append(args, "-lm")
	}

	cmd := exec.Command(cc.Command, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		details := strings.TrimSpace(stderr.String())
		if details == "" {
			details = strings.TrimSpace(stdout.String())
		}
		if details != "" {
			return fmt.Errorf("C compilation failed (%s): %w\n%s", cc.Command, err, details)
		}
		return fmt.Errorf("C compilation failed (%s): %w", cc.Command, err)
	}
	return nil
}

// CheckFile reads path and runs parsing, type checking, and (when error-free)
// IR lowering. It returns (mod, src, diags, err), where err reports IO errors.
func CheckFile(path string) (*ir.Module, string, *diag.Bag, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, "", nil, err
	}
	src := string(data)
	var diags diag.Bag
	prog := parser.Parse(path, src, &diags)
	info := checker.Check(prog, &diags)
	if diags.HasErrors() {
		return nil, src, &diags, nil
	}
	mod := ir.Lower(prog, info)
	return mod, src, &diags, nil
}

// RunFile compiles path into a temporary directory, executes the resulting
// binary with stdout and stderr forwarded, cleans up all temporary files, and
// returns the child process exit code.
func RunFile(path string, stdout, stderr io.Writer) (int, error) {
	mod, src, diags, err := CheckFile(path)
	if err != nil {
		return 1, err
	}
	if diags.HasErrors() {
		if stderr != nil {
			_, _ = io.WriteString(stderr, diags.FormatHuman(src))
		}
		return 1, nil
	}

	cc, err := FindCC()
	if err != nil {
		return 1, err
	}

	cSource := c11.Emit(mod, path)

	tmpDir, err := os.MkdirTemp("", "kora-run-*")
	if err != nil {
		return 1, fmt.Errorf("create temp run dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	outBin := filepath.Join(tmpDir, exeName("prog"))
	if err := BuildC(cSource, outBin, cc); err != nil {
		return 1, err
	}

	cmd := exec.Command(outBin)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr.ExitCode(), nil
		}
		return 1, err
	}
	return 0, nil
}

func exeName(base string) string {
	if runtime.GOOS == "windows" {
		return base + ".exe"
	}
	return base
}
