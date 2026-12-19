package driver

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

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
