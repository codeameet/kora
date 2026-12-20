package driver

import (
	"bytes"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"kora/internal/checker"
	"kora/internal/codegen/c11"
)

func testExeName(base string) string {
	if runtime.GOOS == "windows" {
		return base + ".exe"
	}
	return base
}

func isolateTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	t.Setenv("TEMP", dir)
	t.Setenv("TMP", dir)
	return dir
}

func TestFindCCPrefersZig(t *testing.T) {
	cc, err := FindCC()
	if err != nil {
		t.Fatalf("FindCC() failed: %v", err)
	}
	base := strings.ToLower(filepath.Base(cc.Command))
	base = strings.TrimSuffix(base, ".exe")
	if base != "zig" {
		t.Fatalf("FindCC() command = %q (base %q), want zig", cc.Command, base)
	}
	if len(cc.Args) != 1 || cc.Args[0] != "cc" {
		t.Fatalf("FindCC() args = %v, want [cc]", cc.Args)
	}
}

func TestCheckFileReportsMissingFile(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "does_not_exist.kora")
	mod, src, diags, err := CheckFile(missing)
	if err == nil {
		t.Fatalf("CheckFile(%q) expected error, got nil (mod=%v, src=%q, diags=%v)", missing, mod, src, diags)
	}
}

func TestBuildAndRunTempCleanup(t *testing.T) {
	tmpRoot := isolateTempDir(t)
	cc, err := FindCC()
	if err != nil {
		t.Fatalf("FindCC() failed: %v", err)
	}

	cSource := strings.ReplaceAll(c11.RuntimeHeader, "static inline ", "") + `
void kora_fn_main(void) {
    kora_println_i64(42);
}

int main(void) {
    kora_fn_main();
    return 0;
}
`
	outBin := filepath.Join(t.TempDir(), testExeName("answer"))
	if err := BuildC(cSource, outBin, cc); err != nil {
		t.Fatalf("BuildC() failed: %v", err)
	}

	leftovers, err := filepath.Glob(filepath.Join(tmpRoot, "kora-build-*"))
	if err != nil {
		t.Fatalf("Glob failed: %v", err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("expected no leftover kora-build-* temp dirs, found: %v", leftovers)
	}

	cmd := exec.Command(outBin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("running built binary failed (%v), stderr: %s", err, stderr.String())
	}
	got := strings.ReplaceAll(stdout.String(), "\r\n", "\n")
	if got != "42\n" {
		t.Fatalf("stdout = %q, want %q (stderr: %s)", got, "42\n", stderr.String())
	}
}

func TestCheckFileValidAndInvalid(t *testing.T) {
	dir := t.TempDir()

	validPath := filepath.Join(dir, "valid.kora")
	validSrc := "fn main() {\n    println(42)\n}\n"
	if err := os.WriteFile(validPath, []byte(validSrc), 0o644); err != nil {
		t.Fatalf("write valid.kora: %v", err)
	}
	mod, src, diags, err := CheckFile(validPath)
	if err != nil {
		t.Fatalf("CheckFile(valid) unexpected error: %v", err)
	}
	if src != validSrc {
		t.Fatalf("CheckFile(valid) src mismatch: got %q, want %q", src, validSrc)
	}
	if diags == nil || diags.HasErrors() {
		t.Fatalf("CheckFile(valid) unexpected diagnostics:\n%s", diags.FormatHuman(src))
	}
	if mod == nil {
		t.Fatalf("CheckFile(valid) returned nil *ir.Module")
	}

	invalidPath := filepath.Join(dir, "invalid.kora")
	invalidSrc := "fn main() {\n    let x: i64 = \"oops\"\n}\n"
	if err := os.WriteFile(invalidPath, []byte(invalidSrc), 0o644); err != nil {
		t.Fatalf("write invalid.kora: %v", err)
	}
	mod, src, diags, err = CheckFile(invalidPath)
	if err != nil {
		t.Fatalf("CheckFile(invalid) unexpected error: %v", err)
	}
	if diags == nil || !diags.HasErrors() {
		t.Fatalf("CheckFile(invalid) expected diagnostics errors, got none")
	}
	if mod != nil {
		t.Fatalf("CheckFile(invalid) expected nil *ir.Module when errors exist")
	}
	if src != invalidSrc {
		t.Fatalf("CheckFile(invalid) src mismatch: got %q, want %q", src, invalidSrc)
	}
}

func TestRunFileAndTempCleanup(t *testing.T) {
	tmpRoot := isolateTempDir(t)
	dir := t.TempDir()

	validPath := filepath.Join(dir, "hello.kora")
	validSrc := "fn main() {\n    println(42)\n}\n"
	if err := os.WriteFile(validPath, []byte(validSrc), 0o644); err != nil {
		t.Fatalf("write hello.kora: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code, err := RunFile(validPath, &stdout, &stderr)
	if err != nil {
		t.Fatalf("RunFile(valid) unexpected error: %v", err)
	}
	if code != 0 {
		t.Fatalf("RunFile(valid) exit code = %d, want 0 (stderr: %s)", code, stderr.String())
	}
	got := strings.ReplaceAll(stdout.String(), "\r\n", "\n")
	if got != "42\n" {
		t.Fatalf("RunFile(valid) stdout = %q, want %q", got, "42\n")
	}

	for _, pat := range []string{"kora-build-*", "kora-run-*"} {
		leftovers, err := filepath.Glob(filepath.Join(tmpRoot, pat))
		if err != nil {
			t.Fatalf("Glob(%q) failed: %v", pat, err)
		}
		if len(leftovers) != 0 {
			t.Fatalf("expected no leftover %s temp dirs, found: %v", pat, leftovers)
		}
	}

	trapPath := filepath.Join(dir, "trap.kora")
	trapSrc := "fn main() {\n    let x = 1 / 0\n    println(x)\n}\n"
	if err := os.WriteFile(trapPath, []byte(trapSrc), 0o644); err != nil {
		t.Fatalf("write trap.kora: %v", err)
	}
	stdout.Reset()
	stderr.Reset()
	code, err = RunFile(trapPath, &stdout, &stderr)
	if err != nil {
		t.Fatalf("RunFile(trap) unexpected error: %v", err)
	}
	if code != 1 {
		t.Fatalf("RunFile(trap) exit code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "division by zero") {
		t.Fatalf("RunFile(trap) stderr = %q, want substring %q", stderr.String(), "division by zero")
	}
}

func TestResolveTargetAndUnsupported(t *testing.T) {
	cases := []struct {
		name         string
		zigTriple    string
		freestanding bool
		isWindows    bool
		defaultExt   string
	}{
		{"windows-x64", "x86_64-windows-gnu", false, true, ".exe"},
		{"linux-x64", "x86_64-linux-gnu", false, false, ""},
		{"linux-arm64", "aarch64-linux-gnu", false, false, ""},
		{"macos-arm64", "aarch64-macos", false, false, ""},
		{"arm-none-eabi", "thumb-freestanding-none", true, false, ".o"},
		{"riscv32", "riscv32-freestanding-none", true, false, ".o"},
	}

	supported := SupportedTargets()
	if len(supported) != len(cases) {
		t.Fatalf("SupportedTargets() len = %d (%v), want %d", len(supported), supported, len(cases))
	}

	for _, tc := range cases {
		spec, err := ResolveTarget(tc.name)
		if err != nil {
			t.Fatalf("ResolveTarget(%q) unexpected error: %v", tc.name, err)
		}
		if spec.Name != tc.name ||
			spec.ZigTriple != tc.zigTriple ||
			spec.Freestanding != tc.freestanding ||
			spec.IsWindows != tc.isWindows ||
			spec.DefaultExt != tc.defaultExt {
			t.Fatalf("ResolveTarget(%q) = %+v, want triple=%q freestanding=%v isWindows=%v ext=%q",
				tc.name, spec, tc.zigTriple, tc.freestanding, tc.isWindows, tc.defaultExt)
		}
	}

	_, err := ResolveTarget("potato")
	if err == nil {
		t.Fatalf("ResolveTarget(%q) expected error, got nil", "potato")
	}
	errMsg := err.Error()
	for _, tc := range cases {
		if !strings.Contains(errMsg, tc.name) {
			t.Fatalf("ResolveTarget(%q) error = %q, missing supported target %q", "potato", errMsg, tc.name)
		}
	}
}

func TestBuildWithLinkedCDriver(t *testing.T) {
	tmpRoot := isolateTempDir(t)
	dir := t.TempDir()

	helperPath := filepath.Join(dir, "helper.c")
	helperSrc := `#include <stdint.h>

int32_t helper_add(int32_t a, int32_t b) {
    int32_t unused_warning_var = 999;
    return a + b;
}
`
	if err := os.WriteFile(helperPath, []byte(helperSrc), 0o644); err != nil {
		t.Fatalf("write helper.c: %v", err)
	}

	koraPath := filepath.Join(dir, "app.kora")
	koraSrc := `extern fn helper_add(a: i32, b: i32) -> i32

fn main() {
    let sum = helper_add(19, 23)
    println(sum)
}
`
	if err := os.WriteFile(koraPath, []byte(koraSrc), 0o644); err != nil {
		t.Fatalf("write app.kora: %v", err)
	}

	mod, src, diags, err := CheckFile(koraPath)
	if err != nil {
		t.Fatalf("CheckFile(app.kora) unexpected error: %v", err)
	}
	if diags.HasErrors() {
		t.Fatalf("CheckFile(app.kora) unexpected diagnostics:\n%s", diags.FormatHuman(src))
	}

	cc, err := FindCC()
	if err != nil {
		t.Fatalf("FindCC() failed: %v", err)
	}

	outBin := filepath.Join(dir, testExeName("linked_app"))
	cSource := c11.Emit(mod, koraPath)
	opts := BuildOptions{Links: []string{helperPath}}
	if err := BuildCWithOptions(cSource, outBin, cc, opts); err != nil {
		t.Fatalf("BuildCWithOptions(linked) failed: %v", err)
	}

	leftovers, err := filepath.Glob(filepath.Join(tmpRoot, "kora-build-*"))
	if err != nil {
		t.Fatalf("Glob failed: %v", err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("expected no leftover kora-build-* temp dirs, found: %v", leftovers)
	}

	cmd := exec.Command(outBin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("running linked binary failed (%v), stderr: %s", err, stderr.String())
	}
	got := strings.ReplaceAll(stdout.String(), "\r\n", "\n")
	if got != "42\n" {
		t.Fatalf("linked binary stdout = %q, want %q", got, "42\n")
	}

	// Verify Kora's own generated C source still compiles with -Wall -Wextra -Werror.
	warnKoraC := `int main(void) { int kora_unused = 1; return 0; }`
	warnOut := filepath.Join(dir, testExeName("warn_app"))
	if err := BuildCWithOptions(warnKoraC, warnOut, cc, opts); err == nil {
		t.Fatalf("expected BuildCWithOptions to fail with -Werror on warning in Kora C source")
	}

	// Verify --link is rejected in freestanding mode.
	if err := BuildCWithOptions(cSource, filepath.Join(dir, "fs.o"), cc, BuildOptions{
		Freestanding: true,
		Links:        []string{helperPath},
	}); err == nil {
		t.Fatalf("expected BuildCWithOptions to reject --link in freestanding mode")
	}
}

func TestCrossCompileTargets(t *testing.T) {
	cc, err := FindZigCC()
	if err != nil {
		t.Fatalf("FindZigCC() failed: %v", err)
	}
	dir := t.TempDir()

	hostedPath := filepath.Join(dir, "hosted.kora")
	if err := os.WriteFile(hostedPath, []byte("fn main() {\n    println(42)\n}\n"), 0o644); err != nil {
		t.Fatalf("write hosted.kora: %v", err)
	}
	hostedMod, hostedSrc, hostedDiags, err := CheckFile(hostedPath)
	if err != nil {
		t.Fatalf("CheckFile(hosted.kora) unexpected error: %v", err)
	}
	if hostedDiags.HasErrors() {
		t.Fatalf("CheckFile(hosted.kora) unexpected diagnostics:\n%s", hostedDiags.FormatHuman(hostedSrc))
	}
	hostedC := c11.Emit(hostedMod, hostedPath)

	libPath := filepath.Join(dir, "dsp.kora")
	if err := os.WriteFile(libPath, []byte("fn add_i32(a: i32, b: i32) -> i32 {\n    return a + b\n}\n"), 0o644); err != nil {
		t.Fatalf("write dsp.kora: %v", err)
	}
	libMod, libSrc, libDiags, err := CheckFileWithOptions(libPath, checker.CheckOptions{Freestanding: true})
	if err != nil {
		t.Fatalf("CheckFileWithOptions(dsp.kora) unexpected error: %v", err)
	}
	if libDiags.HasErrors() {
		t.Fatalf("CheckFileWithOptions(dsp.kora) unexpected diagnostics:\n%s", libDiags.FormatHuman(libSrc))
	}
	libC := c11.Emit(libMod, libPath)

	cases := []struct {
		target      string
		outName     string
		cSource     string
		wantMachine uint16
	}{
		{target: "linux-arm64", outName: "hosted_arm64", cSource: hostedC, wantMachine: 0x00B7},   // EM_AARCH64
		{target: "arm-none-eabi", outName: "dsp_arm.o", cSource: libC, wantMachine: 0x0028},     // EM_ARM
		{target: "riscv32", outName: "dsp_riscv32.o", cSource: libC, wantMachine: 0x00F3},       // EM_RISCV
	}

	for _, tc := range cases {
		outPath := filepath.Join(dir, tc.outName)
		if err := BuildCWithOptions(tc.cSource, outPath, cc, BuildOptions{Target: tc.target}); err != nil {
			t.Fatalf("BuildCWithOptions(target=%s) failed: %v", tc.target, err)
		}
		data, err := os.ReadFile(outPath)
		if err != nil {
			t.Fatalf("read output %s: %v", outPath, err)
		}
		if len(data) < 20 || string(data[:4]) != "\x7fELF" {
			t.Fatalf("target %s output %s is not a valid ELF file (len=%d)", tc.target, outPath, len(data))
		}
		gotMachine := binary.LittleEndian.Uint16(data[18:20])
		if gotMachine != tc.wantMachine {
			t.Fatalf("target %s ELF e_machine = 0x%04X, want 0x%04X", tc.target, gotMachine, tc.wantMachine)
		}
	}
}

func TestRunRejectsCrossTargetAndFreestanding(t *testing.T) {
	dir := t.TempDir()
	koraPath := filepath.Join(dir, "hello.kora")
	if err := os.WriteFile(koraPath, []byte("fn main() {\n    println(1)\n}\n"), 0o644); err != nil {
		t.Fatalf("write hello.kora: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code, err := RunFileWithOptions(koraPath, &stdout, &stderr, BuildOptions{Target: "linux-arm64"})
	if err == nil || code == 0 {
		t.Fatalf("RunFileWithOptions(target=linux-arm64) got (code=%d, err=%v), want non-zero & error", code, err)
	}
	if !strings.Contains(err.Error(), "kora build") {
		t.Fatalf("RunFileWithOptions(target) error = %q, expected suggestion to use kora build", err.Error())
	}

	code, err = RunFileWithOptions(koraPath, &stdout, &stderr, BuildOptions{Freestanding: true})
	if err == nil || code == 0 {
		t.Fatalf("RunFileWithOptions(freestanding=true) got (code=%d, err=%v), want non-zero & error", code, err)
	}
	if !strings.Contains(err.Error(), "kora build") {
		t.Fatalf("RunFileWithOptions(freestanding) error = %q, expected suggestion to use kora build", err.Error())
	}
}

func TestCheckFileFreestandingAllowsMissingMain(t *testing.T) {
	dir := t.TempDir()
	libPath := filepath.Join(dir, "lib.kora")
	libSrc := "fn helper(x: i32) -> i32 {\n    return x + 1\n}\n"
	if err := os.WriteFile(libPath, []byte(libSrc), 0o644); err != nil {
		t.Fatalf("write lib.kora: %v", err)
	}

	mod, _, diags, err := CheckFileWithOptions(libPath, checker.CheckOptions{Freestanding: true})
	if err != nil {
		t.Fatalf("CheckFileWithOptions(freestanding=true) unexpected error: %v", err)
	}
	if diags.HasErrors() {
		t.Fatalf("CheckFileWithOptions(freestanding=true) unexpected diagnostics:\n%s", diags.FormatHuman(libSrc))
	}
	if mod == nil {
		t.Fatalf("CheckFileWithOptions(freestanding=true) returned nil module")
	}

	mod, _, diags, err = CheckFileWithOptions(libPath, checker.CheckOptions{Freestanding: false})
	if err != nil {
		t.Fatalf("CheckFileWithOptions(freestanding=false) unexpected error: %v", err)
	}
	if !diags.HasErrors() {
		t.Fatalf("CheckFileWithOptions(freestanding=false) expected E2011 error, got none")
	}
	if mod != nil {
		t.Fatalf("CheckFileWithOptions(freestanding=false) expected nil module")
	}
	formatted := diags.FormatHuman(libSrc)
	if !strings.Contains(formatted, "E2011") {
		t.Fatalf("CheckFileWithOptions(freestanding=false) diagnostics = %q, want E2011", formatted)
	}
}
