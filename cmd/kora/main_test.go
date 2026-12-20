package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDefaultBuildOutput(t *testing.T) {
	hostExe := "app"
	if runtime.GOOS == "windows" {
		hostExe = "app.exe"
	}

	cases := []struct {
		src          string
		target       string
		freestanding bool
		want         string
	}{
		{"dir/app.kora", "", false, hostExe},
		{"dir/app.kora", "", true, "app.o"},
		{"dir/app.kora", "windows-x64", false, "app.exe"},
		{"dir/app.kora", "windows-x64", true, "app.o"},
		{"dir/app.kora", "linux-x64", false, "app"},
		{"dir/app.kora", "linux-arm64", false, "app"},
		{"dir/app.kora", "macos-arm64", false, "app"},
		{"dir/app.kora", "arm-none-eabi", false, "app.o"},
		{"dir/app.kora", "riscv32", false, "app.o"},
	}

	for _, tc := range cases {
		got := defaultBuildOutput(tc.src, tc.target, tc.freestanding)
		if got != tc.want {
			t.Fatalf("defaultBuildOutput(%q, %q, %v) = %q, want %q",
				tc.src, tc.target, tc.freestanding, got, tc.want)
		}
	}
}

func TestCLIFreestandingAndLinkFlags(t *testing.T) {
	dir := t.TempDir()
	libPath := filepath.Join(dir, "lib.kora")
	if err := os.WriteFile(libPath, []byte("fn add(a: i32, b: i32) -> i32 {\n    return a + b\n}\n"), 0o644); err != nil {
		t.Fatalf("write lib.kora: %v", err)
	}

	var stdout, stderr bytes.Buffer
	if code := run([]string{"check", libPath, "--format=json"}, &stdout, &stderr); code == 0 {
		t.Fatalf("expected kora check without --freestanding to fail on missing main")
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"check", libPath, "--format=json", "--freestanding"}, &stdout, &stderr); code != 0 {
		t.Fatalf("kora check --freestanding failed (code=%d): stderr=%s stdout=%s", code, stderr.String(), stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	outC := filepath.Join(dir, "lib.c")
	if code := run([]string{"emit-c", "--freestanding", "-o", outC, libPath}, &stdout, &stderr); code != 0 {
		t.Fatalf("kora emit-c --freestanding failed (code=%d): %s", code, stderr.String())
	}
	cBytes, err := os.ReadFile(outC)
	if err != nil {
		t.Fatalf("read emitted C: %v", err)
	}
	if !strings.Contains(string(cBytes), "KORA_FREESTANDING") {
		t.Fatalf("emitted C missing KORA_FREESTANDING guard")
	}

	// kora run rejects --target= and --freestanding cleanly.
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"run", "--target=linux-arm64", libPath}, &stdout, &stderr); code != 1 {
		t.Fatalf("expected kora run --target to exit 1, got %d", code)
	}
	if !strings.Contains(stderr.String(), "kora build") {
		t.Fatalf("expected helpful kora build message, got: %q", stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"run", "--freestanding", libPath}, &stdout, &stderr); code != 1 {
		t.Fatalf("expected kora run --freestanding to exit 1, got %d", code)
	}
	if !strings.Contains(stderr.String(), "kora build") {
		t.Fatalf("expected helpful kora build message, got: %q", stderr.String())
	}

	// Repeatable --link supports both --link=path and --link path forms.
	aPath := filepath.Join(dir, "a.c")
	bPath := filepath.Join(dir, "b.c")
	if err := os.WriteFile(aPath, []byte("#include <stdint.h>\nint32_t part_a(void) { int32_t u = 1; return 19; }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bPath, []byte("#include <stdint.h>\nint32_t part_b(void) { return 23; }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	appPath := filepath.Join(dir, "app.kora")
	appSrc := "extern fn part_a() -> i32\nextern fn part_b() -> i32\nfn main() {\n    println(part_a() + part_b())\n}\n"
	if err := os.WriteFile(appPath, []byte(appSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"run", appPath, "--link=" + aPath, "--link", bPath}, &stdout, &stderr); code != 0 {
		t.Fatalf("kora run --link failed (code=%d): %s", code, stderr.String())
	}
	if got := strings.ReplaceAll(stdout.String(), "\r\n", "\n"); got != "42\n" {
		t.Fatalf("kora run --link stdout = %q, want %q", got, "42\n")
	}

	// Cross-compile via CLI build --target=arm-none-eabi.
	outObj := filepath.Join(dir, "lib.o")
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"build", "--target=arm-none-eabi", "-o", outObj, libPath}, &stdout, &stderr); code != 0 {
		t.Fatalf("kora build --target=arm-none-eabi failed (code=%d): %s", code, stderr.String())
	}
	objBytes, err := os.ReadFile(outObj)
	if err != nil {
		t.Fatalf("read arm object: %v", err)
	}
	if len(objBytes) < 4 || string(objBytes[:4]) != "\x7fELF" {
		t.Fatalf("expected ELF object output for arm-none-eabi")
	}
}
