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
	"kora/internal/driver"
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
	case "build":
		return cmdBuild(args[1:], stderr)
	case "run":
		return cmdRun(args[1:], stdout, stderr)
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
	fmt.Fprintln(w, "  build <file.kora> [-o out] [--target=<alias>] [--freestanding] [--link=<path>]...")
	fmt.Fprintln(w, "      compile a Kora file to a native binary or freestanding object")
	fmt.Fprintln(w, "  run <file.kora> [--link=<path>]...")
	fmt.Fprintln(w, "      compile and run a Kora file on the host")
	fmt.Fprintln(w, "")
	fmt.Fprintf(w, "supported targets: %s\n", strings.Join(driver.SupportedTargets(), ", "))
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
	if len(pos) != 1 {
		fmt.Fprintln(stderr, "usage: kora check <file.kora> [--format=json] [--freestanding]")
		return 1
	}
	if *format != "human" && *format != "json" {
		fmt.Fprintf(stderr, "kora check: unsupported format %q (expected \"human\" or \"json\")\n", *format)
		return 1
	}

	_, src, diags, err := driver.CheckFileWithOptions(pos[0], checker.CheckOptions{
		Freestanding: *freestanding,
	})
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
	if len(pos) != 1 {
		fmt.Fprintln(stderr, "usage: kora emit-c <file.kora> [-o out.c] [--freestanding]")
		return 1
	}

	file := pos[0]
	mod, src, diags, err := driver.CheckFileWithOptions(file, checker.CheckOptions{
		Freestanding: *freestanding,
	})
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
	if len(pos) != 1 {
		fmt.Fprintln(stderr, "usage: kora build <file.kora> [-o out] [--target=<alias>] [--freestanding] [--link=<path>]...")
		return 1
	}

	effectiveFreestanding := *freestanding
	var spec driver.TargetSpec
	if *target != "" {
		spec, err = driver.ResolveTarget(*target)
		if err != nil {
			fmt.Fprintf(stderr, "kora: %v\n", err)
			return 1
		}
		if spec.Freestanding {
			effectiveFreestanding = true
		}
	}
	if effectiveFreestanding && len(links) > 0 {
		fmt.Fprintln(stderr, "kora: --link cannot be combined with --freestanding or bare-metal object targets")
		return 1
	}

	file := pos[0]
	mod, src, diags, err := driver.CheckFileWithOptions(file, checker.CheckOptions{
		Freestanding: effectiveFreestanding,
	})
	if err != nil {
		fmt.Fprintf(stderr, "kora: %v\n", err)
		return 1
	}
	if diags.HasErrors() {
		io.WriteString(stderr, diags.FormatHuman(src))
		return 1
	}

	var cc driver.Compiler
	if *target != "" {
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
		output = defaultBuildOutput(file, *target, effectiveFreestanding)
	}

	cSource := c11.Emit(mod, file)
	opts := driver.BuildOptions{
		Target:       *target,
		Freestanding: *freestanding,
		Links:        []string(links),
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
	if len(pos) != 1 {
		fmt.Fprintln(stderr, "usage: kora run <file.kora> [--link=<path>]...")
		return 1
	}

	opts := driver.BuildOptions{
		Target:       *target,
		Freestanding: *freestanding,
		Links:        []string(links),
	}
	code, err := driver.RunFileWithOptions(pos[0], stdout, stderr, opts)
	if err != nil {
		fmt.Fprintf(stderr, "kora: %v\n", err)
		return 1
	}
	return code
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
