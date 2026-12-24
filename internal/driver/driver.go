// Package driver orchestrates Kora's frontend pipeline, C11 compiler discovery,
// cross-compilation target resolution, temporary build management, and program
// execution.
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
	"kora/internal/loader"
)

// TargetSpec describes a supported cross-compilation target alias.
type TargetSpec struct {
	Name         string // alias (e.g. "linux-arm64")
	ZigTriple    string // e.g. "aarch64-linux-gnu"
	Freestanding bool   // true for bare-metal targets ("arm-none-eabi", "riscv32")
	IsWindows    bool   // true for "windows-x64"
	DefaultExt   string // ".exe", ".o", or ""
}

var supportedTargetOrder = []TargetSpec{
	{Name: "windows-x64", ZigTriple: "x86_64-windows-gnu", IsWindows: true, DefaultExt: ".exe"},
	{Name: "linux-x64", ZigTriple: "x86_64-linux-gnu", DefaultExt: ""},
	{Name: "linux-arm64", ZigTriple: "aarch64-linux-gnu", DefaultExt: ""},
	{Name: "macos-arm64", ZigTriple: "aarch64-macos", DefaultExt: ""},
	{Name: "arm-none-eabi", ZigTriple: "thumb-freestanding-none", Freestanding: true, DefaultExt: ".o"},
	{Name: "riscv32", ZigTriple: "riscv32-freestanding-none", Freestanding: true, DefaultExt: ".o"},
}

// SupportedTargets returns the list of supported --target alias names.
func SupportedTargets() []string {
	out := make([]string, len(supportedTargetOrder))
	for i, spec := range supportedTargetOrder {
		out[i] = spec.Name
	}
	return out
}

// ResolveTarget maps a target alias to its TargetSpec.
func ResolveTarget(name string) (TargetSpec, error) {
	for _, spec := range supportedTargetOrder {
		if spec.Name == name {
			return spec, nil
		}
	}
	return TargetSpec{}, fmt.Errorf("unsupported target %q: supported targets are %s", name, strings.Join(SupportedTargets(), ", "))
}

// BuildOptions configures target selection, freestanding compilation, and extra
// C/object/archive inputs to link into hosted builds.
type BuildOptions struct {
	Target       string
	Freestanding bool
	Links        []string
}

// Compiler describes a C11 compiler executable and any required leading args
// (for example, Command="zig", Args=[]string{"cc"}).
type Compiler struct {
	Command string
	Args    []string
}

// FindZigCC strictly locates `zig cc` on PATH or, on Windows, at
// %LOCALAPPDATA%\Microsoft\WinGet\Links\zig.exe.
func FindZigCC() (Compiler, error) {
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
	return Compiler{}, errors.New("zig cc not found: --target requires zig installed and on PATH")
}

// FindCC locates a C11 compiler, preferring zig cc, then clang, then gcc.
// On Windows, it also checks %LOCALAPPDATA%\Microsoft\WinGet\Links\zig.exe
// when PATH has not yet been refreshed in the current shell.
func FindCC() (Compiler, error) {
	if cc, err := FindZigCC(); err == nil {
		return cc, nil
	}
	if path, err := exec.LookPath("clang"); err == nil {
		return Compiler{Command: path}, nil
	}
	if path, err := exec.LookPath("gcc"); err == nil {
		return Compiler{Command: path}, nil
	}
	return Compiler{}, errors.New("no C11 compiler found: install zig, clang, or gcc and ensure it is on PATH")
}

func isZigCompiler(cc Compiler) bool {
	base := strings.ToLower(filepath.Base(cc.Command))
	base = strings.TrimSuffix(base, ".exe")
	return base == "zig" && len(cc.Args) > 0 && cc.Args[0] == "cc"
}

func runCompiler(cc Compiler, args []string) error {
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

// BuildC compiles cSource as strict ISO C11 into outPath using cc.
// Intermediate files are written inside a temporary directory that is always
// removed before BuildC returns.
func BuildC(cSource string, outPath string, cc Compiler) error {
	return BuildCWithOptions(cSource, outPath, cc, BuildOptions{})
}

// BuildCWithOptions compiles cSource as strict ISO C11 according to opts using
// cc. In freestanding mode, it emits a single object file with
// -DKORA_FREESTANDING -fno-sanitize=undefined -c. In hosted mode with linked
// inputs, Kora's generated C11 is compiled first with -Wall -Wextra -Werror,
// linked .c files are compiled with -std=c11 -O2 (without -Werror), and all
// objects/archives are linked into outPath.
func BuildCWithOptions(cSource string, outPath string, cc Compiler, opts BuildOptions) error {
	if cc.Command == "" {
		return errors.New("no C11 compiler command specified")
	}

	var spec TargetSpec
	hasTarget := opts.Target != ""
	if hasTarget {
		var err error
		spec, err = ResolveTarget(opts.Target)
		if err != nil {
			return err
		}
		if !isZigCompiler(cc) {
			return fmt.Errorf("cross-compilation for --target=%s requires zig cc, got %q", opts.Target, cc.Command)
		}
	}

	freestanding := opts.Freestanding || spec.Freestanding
	if freestanding && len(opts.Links) > 0 {
		return errors.New("--link cannot be combined with --freestanding or bare-metal object targets")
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

	var targetArgs []string
	if hasTarget {
		targetArgs = []string{"-target", spec.ZigTriple}
	}

	if freestanding {
		args := make([]string, 0, len(cc.Args)+len(targetArgs)+11)
		args = append(args, cc.Args...)
		args = append(args, targetArgs...)
		args = append(args,
			"-std=c11", "-O2", "-Wall", "-Wextra", "-Werror",
			"-ffreestanding", "-DKORA_FREESTANDING", "-fno-sanitize=undefined",
			"-c", srcPath, "-o", outPath,
		)
		return runCompiler(cc, args)
	}

	targetIsWindows := runtime.GOOS == "windows"
	if hasTarget {
		targetIsWindows = spec.IsWindows
	}

	if len(opts.Links) == 0 {
		args := make([]string, 0, len(cc.Args)+len(targetArgs)+10)
		args = append(args, cc.Args...)
		args = append(args, targetArgs...)
		args = append(args, "-std=c11", "-O2", "-Wall", "-Wextra", "-Werror", srcPath, "-o", outPath)
		if !targetIsWindows {
			args = append(args, "-lm", "-pthread")
		}
		return runCompiler(cc, args)
	}

	// Compile generated Kora C11 strictly before linking third-party inputs so
	// warnings in linked .c drivers do not trip Kora's -Werror.
	koraObj := filepath.Join(tmpDir, "kora.o")
	koraArgs := make([]string, 0, len(cc.Args)+len(targetArgs)+10)
	koraArgs = append(koraArgs, cc.Args...)
	koraArgs = append(koraArgs, targetArgs...)
	koraArgs = append(koraArgs, "-std=c11", "-O2", "-Wall", "-Wextra", "-Werror", "-c", srcPath, "-o", koraObj)
	if err := runCompiler(cc, koraArgs); err != nil {
		return err
	}

	linkInputs := make([]string, 0, len(opts.Links)+1)
	linkInputs = append(linkInputs, koraObj)
	for i, link := range opts.Links {
		if strings.ToLower(filepath.Ext(link)) == ".c" {
			objPath := filepath.Join(tmpDir, fmt.Sprintf("link_%d.o", i))
			cArgs := make([]string, 0, len(cc.Args)+len(targetArgs)+7)
			cArgs = append(cArgs, cc.Args...)
			cArgs = append(cArgs, targetArgs...)
			cArgs = append(cArgs, "-std=c11", "-O2", "-c", link, "-o", objPath)
			if err := runCompiler(cc, cArgs); err != nil {
				return err
			}
			linkInputs = append(linkInputs, objPath)
			continue
		}
		linkInputs = append(linkInputs, link)
	}

	linkArgs := make([]string, 0, len(cc.Args)+len(targetArgs)+len(linkInputs)+4)
	linkArgs = append(linkArgs, cc.Args...)
	linkArgs = append(linkArgs, targetArgs...)
	linkArgs = append(linkArgs, linkInputs...)
	linkArgs = append(linkArgs, "-o", outPath)
	if !targetIsWindows {
		linkArgs = append(linkArgs, "-lm", "-pthread")
	}
	return runCompiler(cc, linkArgs)
}

// CheckFile reads path and runs parsing, type checking, and (when error-free)
// IR lowering. It returns (mod, src, diags, err), where err reports IO errors.
func CheckFile(path string) (*ir.Module, string, *diag.Bag, error) {
	return CheckFileWithOptions(path, checker.CheckOptions{})
}

// CheckFileWithOptions reads path and runs module loading, parsing, type
// checking with opts, and (when error-free) IR lowering.
func CheckFileWithOptions(path string, opts checker.CheckOptions) (*ir.Module, string, *diag.Bag, error) {
	return CheckFileWithProject(path, opts, "")
}

// CheckFileWithProject is like CheckFileWithOptions, enabling <projectRoot>/src/
// fallback resolution for local module imports.
func CheckFileWithProject(path string, opts checker.CheckOptions, projectRoot string) (*ir.Module, string, *diag.Bag, error) {
	var diags diag.Bag
	res, err := loader.Load(path, &diags, loader.Options{ProjectRoot: projectRoot})
	if err != nil {
		return nil, "", nil, err
	}
	src := ""
	if res != nil && res.Entry != nil {
		src = res.Entry.Src
	}
	if diags.HasErrors() {
		if res != nil {
			for _, d := range diags.All() {
				if s, ok := res.Sources[d.File]; ok {
					src = s
					break
				}
			}
		}
		return nil, src, &diags, nil
	}
	info := checker.CheckWithOptions(res.Program, &diags, opts)
	if diags.HasErrors() {
		for _, d := range diags.All() {
			if s, ok := res.Sources[d.File]; ok {
				src = s
				break
			}
		}
		return nil, src, &diags, nil
	}
	mod := ir.Lower(res.Program, info)
	return mod, src, &diags, nil
}

// RunFile compiles path into a temporary directory, executes the resulting
// binary with stdout and stderr forwarded, cleans up all temporary files, and
// returns the child process exit code.
func RunFile(path string, stdout, stderr io.Writer) (int, error) {
	return RunFileWithOptions(path, stdout, stderr, BuildOptions{})
}

// RunFileWithOptions compiles path on the host with optional linked inputs,
// executes the resulting binary with stdout and stderr forwarded, cleans up
// all temporary files, and returns the child process exit code. Cross-compile
// targets and freestanding builds are rejected.
func RunFileWithOptions(path string, stdout, stderr io.Writer, opts BuildOptions) (int, error) {
	if opts.Target != "" {
		return 1, fmt.Errorf("cannot run cross-compiled target %q directly; use `kora build --target=%s` instead", opts.Target, opts.Target)
	}
	if opts.Freestanding {
		return 1, errors.New("cannot run --freestanding output directly; use `kora build --freestanding` instead")
	}

	mod, src, diags, err := CheckFileWithOptions(path, checker.CheckOptions{})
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
	if err := BuildCWithOptions(cSource, outBin, cc, opts); err != nil {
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
