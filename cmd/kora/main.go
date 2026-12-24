// Command kora is the CLI for the Kora compiler.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"kora/internal/checker"
	"kora/internal/codegen/c11"
	"kora/internal/codegen/mlir"
	"kora/internal/driver"
	korafmt "kora/internal/fmt"
	"kora/internal/lsp"
	"kora/internal/manifest"
	"kora/internal/testrunner"
)

type stringSliceFlag []string

func (s *stringSliceFlag) String() string {
	return strings.Join(*s, ",")
}

func (s *stringSliceFlag) Set(val string) error {
	*s = append(*s, val)
	return nil
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) < 1 {
		printUsage(stderr)
		return 1
	}

	switch args[0] {
	case "check":
		return cmdCheck(args[1:], stdout, stderr)
	case "emit-c":
		return cmdEmitC(args[1:], stdout, stderr)
	case "emit-mlir":
		return cmdEmitMLIR(args[1:], stdout, stderr)
	case "build":
		return cmdBuild(args[1:], stderr)
	case "run":
		return cmdRun(args[1:], stdout, stderr)
	case "fmt":
		return cmdFmt(args[1:], stdout, stderr)
	case "test":
		return cmdTest(args[1:], stdout, stderr)
	case "lsp":
		if err := lsp.NewServer(os.Stdin, os.Stdout).Serve(); err != nil {
			fmt.Fprintf(stderr, "kora lsp: %v\n", err)
			return 1
		}
		return 0
	default:
		fmt.Fprintf(stderr, "kora: unknown subcommand %q\n\n", args[0])
		printUsage(stderr)
		return 1
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "usage: kora <command> [options] <file.kora>")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "commands:")
	fmt.Fprintln(w, "  check <file.kora> [--format=json] [--freestanding]")
	fmt.Fprintln(w, "      parse and type-check a Kora file")
	fmt.Fprintln(w, "  emit-c <file.kora> [-o out.c] [--freestanding]")
	fmt.Fprintln(w, "      emit standalone ISO C11 code")
	fmt.Fprintln(w, "  emit-mlir <file.kora> [-o out.mlir] [--freestanding]")
	fmt.Fprintln(w, "      emit textual MLIR (func/arith/scf/tensor/linalg) with @kernel & contract metadata")
	fmt.Fprintln(w, "  build <file.kora> [-o out] [--target=<alias>] [--freestanding] [--link=<path>]...")
	fmt.Fprintln(w, "      compile a Kora file to a native binary or freestanding object")
	fmt.Fprintln(w, "  run [file.kora] [--link=<path>]...")
	fmt.Fprintln(w, "      compile and run a Kora file or kora.toml project on the host")
	fmt.Fprintln(w, "  fmt [-w] [--check] <path>...")
	fmt.Fprintln(w, "      format Kora source files canonically")
	fmt.Fprintln(w, "  test [path]... [--format=json] [--link=<path>]...")
	fmt.Fprintln(w, "      discover and run @test functions")
	fmt.Fprintln(w, "  lsp")
	fmt.Fprintln(w, "      run the stdio JSON-RPC 2.0 language server")
	fmt.Fprintln(w, "")
	fmt.Fprintf(w, "supported targets: %s\n", strings.Join(driver.SupportedTargets(), ", "))
}

func resolveManifestEntry(pos []string) (file string, m *manifest.Manifest, err error) {
	cwd, cerr := os.Getwd()
	if cerr == nil {
		m, err = manifest.Discover(cwd)
		if err != nil {
			return "", nil, err
		}
	}
	if len(pos) == 1 {
		return pos[0], m, nil
	}
	if len(pos) == 0 && m != nil {
		return m.EntryPath(), m, nil
	}
	return "", m, nil
}

func cmdCheck(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	format := fs.String("format", "human", "output format: human or json")
	freestanding := fs.Bool("freestanding", false, "check in freestanding mode (no main required)")

	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return 1
	}
	if len(pos) > 1 {
		fmt.Fprintln(stderr, "usage: kora check [file.kora] [--format=json] [--freestanding]")
		return 1
	}
	file, m, err := resolveManifestEntry(pos)
	if err != nil {
		fmt.Fprintf(stderr, "kora: %v\n", err)
		return 1
	}
	if file == "" {
		fmt.Fprintln(stderr, "usage: kora check [file.kora] [--format=json] [--freestanding]")
		return 1
	}
	if *format != "human" && *format != "json" {
		fmt.Fprintf(stderr, "kora check: unsupported format %q (expected \"human\" or \"json\")\n", *format)
		return 1
	}

	effFreestanding := *freestanding
	projectRoot := ""
	if m != nil {
		projectRoot = m.Root
		if len(pos) == 0 && m.Freestanding {
			effFreestanding = true
		}
	}
	_, src, diags, err := driver.CheckFileWithProject(file, checker.CheckOptions{
		Freestanding: effFreestanding,
	}, projectRoot)
	if err != nil {
		fmt.Fprintf(stderr, "kora: %v\n", err)
		return 1
	}

	if *format == "json" {
		out, err := diags.FormatJSON()
		if err != nil {
			fmt.Fprintf(stderr, "kora: format diagnostics JSON: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, out)
		if diags.HasErrors() {
			return 1
		}
		return 0
	}

	if diags.HasErrors() {
		io.WriteString(stderr, diags.FormatHuman(src))
		return 1
	}
	return 0
}

func cmdEmitC(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("emit-c", flag.ContinueOnError)
	fs.SetOutput(stderr)
	outPath := fs.String("o", "", "output C file path (defaults to stdout)")
	freestanding := fs.Bool("freestanding", false, "emit freestanding ISO C11 code")

	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return 1
	}
	if len(pos) > 1 {
		fmt.Fprintln(stderr, "usage: kora emit-c [file.kora] [-o out.c] [--freestanding]")
		return 1
	}
	file, m, err := resolveManifestEntry(pos)
	if err != nil {
		fmt.Fprintf(stderr, "kora: %v\n", err)
		return 1
	}
	if file == "" {
		fmt.Fprintln(stderr, "usage: kora emit-c [file.kora] [-o out.c] [--freestanding]")
		return 1
	}
	effFreestanding := *freestanding
	projectRoot := ""
	if m != nil {
		projectRoot = m.Root
		if len(pos) == 0 && m.Freestanding {
			effFreestanding = true
		}
	}
	mod, src, diags, err := driver.CheckFileWithProject(file, checker.CheckOptions{
		Freestanding: effFreestanding,
	}, projectRoot)
	if err != nil {
		fmt.Fprintf(stderr, "kora: %v\n", err)
		return 1
	}
	if diags.HasErrors() {
		io.WriteString(stderr, diags.FormatHuman(src))
		return 1
	}

	cSource := c11.Emit(mod, file)
	if *outPath == "" {
		if _, err := io.WriteString(stdout, cSource); err != nil {
			fmt.Fprintf(stderr, "kora: write stdout: %v\n", err)
			return 1
		}
		return 0
	}
	if err := os.WriteFile(*outPath, []byte(cSource), 0o644); err != nil {
		fmt.Fprintf(stderr, "kora: write %s: %v\n", *outPath, err)
		return 1
	}
	return 0
}

func cmdEmitMLIR(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("emit-mlir", flag.ContinueOnError)
	fs.SetOutput(stderr)
	outPath := fs.String("o", "", "output MLIR file path (defaults to stdout)")
	freestanding := fs.Bool("freestanding", false, "emit MLIR in freestanding mode")

	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return 1
	}
	if len(pos) > 1 {
		fmt.Fprintln(stderr, "usage: kora emit-mlir [file.kora] [-o out.mlir] [--freestanding]")
		return 1
	}
	file, m, err := resolveManifestEntry(pos)
	if err != nil {
		fmt.Fprintf(stderr, "kora: %v\n", err)
		return 1
	}
	if file == "" {
		fmt.Fprintln(stderr, "usage: kora emit-mlir [file.kora] [-o out.mlir] [--freestanding]")
		return 1
	}
	effFreestanding := *freestanding
	projectRoot := ""
	if m != nil {
		projectRoot = m.Root
		if len(pos) == 0 && m.Freestanding {
			effFreestanding = true
		}
	}
	mod, src, diags, err := driver.CheckFileWithProject(file, checker.CheckOptions{
		Freestanding: effFreestanding,
	}, projectRoot)
	if err != nil {
		fmt.Fprintf(stderr, "kora: %v\n", err)
		return 1
	}
	if diags.HasErrors() {
		io.WriteString(stderr, diags.FormatHuman(src))
		return 1
	}

	mlirSource := mlir.Emit(mod, file)
	if *outPath == "" {
		if _, err := io.WriteString(stdout, mlirSource); err != nil {
			fmt.Fprintf(stderr, "kora: write stdout: %v\n", err)
			return 1
		}
		return 0
	}
	if err := os.WriteFile(*outPath, []byte(mlirSource), 0644); err != nil {
		fmt.Fprintf(stderr, "kora: write %s: %v\n", *outPath, err)
		return 1
	}
	return 0
}

func cmdBuild(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("build", flag.ContinueOnError)
	fs.SetOutput(stderr)
	outPath := fs.String("o", "", "output path")
	target := fs.String("target", "", "cross-compile target alias")
	freestanding := fs.Bool("freestanding", false, "compile as a freestanding object file")
	var links stringSliceFlag
	fs.Var(&links, "link", "additional C, object, or archive file to link (repeatable)")

	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return 1
	}
	if len(pos) > 1 {
		fmt.Fprintln(stderr, "usage: kora build [file.kora] [-o out] [--target=<alias>] [--freestanding] [--link=<path>]...")
		return 1
	}
	file, m, err := resolveManifestEntry(pos)
	if err != nil {
		fmt.Fprintf(stderr, "kora: %v\n", err)
		return 1
	}
	if file == "" {
		fmt.Fprintln(stderr, "usage: kora build [file.kora] [-o out] [--target=<alias>] [--freestanding] [--link=<path>]...")
		return 1
	}

	effTarget := *target
	effFreestanding := *freestanding
	effLinks := []string(links)
	projectRoot := ""
	if m != nil {
		projectRoot = m.Root
		if len(pos) == 0 {
			if effTarget == "" {
				effTarget = m.Target
			}
			if !effFreestanding {
				effFreestanding = m.Freestanding
			}
			if len(effLinks) == 0 {
				effLinks = m.ResolvedLinks()
			}
		}
	}

	var spec driver.TargetSpec
	if effTarget != "" {
		spec, err = driver.ResolveTarget(effTarget)
		if err != nil {
			fmt.Fprintf(stderr, "kora: %v\n", err)
			return 1
		}
		if spec.Freestanding {
			effFreestanding = true
		}
	}
	if effFreestanding && len(effLinks) > 0 {
		fmt.Fprintln(stderr, "kora: --link cannot be combined with --freestanding or bare-metal object targets")
		return 1
	}

	mod, src, diags, err := driver.CheckFileWithProject(file, checker.CheckOptions{
		Freestanding: effFreestanding,
	}, projectRoot)
	if err != nil {
		fmt.Fprintf(stderr, "kora: %v\n", err)
		return 1
	}
	if diags.HasErrors() {
		io.WriteString(stderr, diags.FormatHuman(src))
		return 1
	}

	var cc driver.Compiler
	if effTarget != "" {
		cc, err = driver.FindZigCC()
	} else {
		cc, err = driver.FindCC()
	}
	if err != nil {
		fmt.Fprintf(stderr, "kora: %v\n", err)
		return 1
	}

	output := *outPath
	if output == "" {
		output = defaultBuildOutput(file, effTarget, effFreestanding)
	}

	cSource := c11.Emit(mod, file)
	opts := driver.BuildOptions{
		Target:       effTarget,
		Freestanding: effFreestanding,
		Links:        effLinks,
	}
	if err := driver.BuildCWithOptions(cSource, output, cc, opts); err != nil {
		fmt.Fprintf(stderr, "kora: %v\n", err)
		return 1
	}
	return 0
}

func cmdRun(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	target := fs.String("target", "", "unsupported for run; use kora build --target=<alias>")
	freestanding := fs.Bool("freestanding", false, "unsupported for run; use kora build --freestanding")
	var links stringSliceFlag
	fs.Var(&links, "link", "additional C, object, or archive file to link (repeatable)")

	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return 1
	}
	if len(pos) > 1 {
		fmt.Fprintln(stderr, "usage: kora run [file.kora] [--link=<path>]...")
		return 1
	}
	file, m, err := resolveManifestEntry(pos)
	if err != nil {
		fmt.Fprintf(stderr, "kora: %v\n", err)
		return 1
	}
	if file == "" {
		fmt.Fprintln(stderr, "usage: kora run [file.kora] [--link=<path>]...")
		return 1
	}

	effLinks := []string(links)
	if m != nil && len(pos) == 0 && len(effLinks) == 0 {
		effLinks = m.ResolvedLinks()
	}
	opts := driver.BuildOptions{
		Target:       *target,
		Freestanding: *freestanding,
		Links:        effLinks,
	}
	code, err := driver.RunFileWithOptions(file, stdout, stderr, opts)
	if err != nil {
		fmt.Fprintf(stderr, "kora: %v\n", err)
		return 1
	}
	return code
}

func cmdFmt(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("fmt", flag.ContinueOnError)
	fs.SetOutput(stderr)
	write := fs.Bool("w", false, "write result to source file instead of stdout")
	check := fs.Bool("check", false, "exit non-zero if any file needs formatting")

	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return 1
	}
	if len(pos) == 0 {
		fmt.Fprintln(stderr, "usage: kora fmt [-w] [--check] <path>...")
		return 1
	}

	files, err := testrunner.DiscoverFiles(pos)
	if err != nil {
		fmt.Fprintf(stderr, "kora fmt: %v\n", err)
		return 1
	}
	if len(files) == 0 {
		fmt.Fprintln(stderr, "kora fmt: no .kora files found")
		return 1
	}

	dirty := false
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			fmt.Fprintf(stderr, "kora fmt: %v\n", err)
			return 1
		}
		orig := string(data)
		formatted, err := korafmt.Format(file, orig)
		if err != nil {
			fmt.Fprintf(stderr, "kora fmt: %v\n", err)
			return 1
		}
		if formatted != orig {
			dirty = true
		}
		if *check {
			if formatted != orig {
				fmt.Fprintf(stderr, "needs formatting: %s\n", file)
			}
			continue
		}
		if *write {
			if formatted != orig {
				if err := os.WriteFile(file, []byte(formatted), 0o644); err != nil {
					fmt.Fprintf(stderr, "kora fmt: %v\n", err)
					return 1
				}
			}
			continue
		}
		io.WriteString(stdout, formatted)
	}
	if *check && dirty {
		return 1
	}
	return 0
}

func cmdTest(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	format := fs.String("format", "human", "output format: human or json")
	var links stringSliceFlag
	fs.Var(&links, "link", "additional C, object, or archive file to link (repeatable)")

	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return 1
	}
	if *format != "human" && *format != "json" {
		fmt.Fprintf(stderr, "kora test: unsupported format %q (expected \"human\" or \"json\")\n", *format)
		return 1
	}

	var m *manifest.Manifest
	if cwd, cerr := os.Getwd(); cerr == nil {
		m, err = manifest.Discover(cwd)
		if err != nil {
			fmt.Fprintf(stderr, "kora test: %v\n", err)
			return 1
		}
	}

	targets := pos
	projectRoot := ""
	effLinks := []string(links)
	if m != nil {
		projectRoot = m.Root
		if len(targets) == 0 {
			targets = []string{filepath.Join(m.Root, "src"), filepath.Join(m.Root, "tests")}
		}
		if len(effLinks) == 0 {
			effLinks = m.ResolvedLinks()
		}
	} else if len(targets) == 0 {
		targets = []string{"."}
	}

	files, err := testrunner.DiscoverFiles(targets)
	if err != nil {
		fmt.Fprintf(stderr, "kora test: %v\n", err)
		return 1
	}

	results, err := testrunner.Run(files, testrunner.Options{
		ProjectRoot: projectRoot,
		Links:       effLinks,
	})
	if err != nil {
		fmt.Fprintf(stderr, "kora test: %v\n", err)
		return 1
	}

	if *format == "json" {
		ok, err := testrunner.WriteJSON(stdout, results)
		if err != nil {
			fmt.Fprintf(stderr, "kora test: %v\n", err)
			return 1
		}
		if !ok {
			return 1
		}
		return 0
	}

	if !testrunner.WriteHuman(stdout, results) {
		return 1
	}
	return 0
}

func defaultBuildOutput(srcPath string, target string, freestanding bool) string {
	base := filepath.Base(srcPath)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	if stem == "" {
		stem = base
	}
	if target != "" {
		if spec, err := driver.ResolveTarget(target); err == nil {
			if freestanding || spec.Freestanding {
				return stem + ".o"
			}
			return stem + spec.DefaultExt
		}
	}
	if freestanding {
		return stem + ".o"
	}
	if runtime.GOOS == "windows" {
		return stem + ".exe"
	}
	return stem
}

// parseInterleaved parses flags appearing either before or after positional
// arguments, returning the remaining positional arguments.
func parseInterleaved(fs *flag.FlagSet, args []string) ([]string, error) {
	var positionals []string
	var flagArgs []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			positionals = append(positionals, args[i+1:]...)
			break
		}
		if len(a) > 1 && a[0] == '-' {
			flagArgs = append(flagArgs, a)
			name := strings.TrimLeft(a, "-")
			if !strings.Contains(name, "=") {
				if f := fs.Lookup(name); f != nil {
					if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); !ok || !bf.IsBoolFlag() {
						if i+1 < len(args) {
							i++
							flagArgs = append(flagArgs, args[i])
						}
					}
				}
			}
			continue
		}
		positionals = append(positionals, a)
	}
	if err := fs.Parse(flagArgs); err != nil {
		return nil, err
	}
	return positionals, nil
}
