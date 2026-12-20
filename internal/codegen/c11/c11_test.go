package c11

import (
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"kora/internal/checker"
	"kora/internal/diag"
	"kora/internal/ir"
	"kora/internal/parser"
	"kora/internal/types"
)

const zigBin = `C:\Users\ameet\AppData\Local\Microsoft\WinGet\Links\zig.exe`

func exeName(base string) string {
	if runtime.GOOS == "windows" {
		return base + ".exe"
	}
	return base
}

func zigCompileAndRun(t *testing.T, name string, files map[string]string, flags ...string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	var cFiles []string
	for fname, content := range files {
		p := filepath.Join(dir, fname)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", fname, err)
		}
		if strings.HasSuffix(fname, ".c") {
			cFiles = append(cFiles, p)
		}
	}
	outBin := filepath.Join(dir, exeName(name))
	args := []string{"cc", "-std=c11", "-Wall", "-Wextra", "-Werror"}
	args = append(args, flags...)
	args = append(args, cFiles...)
	args = append(args, "-o", outBin)
	if runtime.GOOS != "windows" {
		args = append(args, "-lm")
	}
	cmd := exec.Command(zigBin, args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("zig cc failed (%v):\n%s", err, string(out))
	}
	runCmd := exec.Command(outBin)
	var stdout, stderr strings.Builder
	runCmd.Stdout = &stdout
	runCmd.Stderr = &stderr
	if err := runCmd.Run(); err != nil {
		t.Fatalf("run %s failed (%v)\nstdout:\n%s\nstderr:\n%s", name, err, stdout.String(), stderr.String())
	}
	return stdout.String(), stderr.String()
}

func zigCompileAndExpectExit(t *testing.T, name string, src string, wantCode int, wantStderrSubstr string) {
	t.Helper()
	dir := t.TempDir()
	cPath := filepath.Join(dir, "out.c")
	if err := os.WriteFile(cPath, []byte(src), 0o644); err != nil {
		t.Fatalf("write out.c: %v", err)
	}
	outBin := filepath.Join(dir, exeName(name))
	args := []string{"cc", "-std=c11", "-Wall", "-Wextra", "-Werror", cPath, "-o", outBin}
	if runtime.GOOS != "windows" {
		args = append(args, "-lm")
	}
	cmd := exec.Command(zigBin, args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("zig cc failed (%v):\n%s", err, string(out))
	}
	runCmd := exec.Command(outBin)
	var stdout, stderr strings.Builder
	runCmd.Stdout = &stdout
	runCmd.Stderr = &stderr
	err := runCmd.Run()
	if wantCode == 0 {
		if err != nil {
			t.Fatalf("expected exit 0, got %v (stderr: %s)", err, stderr.String())
		}
		return
	}
	if err == nil {
		t.Fatalf("expected non-zero exit %d, got 0 (stdout: %q)", wantCode, stdout.String())
	}
	if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() != wantCode {
		t.Fatalf("expected exit %d, got %d (stderr: %s)", wantCode, exitErr.ExitCode(), stderr.String())
	}
	if wantStderrSubstr != "" && !strings.Contains(stderr.String(), wantStderrSubstr) {
		t.Fatalf("stderr = %q, want substring %q", stderr.String(), wantStderrSubstr)
	}
}

func TestCodegenPortableNoExtensions(t *testing.T) {
	mod := &ir.Module{
		Funcs: []*ir.Function{
			{
				Name: "helper",
				Params: []ir.Param{
					{ID: 1, Name: "a", Type: types.TypeI64, Mode: ir.PassRead},
					{ID: 2, Name: "b", Type: types.TypeI64, Mode: ir.PassRead},
				},
				Locals: []ir.Local{
					{ID: 3, Name: "sum", Type: types.TypeI64, Mutable: false},
				},
				Return: types.TypeI64,
				Body: &ir.Block{
					Span: diag.Span{File: "test.kora", Line: 2},
					Stmts: []ir.Stmt{
						&ir.AssignStmt{
							Target: 3,
							Value:  ir.Value{Op: ir.OpAdd, Type: types.TypeI64, Left: 1, Right: 2},
							Span:   diag.Span{File: "test.kora", Line: 3},
						},
						&ir.ReturnStmt{
							HasValue: true,
							Value:    3,
							Span:     diag.Span{File: "test.kora", Line: 4},
						},
					},
				},
				Span: diag.Span{File: "test.kora", Line: 1},
			},
			{
				Name: "main",
				Locals: []ir.Local{
					{ID: 1, Name: "unused_i", Type: types.TypeI64},
					{ID: 2, Name: "unused_f", Type: types.TypeF64},
					{ID: 3, Name: "unused_b", Type: types.TypeBool},
					{ID: 4, Name: "unused_s", Type: types.TypeStr},
				},
				Return: types.TypeVoid,
				Body: &ir.Block{
					Span: diag.Span{File: "test.kora", Line: 7},
					Stmts: []ir.Stmt{
						&ir.AssignStmt{
							Target: 1,
							Value:  ir.Value{Op: ir.OpConstInt, Type: types.TypeI64, IntVal: 40},
							Span:   diag.Span{File: "test.kora", Line: 8},
						},
						&ir.AssignStmt{
							Target: 1,
							Value:  ir.Value{Op: ir.OpCall, Type: types.TypeI64, Callee: "helper", Args: []ir.TempID{1, 1}},
							Span:   diag.Span{File: "test.kora", Line: 9},
						},
					},
				},
				Span: diag.Span{File: "test.kora", Line: 6},
			},
		},
	}

	src := Emit(mod, `C:\proj\test.kora`)

	if strings.Contains(src, "__builtin_") {
		t.Fatalf("emitted C must not contain GCC __builtin_ extensions")
	}
	if strings.Contains(RuntimeHeader, "__builtin_") {
		t.Fatalf("kora_rt.h must not contain GCC __builtin_ extensions")
	}
	if !strings.Contains(src, `#line 3 "C:\\proj\\test.kora"`) {
		t.Fatalf("expected escaped #line directive, got:\n%s", src)
	}
	if !strings.Contains(src, "int64_t kora_fn_helper(int64_t kora_v1, int64_t kora_v2);") {
		t.Fatalf("expected forward prototype for kora_fn_helper, got:\n%s", src)
	}
	if !strings.Contains(src, "void kora_fn_main(void);") {
		t.Fatalf("expected forward prototype for kora_fn_main, got:\n%s", src)
	}
	if !strings.Contains(src, "int64_t kora_v1 = 0;") ||
		!strings.Contains(src, "double kora_v2 = 0.0;") ||
		!strings.Contains(src, "bool kora_v3 = false;") ||
		!strings.Contains(src, `kora_str kora_v4 = { "", 0 };`) {
		t.Fatalf("expected zero-initialized locals, got:\n%s", src)
	}
	if !strings.Contains(src, "int main(void)") || !strings.Contains(src, "kora_fn_main();") {
		t.Fatalf("expected int main(void) calling kora_fn_main(), got:\n%s", src)
	}

	// Verify it compiles cleanly with zig cc -std=c11 -Wall -Wextra -Werror (hosted and freestanding -c).
	zigCompileAndRun(t, "portable_check", map[string]string{"out.c": src})

	dir := t.TempDir()
	cPath := filepath.Join(dir, "out.c")
	oPath := filepath.Join(dir, "out.o")
	if err := os.WriteFile(cPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(zigBin, "cc", "-std=c11", "-Wall", "-Wextra", "-Werror", "-DKORA_FREESTANDING", "-c", cPath, "-o", oPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("freestanding compile failed (%v):\n%s", err, string(out))
	}
}

func TestCodegenStringEscaping(t *testing.T) {
	cases := []struct {
		name   string
		sample string
		checks func(t *testing.T, src string)
	}{
		{
			name:   "standard_and_nul_and_utf8",
			sample: "quote:\" slash:\\ nl:\n tab:\t nul:\x00a nul0:\x000 utf8:नमस्ते",
			checks: func(t *testing.T, src string) {
				t.Helper()
				if !strings.Contains(src, `\000a`) || !strings.Contains(src, `\0000`) {
					t.Fatalf("expected 3-digit octal NUL escape immune to trailing hex/digit, got:\n%s", src)
				}
				if !strings.Contains(src, `\"`) || !strings.Contains(src, `\\`) || !strings.Contains(src, `\n`) || !strings.Contains(src, `\t`) {
					t.Fatalf("expected standard escapes in emitted C, got:\n%s", src)
				}
			},
		},
		{
			name:   "trigraph_wait",
			sample: "wait??!",
			checks: func(t *testing.T, src string) {
				t.Helper()
				if strings.Contains(src, "??") {
					t.Fatalf("emitted C must not contain consecutive '??', got:\n%s", src)
				}
			},
		},
		{
			name:   "trigraph_slash_before_quote",
			sample: "a??/",
			checks: func(t *testing.T, src string) {
				t.Helper()
				if strings.Contains(src, "??") {
					t.Fatalf("emitted C must not contain consecutive '??', got:\n%s", src)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mod := &ir.Module{
				Funcs: []*ir.Function{
					{
						Name: "main",
						Locals: []ir.Local{
							{ID: 1, Name: "s", Type: types.TypeStr},
						},
						Return: types.TypeVoid,
						Body: &ir.Block{
							Stmts: []ir.Stmt{
								&ir.AssignStmt{
									Target: 1,
									Value:  ir.Value{Op: ir.OpConstStr, Type: types.TypeStr, StrVal: tc.sample},
									Span:   diag.Span{File: "s.kora", Line: 1},
								},
								&ir.CallStmt{
									Value: ir.Value{Op: ir.OpPrint, Type: types.TypeVoid, Args: []ir.TempID{1}},
									Span:  diag.Span{File: "s.kora", Line: 2},
								},
							},
						},
					},
				},
			}

			src := Emit(mod, "s.kora")

			wantLen := fmt.Sprintf("(size_t)%d", len(tc.sample))
			if !strings.Contains(src, wantLen) {
				t.Fatalf("expected byte length %s in emitted C, got:\n%s", wantLen, src)
			}
			if tc.checks != nil {
				tc.checks(t, src)
			}

			stdout, _ := zigCompileAndRun(t, "str_escape_"+tc.name, map[string]string{"out.c": src})
			if runtime.GOOS == "windows" {
				stdout = strings.ReplaceAll(stdout, "\r\n", "\n")
			}
			if stdout != tc.sample {
				t.Fatalf("round-trip string mismatch:\ngot:  %q (len=%d)\nwant: %q (len=%d)", stdout, len(stdout), tc.sample, len(tc.sample))
			}
		})
	}
}

func TestCodegenInt64MinLiteral(t *testing.T) {
	mod := &ir.Module{
		Funcs: []*ir.Function{
			{
				Name: "main",
				Locals: []ir.Local{
					{ID: 1, Name: "m", Type: types.TypeI64},
				},
				Return: types.TypeVoid,
				Body: &ir.Block{
					Stmts: []ir.Stmt{
						&ir.AssignStmt{
							Target: 1,
							Value:  ir.Value{Op: ir.OpConstInt, Type: types.TypeI64, IntVal: math.MinInt64},
							Span:   diag.Span{File: "m.kora", Line: 1},
						},
						&ir.CallStmt{
							Value: ir.Value{Op: ir.OpPrintln, Type: types.TypeVoid, Args: []ir.TempID{1}},
							Span:  diag.Span{File: "m.kora", Line: 2},
						},
					},
				},
			},
		},
	}

	src := Emit(mod, "m.kora")
	if !strings.Contains(src, "(-9223372036854775807LL - 1LL)") {
		t.Fatalf("expected portable INT64_MIN literal, got:\n%s", src)
	}

	stdout, _ := zigCompileAndRun(t, "min_i64", map[string]string{"out.c": src})
	if strings.TrimSpace(stdout) != "-9223372036854775808" {
		t.Fatalf("unexpected stdout: %q", stdout)
	}
}

func TestCodegenWhileAndPrintDispatch(t *testing.T) {
	mod := &ir.Module{
		Funcs: []*ir.Function{
			{
				Name: "main",
				Locals: []ir.Local{
					{ID: 1, Name: "i", Type: types.TypeI64, Mutable: true},
					{ID: 2, Name: "acc", Type: types.TypeI64, Mutable: true},
					{ID: 3, Type: types.TypeI64},
					{ID: 4, Type: types.TypeBool},
					{ID: 5, Type: types.TypeI64},
					{ID: 6, Type: types.TypeI64},
					{ID: 7, Type: types.TypeBool},
					{ID: 8, Type: types.TypeF64},
					{ID: 9, Type: types.TypeF64},
					{ID: 10, Type: types.TypeBool},
					{ID: 11, Type: types.TypeStr},
				},
				Return: types.TypeVoid,
				Body: &ir.Block{
					Stmts: []ir.Stmt{
						&ir.AssignStmt{Target: 1, Value: ir.Value{Op: ir.OpConstInt, Type: types.TypeI64, IntVal: 0}},
						&ir.AssignStmt{Target: 2, Value: ir.Value{Op: ir.OpConstInt, Type: types.TypeI64, IntVal: 0}},
						&ir.WhileStmt{
							CondBlock: &ir.Block{
								Stmts: []ir.Stmt{
									&ir.AssignStmt{Target: 3, Value: ir.Value{Op: ir.OpConstInt, Type: types.TypeI64, IntVal: 6}},
									&ir.AssignStmt{Target: 4, Value: ir.Value{Op: ir.OpLt, Type: types.TypeBool, Left: 1, Right: 3}},
								},
							},
							Cond: 4,
							Body: &ir.Block{
								Stmts: []ir.Stmt{
									&ir.AssignStmt{Target: 5, Value: ir.Value{Op: ir.OpConstInt, Type: types.TypeI64, IntVal: 1}},
									&ir.AssignStmt{Target: 1, Value: ir.Value{Op: ir.OpAdd, Type: types.TypeI64, Left: 1, Right: 5}},
									&ir.AssignStmt{Target: 6, Value: ir.Value{Op: ir.OpConstInt, Type: types.TypeI64, IntVal: 2}},
									&ir.AssignStmt{Target: 5, Value: ir.Value{Op: ir.OpMod, Type: types.TypeI64, Left: 1, Right: 6}},
									&ir.AssignStmt{Target: 6, Value: ir.Value{Op: ir.OpConstInt, Type: types.TypeI64, IntVal: 0}},
									&ir.AssignStmt{Target: 7, Value: ir.Value{Op: ir.OpNe, Type: types.TypeBool, Left: 5, Right: 6}},
									&ir.IfStmt{
										Cond: 7,
										Then: &ir.Block{Stmts: []ir.Stmt{&ir.ContinueStmt{}}},
									},
									&ir.AssignStmt{Target: 2, Value: ir.Value{Op: ir.OpAdd, Type: types.TypeI64, Left: 2, Right: 1}},
								},
							},
						},
						&ir.CallStmt{Value: ir.Value{Op: ir.OpPrintln, Type: types.TypeVoid, Args: []ir.TempID{2}}},
						&ir.AssignStmt{Target: 8, Value: ir.Value{Op: ir.OpConstFloat, Type: types.TypeF64, FloatVal: 1.0}},
						&ir.AssignStmt{Target: 9, Value: ir.Value{Op: ir.OpConstFloat, Type: types.TypeF64, FloatVal: 0.4}},
						&ir.CallStmt{Value: ir.Value{Op: ir.OpPrintln, Type: types.TypeVoid, Args: []ir.TempID{8}}},
						&ir.CallStmt{Value: ir.Value{Op: ir.OpPrintln, Type: types.TypeVoid, Args: []ir.TempID{9}}},
						&ir.AssignStmt{Target: 10, Value: ir.Value{Op: ir.OpConstBool, Type: types.TypeBool, BoolVal: true}},
						&ir.CallStmt{Value: ir.Value{Op: ir.OpPrintln, Type: types.TypeVoid, Args: []ir.TempID{10}}},
						&ir.AssignStmt{Target: 11, Value: ir.Value{Op: ir.OpConstStr, Type: types.TypeStr, StrVal: "hi"}},
						&ir.CallStmt{Value: ir.Value{Op: ir.OpPrintln, Type: types.TypeVoid, Args: []ir.TempID{11}}},
					},
				},
			},
		},
	}

	src := Emit(mod, "loop.kora")
	stdout, _ := zigCompileAndRun(t, "loop_print", map[string]string{"out.c": src})
	if runtime.GOOS == "windows" {
		stdout = strings.ReplaceAll(stdout, "\r\n", "\n")
	}
	want := "12\n1\n0.4\ntrue\nhi\n"
	if stdout != want {
		t.Fatalf("unexpected stdout:\ngot:  %q\nwant: %q", stdout, want)
	}
}

func TestRTArithmeticEdgeCases(t *testing.T) {
	harness := `#include "kora_rt.h"
#include <assert.h>
#include <stdio.h>

int main(void) {
    /* Floored division and modulo (i64) */
    assert(kora_i64_div(-7, 3) == -3);
    assert(kora_i64_mod(-7, 3) == 2);
    assert(kora_i64_div(7, -3) == -3);
    assert(kora_i64_mod(7, -3) == -2);
    assert(kora_i64_div(-7, -3) == 2);
    assert(kora_i64_mod(-7, -3) == -1);
    assert(kora_i64_div(7, 3) == 2);
    assert(kora_i64_mod(7, 3) == 1);
    assert(kora_i64_div(0, -3) == 0);
    assert(kora_i64_mod(0, -3) == 0);
    assert(kora_i64_div(INT64_MIN, 1) == INT64_MIN);
    assert(kora_i64_mod(INT64_MIN, 1) == 0);
    assert(kora_i64_div(INT64_MIN, -2) == (INT64_MAX / 2) + 1);
    assert(kora_i64_mod(INT64_MIN, -2) == 0);
    assert(kora_i64_div(INT64_MIN, 3) == -3074457345618258603LL);
    assert(kora_i64_mod(INT64_MIN, 3) == 1);

    /* Safe i8/i16/i32 arithmetic */
    assert(kora_i8_add(100, 27) == 127);
    assert(kora_i8_sub(-100, 28) == -128);
    assert(kora_i8_mul(-16, 8) == -128);
    assert(kora_i8_neg(127) == -127);
    assert(kora_i8_div(-7, 3) == -3);
    assert(kora_i8_mod(-7, 3) == 2);
    assert(kora_i16_add(30000, 2767) == 32767);
    assert(kora_i16_sub(-30000, 2768) == -32768);
    assert(kora_i16_mul(256, -128) == -32768);
    assert(kora_i16_div(-7, 3) == -3);
    assert(kora_i16_mod(-7, 3) == 2);
    assert(kora_i32_add(INT32_MAX, 0) == INT32_MAX);
    assert(kora_i32_sub(INT32_MIN, 0) == INT32_MIN);
    assert(kora_i32_mul(65536, -32768) == INT32_MIN);
    assert(kora_i32_neg(INT32_MAX) == INT32_MIN + 1);
    assert(kora_i32_div(-7, 3) == -3);
    assert(kora_i32_mod(-7, 3) == 2);

    /* Safe u8/u16/u32/u64 arithmetic */
    assert(kora_u8_add(200, 55) == 255);
    assert(kora_u8_sub(255, 255) == 0);
    assert(kora_u8_mul(15, 17) == 255);
    assert(kora_u8_div(255, 10) == 25);
    assert(kora_u8_mod(255, 10) == 5);
    assert(kora_u16_add(65530, 5) == 65535);
    assert(kora_u16_sub(65535, 65535) == 0);
    assert(kora_u16_mul(257, 255) == 65535);
    assert(kora_u32_add(UINT32_MAX, 0) == UINT32_MAX);
    assert(kora_u32_sub(UINT32_MAX, UINT32_MAX) == 0);
    assert(kora_u32_mul(65535U, 65537U) == UINT32_MAX);
    assert(kora_u64_add(UINT64_MAX - 10ULL, 10ULL) == UINT64_MAX);
    assert(kora_u64_sub(UINT64_MAX, UINT64_MAX) == 0ULL);
    assert(kora_u64_mul(UINT64_MAX, 1ULL) == UINT64_MAX);
    assert(kora_u64_mul(0ULL, UINT64_MAX) == 0ULL);
    assert(kora_u64_div(UINT64_MAX, 3ULL) == 6148914691236517205ULL);
    assert(kora_u64_mod(UINT64_MAX, 3ULL) == 0ULL);

    /* Safe add/sub/neg (i64) */
    assert(kora_i64_add(INT64_MAX, 0) == INT64_MAX);
    assert(kora_i64_add(INT64_MIN, 0) == INT64_MIN);
    assert(kora_i64_add(INT64_MAX, INT64_MIN) == -1);
    assert(kora_i64_sub(-1, INT64_MIN) == INT64_MAX);
    assert(kora_i64_sub(INT64_MIN, 0) == INT64_MIN);
    assert(kora_i64_neg(0) == 0);
    assert(kora_i64_neg(INT64_MAX) == INT64_MIN + 1);

    /* Safe mul across all 4 sign quadrants */
    assert(kora_i64_mul(INT64_MIN, 0) == 0);
    assert(kora_i64_mul(0, INT64_MIN) == 0);
    assert(kora_i64_mul(INT64_MAX, 0) == 0);
    assert(kora_i64_mul(INT64_MIN, 1) == INT64_MIN);
    assert(kora_i64_mul(1, INT64_MIN) == INT64_MIN);
    assert(kora_i64_mul(INT64_MAX, 1) == INT64_MAX);
    assert(kora_i64_mul(INT64_MAX, -1) == -INT64_MAX);
    assert(kora_i64_mul(-1, INT64_MAX) == -INT64_MAX);
    assert(kora_i64_mul(-3074457345618258602LL, -3) == 9223372036854775806LL);
    assert(kora_i64_mul(3074457345618258602LL, 3) == 9223372036854775806LL);
    assert(kora_i64_mul(3, -3074457345618258602LL) == -9223372036854775806LL);
    assert(kora_i64_mul(-3, 3074457345618258602LL) == -9223372036854775806LL);
    assert(kora_i64_mul(2, -(1LL << 62)) == INT64_MIN);
    assert(kora_i64_mul(-(1LL << 62), 2) == INT64_MIN);

    /* String equality including empty/NULL and embedded NUL */
    kora_str empty_a = { NULL, 0 };
    kora_str empty_b = { "", 0 };
    assert(kora_str_eq(empty_a, empty_b));
    kora_str n1 = { "a\000b", 3 };
    kora_str n2 = { "a\000c", 3 };
    kora_str n3 = { "a\000b", 3 };
    assert(!kora_str_eq(n1, n2));
    assert(kora_str_eq(n1, n3));
    kora_str n4 = { "a\000b", 2 };
    assert(!kora_str_eq(n1, n4));

    puts("ok");
    return 0;
}
`
	stdout, _ := zigCompileAndRun(t, "rt_arith", map[string]string{
		"kora_rt.h": RuntimeHeader,
		"test.c":    harness,
	})
	if strings.TrimSpace(stdout) != "ok" {
		t.Fatalf("unexpected output: %q", stdout)
	}
}

func TestRTFloatToIntAndCastBoundaries(t *testing.T) {
	harness := `#include "kora_rt.h"
#include <assert.h>
#include <stdio.h>

int main(void) {
    /* Float -> Int valid boundaries */
    assert(kora_f64_to_i8(-128.0) == -128);
    assert(kora_f64_to_i8(127.0) == 127);
    assert(kora_f64_to_i8(42.9) == 42);
    assert(kora_f64_to_i8(-42.9) == -42);
    assert(kora_f64_to_i16(-32768.0) == -32768);
    assert(kora_f64_to_i16(32767.0) == 32767);
    assert(kora_f64_to_i32(-2147483648.0) == INT32_MIN);
    assert(kora_f64_to_i32(2147483647.0) == INT32_MAX);
    assert(kora_f64_to_i64(-9223372036854775808.0) == INT64_MIN);
    assert(kora_f64_to_i64(9223372036854774784.0) == 9223372036854774784LL);
    assert(kora_f64_to_i64(42.9) == 42);
    assert(kora_f64_to_i64(-42.9) == -42);
    assert(kora_f64_to_i64(0.0) == 0);
    assert(kora_f64_to_i64(-0.0) == 0);

    assert(kora_f64_to_u8(0.0) == 0);
    assert(kora_f64_to_u8(-0.0) == 0);
    assert(kora_f64_to_u8(255.0) == 255);
    assert(kora_f64_to_u8(42.9) == 42);
    assert(kora_f64_to_u16(0.0) == 0);
    assert(kora_f64_to_u16(65535.0) == 65535);
    assert(kora_f64_to_u32(0.0) == 0);
    assert(kora_f64_to_u32(4294967295.0) == UINT32_MAX);
    assert(kora_f64_to_u64(0.0) == 0ULL);
    assert(kora_f64_to_u64(18446744073709549568.0) == 18446744073709549568ULL);

    /* Int -> Int valid boundaries */
    assert(kora_i64_to_i8(-128) == -128);
    assert(kora_i64_to_i8(127) == 127);
    assert(kora_i64_to_i16(-32768) == -32768);
    assert(kora_i64_to_i16(32767) == 32767);
    assert(kora_i64_to_i32(INT32_MIN) == INT32_MIN);
    assert(kora_i64_to_i32(INT32_MAX) == INT32_MAX);
    assert(kora_i64_to_u8(0) == 0);
    assert(kora_i64_to_u8(255) == 255);
    assert(kora_i64_to_u16(65535) == 65535);
    assert(kora_i64_to_u32(UINT32_MAX) == UINT32_MAX);
    assert(kora_i64_to_u64(INT64_MAX) == (uint64_t)INT64_MAX);
    assert(kora_u64_to_i8(127ULL) == 127);
    assert(kora_u64_to_i16(32767ULL) == 32767);
    assert(kora_u64_to_i32((uint64_t)INT32_MAX) == INT32_MAX);
    assert(kora_u64_to_i64((uint64_t)INT64_MAX) == INT64_MAX);
    assert(kora_u64_to_u8(255ULL) == 255);
    assert(kora_u64_to_u16(65535ULL) == 65535);
    assert(kora_u64_to_u32(UINT32_MAX) == UINT32_MAX);

    /* Bounds checks valid cases */
    assert(kora_check_index(0, 3) == 0);
    assert(kora_check_index(2, 3) == 2);
    kora_check_slice(0, 0, 0);
    kora_check_slice(0, 3, 3);
    kora_check_slice(3, 3, 3);
    kora_check_slice(1, 2, 3);

    puts("ok");
    return 0;
}
`
	stdout, _ := zigCompileAndRun(t, "rt_f2i_bounds", map[string]string{
		"kora_rt.h": RuntimeHeader,
		"test.c":    harness,
	})
	if strings.TrimSpace(stdout) != "ok" {
		t.Fatalf("unexpected output: %q", stdout)
	}
}

func TestRTFreestandingTraps(t *testing.T) {
	harness := `#define KORA_FREESTANDING
#include "kora_rt.h"
#include <assert.h>
#include <setjmp.h>
#include <stdio.h>

static jmp_buf trap_env;
static const char *last_msg = NULL;

_Noreturn void kora_trap(const char *msg) {
    last_msg = msg;
    longjmp(trap_env, 1);
}

void kora_write_bytes(const char *ptr, size_t len) {
    (void)ptr;
    (void)len;
}

#define EXPECT_TRAP(label, expr) do { \
    last_msg = NULL; \
    if (setjmp(trap_env) == 0) { \
        volatile uint64_t _r = (uint64_t)(expr); \
        (void)_r; \
        fprintf(stderr, "EXPECTED TRAP FAILED: %s\n", label); \
        return 1; \
    } \
    assert(last_msg != NULL && last_msg[0] != '\0'); \
} while (0)

#define EXPECT_TRAP_VOID(label, stmt) do { \
    last_msg = NULL; \
    if (setjmp(trap_env) == 0) { \
        stmt; \
        fprintf(stderr, "EXPECTED TRAP FAILED: %s\n", label); \
        return 1; \
    } \
    assert(last_msg != NULL && last_msg[0] != '\0'); \
} while (0)

int main(void) {
    /* i64 traps */
    EXPECT_TRAP("i64 add overflow+", kora_i64_add(INT64_MAX, 1));
    EXPECT_TRAP("i64 add overflow-", kora_i64_add(INT64_MIN, -1));
    EXPECT_TRAP("i64 sub overflow-", kora_i64_sub(INT64_MIN, 1));
    EXPECT_TRAP("i64 sub overflow+", kora_i64_sub(INT64_MAX, -1));
    EXPECT_TRAP("i64 sub overflow min", kora_i64_sub(0, INT64_MIN));
    EXPECT_TRAP("i64 mul min*-1", kora_i64_mul(INT64_MIN, -1));
    EXPECT_TRAP("i64 mul -1*min", kora_i64_mul(-1, INT64_MIN));
    EXPECT_TRAP("i64 mul max*2", kora_i64_mul(INT64_MAX, 2));
    EXPECT_TRAP("i64 mul min*2", kora_i64_mul(INT64_MIN, 2));
    EXPECT_TRAP("i64 mul 2*min", kora_i64_mul(2, INT64_MIN));
    EXPECT_TRAP("i64 mul neg*neg", kora_i64_mul(-3074457345618258603LL, -3));
    EXPECT_TRAP("i64 mul min*min", kora_i64_mul(INT64_MIN, INT64_MIN));
    EXPECT_TRAP("i64 neg min", kora_i64_neg(INT64_MIN));
    EXPECT_TRAP("i64 div min/-1", kora_i64_div(INT64_MIN, -1));
    EXPECT_TRAP("i64 mod min/-1", kora_i64_mod(INT64_MIN, -1));
    EXPECT_TRAP("i64 div by zero", kora_i64_div(1, 0));
    EXPECT_TRAP("i64 mod by zero", kora_i64_mod(1, 0));

    /* i8/i16/i32 traps */
    EXPECT_TRAP("i8 add+", kora_i8_add(127, 1));
    EXPECT_TRAP("i8 add-", kora_i8_add(-128, -1));
    EXPECT_TRAP("i8 sub-", kora_i8_sub(-128, 1));
    EXPECT_TRAP("i8 mul+", kora_i8_mul(16, 8));
    EXPECT_TRAP("i8 neg min", kora_i8_neg(-128));
    EXPECT_TRAP("i8 div min/-1", kora_i8_div(-128, -1));
    EXPECT_TRAP("i8 mod min/-1", kora_i8_mod(-128, -1));
    EXPECT_TRAP("i8 div 0", kora_i8_div(1, 0));
    EXPECT_TRAP("i8 mod 0", kora_i8_mod(1, 0));
    EXPECT_TRAP("i16 add+", kora_i16_add(32767, 1));
    EXPECT_TRAP("i16 sub-", kora_i16_sub(-32768, 1));
    EXPECT_TRAP("i16 mul+", kora_i16_mul(256, 128));
    EXPECT_TRAP("i16 neg min", kora_i16_neg(-32768));
    EXPECT_TRAP("i16 div min/-1", kora_i16_div(-32768, -1));
    EXPECT_TRAP("i16 mod min/-1", kora_i16_mod(-32768, -1));
    EXPECT_TRAP("i16 div 0", kora_i16_div(1, 0));
    EXPECT_TRAP("i32 add+", kora_i32_add(INT32_MAX, 1));
    EXPECT_TRAP("i32 sub-", kora_i32_sub(INT32_MIN, 1));
    EXPECT_TRAP("i32 mul+", kora_i32_mul(65536, 32768));
    EXPECT_TRAP("i32 neg min", kora_i32_neg(INT32_MIN));
    EXPECT_TRAP("i32 div min/-1", kora_i32_div(INT32_MIN, -1));
    EXPECT_TRAP("i32 mod min/-1", kora_i32_mod(INT32_MIN, -1));
    EXPECT_TRAP("i32 div 0", kora_i32_div(1, 0));
    EXPECT_TRAP("i32 mod 0", kora_i32_mod(1, 0));

    /* u8/u16/u32/u64 traps */
    EXPECT_TRAP("u8 add wrap", kora_u8_add(255, 1));
    EXPECT_TRAP("u8 sub under", kora_u8_sub(0, 1));
    EXPECT_TRAP("u8 mul wrap", kora_u8_mul(16, 16));
    EXPECT_TRAP("u8 div 0", kora_u8_div(1, 0));
    EXPECT_TRAP("u8 mod 0", kora_u8_mod(1, 0));
    EXPECT_TRAP("u16 add wrap", kora_u16_add(65535, 1));
    EXPECT_TRAP("u16 sub under", kora_u16_sub(1, 2));
    EXPECT_TRAP("u16 mul wrap", kora_u16_mul(256, 256));
    EXPECT_TRAP("u16 div 0", kora_u16_div(1, 0));
    EXPECT_TRAP("u16 mod 0", kora_u16_mod(1, 0));
    EXPECT_TRAP("u32 add wrap", kora_u32_add(UINT32_MAX, 1U));
    EXPECT_TRAP("u32 sub under", kora_u32_sub(0U, 1U));
    EXPECT_TRAP("u32 mul wrap", kora_u32_mul(65536U, 65536U));
    EXPECT_TRAP("u32 div 0", kora_u32_div(1U, 0U));
    EXPECT_TRAP("u32 mod 0", kora_u32_mod(1U, 0U));
    EXPECT_TRAP("u64 add wrap", kora_u64_add(UINT64_MAX, 1ULL));
    EXPECT_TRAP("u64 sub under", kora_u64_sub(0ULL, 1ULL));
    EXPECT_TRAP("u64 mul wrap", kora_u64_mul(UINT64_MAX, 2ULL));
    EXPECT_TRAP("u64 div 0", kora_u64_div(1ULL, 0ULL));
    EXPECT_TRAP("u64 mod 0", kora_u64_mod(1ULL, 0ULL));

    /* Int -> Int traps */
    EXPECT_TRAP("i64->i8 high", kora_i64_to_i8(128));
    EXPECT_TRAP("i64->i8 low", kora_i64_to_i8(-129));
    EXPECT_TRAP("i64->i16 high", kora_i64_to_i16(32768));
    EXPECT_TRAP("i64->i16 low", kora_i64_to_i16(-32769));
    EXPECT_TRAP("i64->i32 high", kora_i64_to_i32((int64_t)INT32_MAX + 1));
    EXPECT_TRAP("i64->i32 low", kora_i64_to_i32((int64_t)INT32_MIN - 1));
    EXPECT_TRAP("i64->u8 neg", kora_i64_to_u8(-1));
    EXPECT_TRAP("i64->u8 high", kora_i64_to_u8(256));
    EXPECT_TRAP("i64->u16 neg", kora_i64_to_u16(-1));
    EXPECT_TRAP("i64->u16 high", kora_i64_to_u16(65536));
    EXPECT_TRAP("i64->u32 neg", kora_i64_to_u32(-1));
    EXPECT_TRAP("i64->u32 high", kora_i64_to_u32((int64_t)UINT32_MAX + 1));
    EXPECT_TRAP("i64->u64 neg", kora_i64_to_u64(-1));
    EXPECT_TRAP("u64->i8 high", kora_u64_to_i8(128ULL));
    EXPECT_TRAP("u64->i16 high", kora_u64_to_i16(32768ULL));
    EXPECT_TRAP("u64->i32 high", kora_u64_to_i32((uint64_t)INT32_MAX + 1ULL));
    EXPECT_TRAP("u64->i64 high", kora_u64_to_i64((uint64_t)INT64_MAX + 1ULL));
    EXPECT_TRAP("u64->u8 high", kora_u64_to_u8(256ULL));
    EXPECT_TRAP("u64->u16 high", kora_u64_to_u16(65536ULL));
    EXPECT_TRAP("u64->u32 high", kora_u64_to_u32((uint64_t)UINT32_MAX + 1ULL));

    /* Float -> Int raw bound traps */
    EXPECT_TRAP("f->u8 -0.5", kora_f64_to_u8(-0.5));
    EXPECT_TRAP("f->u8 255.9", kora_f64_to_u8(255.9));
    EXPECT_TRAP("f->u8 NaN", kora_f64_to_u8(kora_nan_f64()));
    EXPECT_TRAP("f->u8 +Inf", kora_f64_to_u8(kora_inf_f64()));
    EXPECT_TRAP("f->u16 -0.1", kora_f64_to_u16(-0.1));
    EXPECT_TRAP("f->u16 65535.5", kora_f64_to_u16(65535.5));
    EXPECT_TRAP("f->u32 -0.5", kora_f64_to_u32(-0.5));
    EXPECT_TRAP("f->u32 4294967295.5", kora_f64_to_u32(4294967295.5));
    EXPECT_TRAP("f->u64 -0.5", kora_f64_to_u64(-0.5));
    EXPECT_TRAP("f->u64 2^64", kora_f64_to_u64(18446744073709551616.0));
    EXPECT_TRAP("f->u64 NaN", kora_f64_to_u64(kora_nan_f64()));
    EXPECT_TRAP("f->u64 +Inf", kora_f64_to_u64(kora_inf_f64()));
    EXPECT_TRAP("f->i8 -128.5", kora_f64_to_i8(-128.5));
    EXPECT_TRAP("f->i8 127.5", kora_f64_to_i8(127.5));
    EXPECT_TRAP("f->i16 -32768.5", kora_f64_to_i16(-32768.5));
    EXPECT_TRAP("f->i16 32767.5", kora_f64_to_i16(32767.5));
    EXPECT_TRAP("f->i32 -2147483648.5", kora_f64_to_i32(-2147483648.5));
    EXPECT_TRAP("f->i32 2147483647.5", kora_f64_to_i32(2147483647.5));
    EXPECT_TRAP("f->i64 +2^63", kora_f64_to_i64(9223372036854775808.0));
    EXPECT_TRAP("f->i64 -2^63-2048", kora_f64_to_i64(-9223372036854775808.0 - 2048.0));
    EXPECT_TRAP("f->i64 NaN", kora_f64_to_i64(kora_nan_f64()));
    EXPECT_TRAP("f->i64 +Inf", kora_f64_to_i64(kora_inf_f64()));
    EXPECT_TRAP("f->i64 -Inf", kora_f64_to_i64(-kora_inf_f64()));

    /* Bounds traps */
    EXPECT_TRAP("idx -1", kora_check_index(-1, 3));
    EXPECT_TRAP("idx == len", kora_check_index(3, 3));
    EXPECT_TRAP("idx > len", kora_check_index(100, 3));
    EXPECT_TRAP("idx 0 on empty", kora_check_index(0, 0));
    EXPECT_TRAP_VOID("slice start < 0", kora_check_slice(-1, 2, 3));
    EXPECT_TRAP_VOID("slice end < start", kora_check_slice(2, 1, 3));
    EXPECT_TRAP_VOID("slice end > len", kora_check_slice(0, 4, 3));
    EXPECT_TRAP_VOID("slice start > len", kora_check_slice(4, 4, 3));

    puts("ok");
    return 0;
}
`
	stdout, _ := zigCompileAndRun(t, "rt_traps", map[string]string{
		"kora_rt.h": RuntimeHeader,
		"test.c":    harness,
	})
	if strings.TrimSpace(stdout) != "ok" {
		t.Fatalf("unexpected output: %q", stdout)
	}
}

func TestRTPrintAllWidths(t *testing.T) {
	mod := &ir.Module{
		Funcs: []*ir.Function{
			{
				Name: "main",
				Locals: []ir.Local{
					{ID: 1, Type: types.TypeI8},
					{ID: 2, Type: types.TypeI16},
					{ID: 3, Type: types.TypeI32},
					{ID: 4, Type: types.TypeI64},
					{ID: 5, Type: types.TypeU8},
					{ID: 6, Type: types.TypeU16},
					{ID: 7, Type: types.TypeU32},
					{ID: 8, Type: types.TypeU64},
					{ID: 9, Type: types.TypeF32},
					{ID: 10, Type: types.TypeF64},
				},
				Return: types.TypeVoid,
				Body: &ir.Block{
					Stmts: []ir.Stmt{
						&ir.AssignStmt{Target: 1, Value: ir.Value{Op: ir.OpConstInt, Type: types.TypeI8, IntVal: -128}},
						&ir.AssignStmt{Target: 2, Value: ir.Value{Op: ir.OpConstInt, Type: types.TypeI16, IntVal: -32768}},
						&ir.AssignStmt{Target: 3, Value: ir.Value{Op: ir.OpConstInt, Type: types.TypeI32, IntVal: math.MinInt32}},
						&ir.AssignStmt{Target: 4, Value: ir.Value{Op: ir.OpConstInt, Type: types.TypeI64, IntVal: math.MinInt64}},
						&ir.AssignStmt{Target: 5, Value: ir.Value{Op: ir.OpConstInt, Type: types.TypeU8, UintVal: 255}},
						&ir.AssignStmt{Target: 6, Value: ir.Value{Op: ir.OpConstInt, Type: types.TypeU16, UintVal: 65535}},
						&ir.AssignStmt{Target: 7, Value: ir.Value{Op: ir.OpConstInt, Type: types.TypeU32, UintVal: math.MaxUint32}},
						&ir.AssignStmt{Target: 8, Value: ir.Value{Op: ir.OpConstInt, Type: types.TypeU64, UintVal: math.MaxUint64}},
						&ir.AssignStmt{Target: 9, Value: ir.Value{Op: ir.OpConstFloat, Type: types.TypeF32, FloatVal: float64(float32(0.4))}},
						&ir.AssignStmt{Target: 10, Value: ir.Value{Op: ir.OpConstFloat, Type: types.TypeF64, FloatVal: 0.4}},
						&ir.CallStmt{Value: ir.Value{Op: ir.OpPrintln, Type: types.TypeVoid, Args: []ir.TempID{1}}},
						&ir.CallStmt{Value: ir.Value{Op: ir.OpPrintln, Type: types.TypeVoid, Args: []ir.TempID{2}}},
						&ir.CallStmt{Value: ir.Value{Op: ir.OpPrintln, Type: types.TypeVoid, Args: []ir.TempID{3}}},
						&ir.CallStmt{Value: ir.Value{Op: ir.OpPrintln, Type: types.TypeVoid, Args: []ir.TempID{4}}},
						&ir.CallStmt{Value: ir.Value{Op: ir.OpPrintln, Type: types.TypeVoid, Args: []ir.TempID{5}}},
						&ir.CallStmt{Value: ir.Value{Op: ir.OpPrintln, Type: types.TypeVoid, Args: []ir.TempID{6}}},
						&ir.CallStmt{Value: ir.Value{Op: ir.OpPrintln, Type: types.TypeVoid, Args: []ir.TempID{7}}},
						&ir.CallStmt{Value: ir.Value{Op: ir.OpPrintln, Type: types.TypeVoid, Args: []ir.TempID{8}}},
						&ir.CallStmt{Value: ir.Value{Op: ir.OpPrintln, Type: types.TypeVoid, Args: []ir.TempID{9}}},
						&ir.CallStmt{Value: ir.Value{Op: ir.OpPrintln, Type: types.TypeVoid, Args: []ir.TempID{10}}},
					},
				},
			},
		},
	}

	src := Emit(mod, "widths.kora")
	stdout, _ := zigCompileAndRun(t, "print_widths", map[string]string{"out.c": src})
	if runtime.GOOS == "windows" {
		stdout = strings.ReplaceAll(stdout, "\r\n", "\n")
	}
	want := "-128\n-32768\n-2147483648\n-9223372036854775808\n255\n65535\n4294967295\n18446744073709551615\n0.4\n0.4\n"
	if stdout != want {
		t.Fatalf("unexpected stdout:\ngot:  %q\nwant: %q", stdout, want)
	}
}

func TestCodegenV02TypesAndOps(t *testing.T) {
	reg := types.NewRegistry()
	motorT := types.NewStruct("MotorCmd")
	arrMotorsT := types.NewArray(motorT, 2)
	sliceMotorsT := types.NewSlice(motorT)
	robotT := types.NewStruct("Robot")
	modeT := types.NewEnum("Mode")
	sensorT := types.NewEnum("SensorState")
	resT := types.NewResult(motorT, types.TypeI32)

	// Intentionally define Robot BEFORE MotorCmd to verify topological ordering.
	reg.DefineStruct(&types.StructDef{
		Name: "Robot",
		Fields: []types.StructField{
			{Name: "motors", Type: arrMotorsT},
			{Name: "mode", Type: modeT},
		},
	})
	reg.DefineStruct(&types.StructDef{
		Name: "MotorCmd",
		Fields: []types.StructField{
			{Name: "torque", Type: types.TypeF32},
			{Name: "enabled", Type: types.TypeBool},
		},
	})
	reg.DefineEnum(&types.EnumDef{
		Name: "Mode",
		Variants: []types.EnumVariant{
			{Name: "Idle", Tag: 0},
			{Name: "Run", Tag: 1},
		},
	})
	reg.DefineEnum(&types.EnumDef{
		Name: "SensorState",
		Variants: []types.EnumVariant{
			{Name: "Off", Tag: 0},
			{Name: "Reading", Tag: 1, Payload: types.TypeF32},
			{Name: "Fault", Tag: 2, Payload: types.TypeI32},
		},
	})

	mod := &ir.Module{
		Registry: reg,
		Funcs: []*ir.Function{
			{
				Name: "bump_first",
				Params: []ir.Param{
					{ID: 1, Name: "xs", Type: sliceMotorsT, Mode: ir.PassMut},
				},
				Locals: []ir.Local{
					{ID: 2, Type: types.TypeI64},
					{ID: 3, Type: types.TypeF32},
					{ID: 4, Type: types.TypeBool},
					{ID: 5, Type: motorT},
				},
				Return: types.TypeVoid,
				Body: &ir.Block{
					Stmts: []ir.Stmt{
						&ir.AssignStmt{Target: 2, Value: ir.Value{Op: ir.OpConstInt, Type: types.TypeI64, IntVal: 0}},
						&ir.AssignStmt{Target: 3, Value: ir.Value{Op: ir.OpConstFloat, Type: types.TypeF32, FloatVal: 9.5}},
						&ir.AssignStmt{Target: 4, Value: ir.Value{Op: ir.OpConstBool, Type: types.TypeBool, BoolVal: true}},
						&ir.AssignStmt{Target: 5, Value: ir.Value{Op: ir.OpStructLit, Type: motorT, FieldNames: []string{"enabled", "torque"}, Args: []ir.TempID{4, 3}}},
						&ir.AssignPlaceStmt{
							Target: ir.Place{
								Root:  1,
								Steps: []ir.PlaceStep{{Kind: ir.StepIndex, Index: 2}},
							},
							Value: 5,
						},
					},
				},
			},
			{
				Name: "main",
				Locals: []ir.Local{
					{ID: 1, Type: types.TypeF32},
					{ID: 2, Type: types.TypeBool},
					{ID: 3, Type: motorT},
					{ID: 4, Type: arrMotorsT},
					{ID: 5, Type: modeT},
					{ID: 6, Type: modeT},
					{ID: 7, Type: types.TypeBool},
					{ID: 8, Type: robotT, Mutable: true},
					{ID: 9, Type: types.TypeI64},
					{ID: 10, Type: types.TypeI64},
					{ID: 11, Type: sliceMotorsT},
					{ID: 12, Type: sliceMotorsT},
					{ID: 13, Type: types.TypeI64},
					{ID: 14, Type: motorT},
					{ID: 15, Type: types.TypeF32},
					{ID: 16, Type: sensorT},
					{ID: 17, Type: types.TypeI32},
					{ID: 18, Type: types.TypeF32},
					{ID: 19, Type: resT},
					{ID: 20, Type: types.TypeI32},
					{ID: 21, Type: motorT},
					{ID: 22, Type: types.TypeF32},
					{ID: 23, Type: types.TypeI64},
					{ID: 24, Type: arrMotorsT},
					{ID: 25, Type: types.TypeF32},
					{ID: 26, Type: types.TypeI64},
					{ID: 27, Type: types.TypeF32},
					{ID: 28, Type: resT},
					{ID: 29, Type: types.TypeI32},
				},
				Return: types.TypeVoid,
				Body: &ir.Block{
					Stmts: []ir.Stmt{
						// MotorCmd { torque: 1.5, enabled: false }
						&ir.AssignStmt{Target: 1, Value: ir.Value{Op: ir.OpConstFloat, Type: types.TypeF32, FloatVal: 1.5}},
						&ir.AssignStmt{Target: 2, Value: ir.Value{Op: ir.OpConstBool, Type: types.TypeBool, BoolVal: false}},
						&ir.AssignStmt{Target: 3, Value: ir.Value{Op: ir.OpStructLit, Type: motorT, FieldNames: []string{"torque", "enabled"}, Args: []ir.TempID{1, 2}}},
						// [m; 2]
						&ir.AssignStmt{Target: 4, Value: ir.Value{Op: ir.OpArrayRepeat, Type: arrMotorsT, Left: 3, IntVal: 2}},
						// Mode unit enum equality
						&ir.AssignStmt{Target: 5, Value: ir.Value{Op: ir.OpEnumLit, Type: modeT, Tag: 1, HasPayload: false}},
						&ir.AssignStmt{Target: 6, Value: ir.Value{Op: ir.OpEnumLit, Type: modeT, Tag: 1, HasPayload: false}},
						&ir.AssignStmt{Target: 7, Value: ir.Value{Op: ir.OpEq, Type: types.TypeBool, Left: 5, Right: 6}},
						&ir.CallStmt{Value: ir.Value{Op: ir.OpPrintln, Type: types.TypeVoid, Args: []ir.TempID{7}}},
						// Robot struct
						&ir.AssignStmt{Target: 8, Value: ir.Value{Op: ir.OpStructLit, Type: robotT, FieldNames: []string{"motors", "mode"}, Args: []ir.TempID{4, 5}}},
						// OpSliceFromArr directly referencing robot.motors[1..2] (no copy!)
						&ir.AssignStmt{Target: 9, Value: ir.Value{Op: ir.OpConstInt, Type: types.TypeI64, IntVal: 1}},
						&ir.AssignStmt{Target: 10, Value: ir.Value{Op: ir.OpConstInt, Type: types.TypeI64, IntVal: 2}},
						&ir.AssignStmt{
							Target: 11,
							Value: ir.Value{
								Op:        ir.OpSliceFromArr,
								Type:      sliceMotorsT,
								HasBounds: true,
								Args:      []ir.TempID{9, 10},
								HasPlace:  true,
								SrcPlace:  ir.Place{Root: 8, Steps: []ir.PlaceStep{{Kind: ir.StepField, Field: "motors"}}},
							},
						},
						// Sub-slice s[0..1]
						&ir.AssignStmt{Target: 26, Value: ir.Value{Op: ir.OpConstInt, Type: types.TypeI64, IntVal: 0}},
						&ir.AssignStmt{
							Target: 12,
							Value: ir.Value{
								Op:        ir.OpSliceFromSlice,
								Type:      sliceMotorsT,
								Left:      11,
								HasBounds: true,
								Args:      []ir.TempID{26, 9},
							},
						},
						// Print len of sub-slice
						&ir.AssignStmt{Target: 13, Value: ir.Value{Op: ir.OpLen, Type: types.TypeI64, Left: 12}},
						&ir.CallStmt{Value: ir.Value{Op: ir.OpPrintln, Type: types.TypeVoid, Args: []ir.TempID{13}}},
						// Mutate through sub-slice -> must update robot.motors[1]!
						&ir.CallStmt{Value: ir.Value{Op: ir.OpCall, Type: types.TypeVoid, Callee: "bump_first", Args: []ir.TempID{12}}},
						// Read robot.motors[1].torque via OpFieldGet + OpIndexGet
						&ir.AssignStmt{Target: 24, Value: ir.Value{Op: ir.OpFieldGet, Type: arrMotorsT, Left: 8, FieldName: "motors"}},
						&ir.AssignStmt{Target: 14, Value: ir.Value{Op: ir.OpIndexGet, Type: motorT, Left: 24, Right: 9}},
						&ir.AssignStmt{Target: 15, Value: ir.Value{Op: ir.OpFieldGet, Type: types.TypeF32, Left: 14, FieldName: "torque"}},
						&ir.CallStmt{Value: ir.Value{Op: ir.OpPrintln, Type: types.TypeVoid, Args: []ir.TempID{15}}},
						// Mutate robot.motors[0].torque directly via AssignPlaceStmt
						&ir.AssignStmt{Target: 25, Value: ir.Value{Op: ir.OpConstFloat, Type: types.TypeF32, FloatVal: 3.25}},
						&ir.AssignPlaceStmt{
							Target: ir.Place{
								Root: 8,
								Steps: []ir.PlaceStep{
									{Kind: ir.StepField, Field: "motors"},
									{Kind: ir.StepIndex, Index: 26},
									{Kind: ir.StepField, Field: "torque"},
								},
							},
							Value: 25,
						},
						&ir.AssignStmt{Target: 24, Value: ir.Value{Op: ir.OpFieldGet, Type: arrMotorsT, Left: 8, FieldName: "motors"}},
						&ir.AssignStmt{Target: 14, Value: ir.Value{Op: ir.OpIndexGet, Type: motorT, Left: 24, Right: 26}},
						&ir.AssignStmt{Target: 27, Value: ir.Value{Op: ir.OpFieldGet, Type: types.TypeF32, Left: 14, FieldName: "torque"}},
						&ir.CallStmt{Value: ir.Value{Op: ir.OpPrintln, Type: types.TypeVoid, Args: []ir.TempID{27}}},
						// Array len
						&ir.AssignStmt{Target: 23, Value: ir.Value{Op: ir.OpLen, Type: types.TypeI64, Left: 24}},
						&ir.CallStmt{Value: ir.Value{Op: ir.OpPrintln, Type: types.TypeVoid, Args: []ir.TempID{23}}},
						// Payload enum tag + payload
						&ir.AssignStmt{Target: 16, Value: ir.Value{Op: ir.OpEnumLit, Type: sensorT, Tag: 1, HasPayload: true, Left: 1}},
						&ir.AssignStmt{Target: 17, Value: ir.Value{Op: ir.OpTag, Type: types.TypeI32, Left: 16}},
						&ir.AssignStmt{Target: 18, Value: ir.Value{Op: ir.OpPayload, Type: types.TypeF32, Left: 16, Tag: 1}},
						&ir.CallStmt{Value: ir.Value{Op: ir.OpPrintln, Type: types.TypeVoid, Args: []ir.TempID{17}}},
						&ir.CallStmt{Value: ir.Value{Op: ir.OpPrintln, Type: types.TypeVoid, Args: []ir.TempID{18}}},
						// Result Ok & Err
						&ir.AssignStmt{Target: 19, Value: ir.Value{Op: ir.OpResultOk, Type: resT, Left: 3}},
						&ir.AssignStmt{Target: 20, Value: ir.Value{Op: ir.OpTag, Type: types.TypeI32, Left: 19}},
						&ir.AssignStmt{Target: 21, Value: ir.Value{Op: ir.OpPayload, Type: motorT, Left: 19, Tag: 0}},
						&ir.AssignStmt{Target: 22, Value: ir.Value{Op: ir.OpFieldGet, Type: types.TypeF32, Left: 21, FieldName: "torque"}},
						&ir.CallStmt{Value: ir.Value{Op: ir.OpPrintln, Type: types.TypeVoid, Args: []ir.TempID{20}}},
						&ir.CallStmt{Value: ir.Value{Op: ir.OpPrintln, Type: types.TypeVoid, Args: []ir.TempID{22}}},
						&ir.AssignStmt{Target: 28, Value: ir.Value{Op: ir.OpResultErr, Type: resT, Left: 20}},
						&ir.AssignStmt{Target: 29, Value: ir.Value{Op: ir.OpTag, Type: types.TypeI32, Left: 28}},
						&ir.CallStmt{Value: ir.Value{Op: ir.OpPrintln, Type: types.TypeVoid, Args: []ir.TempID{29}}},
					},
				},
			},
		},
	}

	src := Emit(mod, "v02.kora")

	// Unit-only enum must NOT emit a union!
	wantUnitEnum := "typedef struct { int32_t tag; } kora_enum_Mode;"
	if !strings.Contains(src, wantUnitEnum) {
		t.Fatalf("expected unit-only enum without union (%s), got:\n%s", wantUnitEnum, src)
	}
	// Topological order: MotorCmd must appear before arr_2_struct_MotorCmd, which must appear before Robot.
	idxMotor := strings.Index(src, "} kora_struct_MotorCmd;")
	idxArr := strings.Index(src, "} kora_arr_2_struct_MotorCmd;")
	idxRobot := strings.Index(src, "} kora_struct_Robot;")
	if idxMotor < 0 || idxArr < 0 || idxRobot < 0 || !(idxMotor < idxArr && idxArr < idxRobot) {
		t.Fatalf("expected topological order MotorCmd (%d) < arr (%d) < Robot (%d)", idxMotor, idxArr, idxRobot)
	}
	// Direct SrcPlace address taken without copying the array.
	if !strings.Contains(src, "kora_arr_2_struct_MotorCmd *kora_sp = &kora_v8.f_motors;") {
		t.Fatalf("expected direct SrcPlace pointer for OpSliceFromArr, got:\n%s", src)
	}
	// Result struct emitted cleanly.
	if !strings.Contains(src, "kora_result_") {
		t.Fatalf("expected kora_result_ typedef in emitted C")
	}

	stdout, _ := zigCompileAndRun(t, "v02_ops", map[string]string{"out.c": src})
	if runtime.GOOS == "windows" {
		stdout = strings.ReplaceAll(stdout, "\r\n", "\n")
	}
	want := "true\n1\n9.5\n3.25\n2\n1\n1.5\n0\n1.5\n1\n"
	if stdout != want {
		t.Fatalf("unexpected stdout:\ngot:  %q\nwant: %q", stdout, want)
	}

	// Verify freestanding compilation passes with zero warnings for non-printing v0.2 code.
	fsMod := &ir.Module{
		Registry: reg,
		Funcs: []*ir.Function{
			mod.Funcs[0], // bump_first (slice mutation, struct lit, AssignPlaceStmt)
			{
				Name: "main",
				Locals: []ir.Local{
					{ID: 1, Type: types.TypeF32},
					{ID: 2, Type: types.TypeBool},
					{ID: 3, Type: motorT},
					{ID: 4, Type: arrMotorsT},
					{ID: 5, Type: modeT},
					{ID: 6, Type: robotT, Mutable: true},
					{ID: 7, Type: sliceMotorsT},
					{ID: 8, Type: sensorT},
					{ID: 9, Type: types.TypeI32},
					{ID: 10, Type: resT},
					{ID: 11, Type: motorT},
				},
				Return: types.TypeVoid,
				Body: &ir.Block{
					Stmts: []ir.Stmt{
						&ir.AssignStmt{Target: 1, Value: ir.Value{Op: ir.OpConstFloat, Type: types.TypeF32, FloatVal: 1.5}},
						&ir.AssignStmt{Target: 2, Value: ir.Value{Op: ir.OpConstBool, Type: types.TypeBool, BoolVal: true}},
						&ir.AssignStmt{Target: 3, Value: ir.Value{Op: ir.OpStructLit, Type: motorT, FieldNames: []string{"torque", "enabled"}, Args: []ir.TempID{1, 2}}},
						&ir.AssignStmt{Target: 4, Value: ir.Value{Op: ir.OpArrayRepeat, Type: arrMotorsT, Left: 3, IntVal: 2}},
						&ir.AssignStmt{Target: 5, Value: ir.Value{Op: ir.OpEnumLit, Type: modeT, Tag: 0, HasPayload: false}},
						&ir.AssignStmt{Target: 6, Value: ir.Value{Op: ir.OpStructLit, Type: robotT, FieldNames: []string{"motors", "mode"}, Args: []ir.TempID{4, 5}}},
						&ir.AssignStmt{Target: 7, Value: ir.Value{Op: ir.OpSliceFromArr, Type: sliceMotorsT, HasPlace: true, SrcPlace: ir.Place{Root: 6, Steps: []ir.PlaceStep{{Kind: ir.StepField, Field: "motors"}}}}},
						&ir.CallStmt{Value: ir.Value{Op: ir.OpCall, Type: types.TypeVoid, Callee: "bump_first", Args: []ir.TempID{7}}},
						&ir.AssignStmt{Target: 8, Value: ir.Value{Op: ir.OpEnumLit, Type: sensorT, Tag: 1, HasPayload: true, Left: 1}},
						&ir.AssignStmt{Target: 9, Value: ir.Value{Op: ir.OpTag, Type: types.TypeI32, Left: 8}},
						&ir.AssignStmt{Target: 10, Value: ir.Value{Op: ir.OpResultOk, Type: resT, Left: 3}},
						&ir.AssignStmt{Target: 11, Value: ir.Value{Op: ir.OpPayload, Type: motorT, Left: 10, Tag: 0}},
					},
				},
			},
		},
	}
	fsSrc := Emit(fsMod, "v02_fs.kora")
	dir := t.TempDir()
	cPath := filepath.Join(dir, "out.c")
	oPath := filepath.Join(dir, "out.o")
	if err := os.WriteFile(cPath, []byte(fsSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(zigBin, "cc", "-std=c11", "-Wall", "-Wextra", "-Werror", "-DKORA_FREESTANDING", "-c", cPath, "-o", oPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("freestanding compile failed (%v):\n%s", err, string(out))
	}
}

func TestCodegenV02BoundsTraps(t *testing.T) {
	arrT := types.NewArray(types.TypeI64, 3)
	sliceT := types.NewSlice(types.TypeI64)

	idxMod := &ir.Module{
		Funcs: []*ir.Function{
			{
				Name: "main",
				Locals: []ir.Local{
					{ID: 1, Type: types.TypeI64},
					{ID: 2, Type: arrT},
					{ID: 3, Type: types.TypeI64},
					{ID: 4, Type: types.TypeI64},
				},
				Return: types.TypeVoid,
				Body: &ir.Block{
					Stmts: []ir.Stmt{
						&ir.AssignStmt{Target: 1, Value: ir.Value{Op: ir.OpConstInt, Type: types.TypeI64, IntVal: 7}},
						&ir.AssignStmt{Target: 2, Value: ir.Value{Op: ir.OpArrayRepeat, Type: arrT, Left: 1, IntVal: 3}},
						&ir.AssignStmt{Target: 3, Value: ir.Value{Op: ir.OpConstInt, Type: types.TypeI64, IntVal: 3}},
						&ir.AssignStmt{Target: 4, Value: ir.Value{Op: ir.OpIndexGet, Type: types.TypeI64, Left: 2, Right: 3}},
					},
				},
			},
		},
	}
	zigCompileAndExpectExit(t, "idx_trap", Emit(idxMod, "idx.kora"), 1, "index out of bounds")

	sliceMod := &ir.Module{
		Funcs: []*ir.Function{
			{
				Name: "main",
				Locals: []ir.Local{
					{ID: 1, Type: types.TypeI64},
					{ID: 2, Type: arrT},
					{ID: 3, Type: types.TypeI64},
					{ID: 4, Type: types.TypeI64},
					{ID: 5, Type: sliceT},
				},
				Return: types.TypeVoid,
				Body: &ir.Block{
					Stmts: []ir.Stmt{
						&ir.AssignStmt{Target: 1, Value: ir.Value{Op: ir.OpConstInt, Type: types.TypeI64, IntVal: 7}},
						&ir.AssignStmt{Target: 2, Value: ir.Value{Op: ir.OpArrayRepeat, Type: arrT, Left: 1, IntVal: 3}},
						&ir.AssignStmt{Target: 3, Value: ir.Value{Op: ir.OpConstInt, Type: types.TypeI64, IntVal: 2}},
						&ir.AssignStmt{Target: 4, Value: ir.Value{Op: ir.OpConstInt, Type: types.TypeI64, IntVal: 4}},
						&ir.AssignStmt{
							Target: 5,
							Value: ir.Value{
								Op:        ir.OpSliceFromArr,
								Type:      sliceT,
								HasBounds: true,
								Args:      []ir.TempID{3, 4},
								HasPlace:  true,
								SrcPlace:  ir.Place{Root: 2},
							},
						},
					},
				},
			},
		},
	}
	zigCompileAndExpectExit(t, "slice_trap", Emit(sliceMod, "slice.kora"), 1, "slice bounds out of range")
}

func compileKoraToC(t *testing.T, name, src string) (*ir.Module, string) {
	t.Helper()
	var diags diag.Bag
	prog := parser.Parse(name, src, &diags)
	info := checker.Check(prog, &diags)
	if diags.HasErrors() {
		t.Fatalf("Kora frontend failed for %s:\n%s", name, diags.FormatHuman(src))
	}
	mod := ir.Lower(prog, info)
	return mod, Emit(mod, name)
}

func TestV03V02ProgramHasNoUseAlloc(t *testing.T) {
	p := filepath.Join("..", "..", "..", "testdata", "v02_freestanding.kora")
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	mod, cSrc := compileKoraToC(t, p, string(data))
	if mod.UsesAlloc {
		t.Fatalf("expected v02_freestanding.kora to have UsesAlloc == false")
	}
	if strings.Contains(cSrc, "#define KORA_USE_ALLOC") {
		t.Fatalf("v02_freestanding.kora must not emit #define KORA_USE_ALLOC")
	}
	// Verify freestanding link succeeds with ZERO allocator hooks (only kora_trap + kora_write_bytes).
	// Because KORA_FREESTANDING omits the generated hosted int main(void), cSrc embeds directly.
	fsHarness := `#define KORA_FREESTANDING 1
#include <stdlib.h>
` + cSrc + `
_Noreturn void kora_trap(const char *msg) { (void)msg; exit(1); }
void kora_write_bytes(const char *ptr, size_t len) { (void)ptr; (void)len; }
int main(void) {
    kora_fn_main();
    return 0;
}
`
	zigCompileAndRun(t, "v02_fs_no_alloc", map[string]string{"out.c": fsHarness})
}

func TestV03ArenaOOMAndSizeOverflowTraps(t *testing.T) {
	harness := `#define KORA_FREESTANDING 1
#define KORA_USE_ALLOC 1
#include "kora_rt.h"
#include <assert.h>
#include <setjmp.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

static jmp_buf trap_env;
static const char *last_msg = NULL;
static size_t g_alloc_count = 0;
static size_t g_free_count = 0;

_Noreturn void kora_trap(const char *msg) {
    last_msg = msg;
    longjmp(trap_env, 1);
}

void kora_write_bytes(const char *ptr, size_t len) {
    (void)ptr;
    (void)len;
}

void *kora_alloc(size_t size) {
    if (size == 0) {
        return NULL;
    }
    void *p = malloc(size);
    assert(p != NULL);
    g_alloc_count++;
    return p;
}

void *kora_realloc(void *ptr, size_t size) {
    if (ptr == NULL) {
        return kora_alloc(size);
    }
    if (size == 0) {
        kora_free(ptr);
        return NULL;
    }
    void *p = realloc(ptr, size);
    assert(p != NULL);
    return p;
}

void kora_free(void *ptr) {
    if (ptr != NULL) {
        g_free_count++;
        free(ptr);
    }
}

#define EXPECT_TRAP(label, stmt, want) do { \
    last_msg = NULL; \
    if (setjmp(trap_env) == 0) { \
        stmt; \
        fprintf(stderr, "EXPECTED TRAP FAILED: %s\n", label); \
        return 1; \
    } \
    assert(last_msg != NULL && strstr(last_msg, want) != NULL); \
} while (0)

int main(void) {
    /* Negative arena capacity traps. */
    EXPECT_TRAP("arena neg cap", {
        kora_arena a = kora_arena_new(-1);
        (void)a;
    }, "negative");

    /* Zero-capacity arena: zero alloc, OOM on any non-zero bump, safe drop. */
    kora_arena empty_arena = kora_arena_new(0);
    assert(g_alloc_count == 0);
    assert(kora_arena_used(&empty_arena) == 0);
    assert(kora_arena_cap(&empty_arena) == 0);
    EXPECT_TRAP("empty arena bump", {
        void *p = kora_arena_alloc_bytes(&empty_arena, 1);
        (void)p;
    }, "arena out of memory");
    kora_drop_Arena(&empty_arena);
    kora_drop_Arena(&empty_arena); /* double drop is safe no-op */
    assert(g_alloc_count == 0 && g_free_count == 0);

    /* Non-empty arena alignment and OOM trap. */
    kora_arena a = kora_arena_new(64);
    assert(kora_arena_cap(&a) == 64);
    void *p1 = kora_arena_alloc_bytes(&a, 1);
    assert(p1 != NULL);
    assert(kora_arena_used(&a) == 1);
    void *p2 = kora_arena_alloc_bytes(&a, 1);
    assert(p2 != NULL);
    assert(((uintptr_t)p2 % _Alignof(max_align_t)) == 0);
    assert(kora_arena_alloc_bytes(&a, 0) == NULL);
    EXPECT_TRAP("arena OOM", {
        void *p3 = kora_arena_alloc_bytes(&a, 64);
        (void)p3;
    }, "arena out of memory");
    kora_arena_reset(&a);
    assert(kora_arena_used(&a) == 0);
    kora_drop_Arena(&a);
    kora_drop_Arena(&a);

    /* Checked size multiply overflow. */
    assert(kora_checked_mul_size(0, SIZE_MAX) == 0);
    assert(kora_checked_mul_size(SIZE_MAX, 0) == 0);
    assert(kora_checked_mul_size(4, 8) == 32);
    EXPECT_TRAP("size mul overflow", {
        volatile size_t x = kora_checked_mul_size(SIZE_MAX / 2 + 1, 2);
        (void)x;
    }, "overflow");

    /* kora_string safety: clear on NULL, zero-alloc empty, embedded NUL, overflow, double-drop. */
    size_t before_alloc = g_alloc_count;
    kora_string s_empty = kora_string_new(NULL);
    kora_string_clear(&s_empty);
    assert(s_empty.data == NULL && s_empty.len == 0);
    kora_string s_empty2 = kora_string_from_str((kora_str){ "", 0 }, NULL);
    assert(s_empty2.data == NULL && s_empty2.len == 0);
    assert(g_alloc_count == before_alloc);
    kora_string_push_str(&s_empty, (kora_str){ "", 0 });
    assert(g_alloc_count == before_alloc);
    assert(kora_string_eq(s_empty, s_empty2));
    kora_str v = kora_string_view(&s_empty);
    assert(v.data != NULL && v.len == 0);

    kora_string s1 = kora_string_from_str((kora_str){ "a\000b", 3 }, NULL);
    kora_string s2 = kora_string_from_str((kora_str){ "a\000c", 3 }, NULL);
    kora_string s3 = kora_string_from_str((kora_str){ "a\000b", 3 }, NULL);
    assert(s1.len == 3 && s1.data[3] == '\0');
    assert(!kora_string_eq(s1, s2));
    assert(kora_string_eq(s1, s3));
    kora_string_clear(&s1);
    assert(s1.len == 0 && s1.data[0] == '\0');
    EXPECT_TRAP("string reserve SIZE_MAX", {
        kora_string_reserve(&s1, SIZE_MAX);
    }, "overflow");
    kora_drop_String(&s1);
    kora_drop_String(&s1);
    kora_drop_String(&s2);
    kora_drop_String(&s3);
    kora_drop_String(&s_empty);
    kora_drop_String(&s_empty2);

    assert(g_alloc_count == g_free_count);
    puts("ok");
    return 0;
}
`
	stdout, _ := zigCompileAndRun(t, "v03_oom_traps", map[string]string{
		"kora_rt.h": RuntimeHeader,
		"test.c":    harness,
	})
	if strings.TrimSpace(stdout) != "ok" {
		t.Fatalf("unexpected output: %q", stdout)
	}
}

func TestV03LeakFreeFreestandingHarness(t *testing.T) {
	koraSrc := `struct Node {
    label: String
    kids: List<Node>
}

enum Msg {
    Empty
    Text(String)
}

fn read_str_len(s: String) -> int {
    return s.len
}

fn append_bang(mut s: String) {
    push_str(s, "!")
}

fn take_and_transform(take s: String) -> String {
    let mut out = s
    push_str(out, "_tx")
    return out
}

fn make_from_ref(s: String) -> String {
    let mut out = to_string("ref:")
    push_str(out, s)
    return out
}

fn consume_str(take s: String) -> int {
    return s.len
}

fn make_node(label: str) -> Node {
    let kids = List<Node>()
    return Node { label: to_string(label), kids: kids }
}

fn add_child(mut parent: Node, take child: Node) {
    push(parent.kids, child)
}

fn count_nodes(n: Node) -> int {
    let mut total = 1
    let mut i = 0
    while i < n.kids.len {
        total = total + count_nodes(n.kids[i])
        i = i + 1
    }
    return total
}

fn may_fail(flag: bool) -> Result<String, str> {
    let mut tmp = to_string("temp_ok")
    if flag {
        return Err("boom")
    }
    push_str(tmp, "!")
    return Ok(tmp)
}

fn caller_try(flag: bool) -> Result<String, str> {
    let mut guard = to_string("guard")
    let val = may_fail(flag)?
    push_str(guard, ":")
    push_str(guard, val)
    return Ok(guard)
}

fn fail_list(flag: bool) -> Result<List<String>, str> {
    let mut xs = List<String>()
    push(xs, to_string("one"))
    push(xs, to_string("two"))
    if flag {
        return Err("list_err")
    }
    return Ok(xs)
}

fn caller_try_list(flag: bool) -> Result<int, str> {
    let kept = to_string("kept")
    let xs = fail_list(flag)?
    let n = xs.len + kept.len
    return Ok(n)
}

fn test_list_and_slices() -> int {
    let mut empty = List<String>()
    let es: []String = empty[..]
    let mut acc = es.len

    let mut xs = List<String>()
    push(xs, to_string("a"))
    push(xs, to_string("b"))
    push(xs, to_string("c"))
    push(xs, to_string("d"))
    push_str(xs[1], "!")
    xs[0] = to_string("replaced")
    {
        let sub: []String = xs[1..3]
        acc = acc + sub.len
    }

    let popped = pop(xs)
    match popped {
        Ok(s) => {
            acc = acc + s.len
        }
        Err(_e) => {
            acc = acc + 100
        }
    }

    // Discarded owning pop temporary
    pop(xs)

    clear(xs)
    let after_clear = pop(xs)
    match after_clear {
        Ok(_s) => {
            acc = acc + 1000
        }
        Err(_e) => {
            acc = acc + 1
        }
    }
    return acc
}

fn test_nested_lists() -> int {
    let mut grid = List<List<int>>()
    let mut i = 0
    while i < 3 {
        let mut row = List<int>()
        push(row, i)
        push(row, i + 10)
        push(grid, row)
        i = i + 1
    }
    push(grid[1], 99)
    let mut sum = 0
    let mut r = 0
    while r < grid.len {
        let mut c = 0
        while c < grid[r].len {
            sum = sum + grid[r][c]
            c = c + 1
        }
        r = r + 1
    }
    clear(grid)
    return sum
}

fn test_loops_and_exits() -> int {
    let mut total = 0
    let mut i = 0
    while i < 10 {
        let mut s = to_string("iter")
        push_str(s, "_item")
        i = i + 1
        if i == 2 {
            continue
        }
        if i == 5 {
            total = total + s.len
            break
        }
        total = total + read_str_len(s)
    }
    return total
}

fn test_conditional_move(flag: bool) -> int {
    let s = to_string("cond_val")
    if flag {
        return consume_str(s)
    }
    return read_str_len(s)
}

fn test_arenas() -> int {
    let mut outer_list = List<String>()
    push(outer_list, to_string("outer"))
    let outer_extra = to_string("outer_2")
    let mut outer_str = to_string("heap")
    let mut outer_ints = List<int>()
    push(outer_ints, 1)

    let mut a = Arena(4096)
    let mut b = Arena(2048)
    let mut res = 0

    arena a {
        let mut al = List<String>()
        push(al, to_string("in_a_1"))
        push(al, to_string("in_a_2"))
        // Mutating outer heap containers inside arena block must still use heap!
        push(outer_list, outer_extra)
        push(outer_ints, 2)
        push(outer_ints, 3)
        push(outer_ints, 4)
        push(outer_ints, 5)
        push_str(outer_str, "_ext_growing_past_initial_cap")
        arena b {
            let mut bs = to_string("in_b")
            push_str(bs, "_more")
            res = res + bs.len
        }
        res = res + al.len
    }
    let used_after = arena_used(a)
    let cap_a = arena_cap(a)
    arena_reset(a)
    if used_after == 0 and cap_a == 4096 {
        res = res + outer_list.len + outer_str.len + outer_ints.len
    }
    return res
}

fn test_enum_move(flag: bool) -> int {
    let m = if_msg(flag)
    return match m {
        Msg.Empty => 0
        Msg.Text(s) => s.len
    }
}

fn if_msg(flag: bool) -> Msg {
    if flag {
        return Msg.Text(to_string("hello_enum"))
    }
    return Msg.Empty
}

fn main() {
    // String ops, empty zero-alloc, embedded NUL, overwrite safety, pass modes.
    let mut s = String()
    let e = to_string("")
    clear_str(s)
    if s != e {
        return
    }
    let mut n = to_string("a\0b")
    push_str(n, "c")
    let _nl = n.len

    let mut w = to_string("start")
    append_bang(w)
    w = take_and_transform(w)
    w = make_from_ref(w)

    // Discarded owning temporary
    to_string("discard_me")

    // Recursive struct Node
    let mut root = make_node("root")
    let mut c1 = make_node("child1")
    add_child(c1, make_node("grandchild"))
    add_child(root, c1)
    add_child(root, make_node("child2"))
    let _nodes = count_nodes(root)

    // List, nested lists, loops, conditional moves, arenas, enums, ?
    let _a = test_list_and_slices()
    let _b = test_nested_lists()
    let _c = test_loops_and_exits()
    let _d = test_conditional_move(true) + test_conditional_move(false)
    let _f = test_arenas()
    let _g = test_enum_move(true) + test_enum_move(false)

    let _r1 = caller_try(true)
    let _r2 = caller_try(false)
    let _r3 = caller_try_list(true)
    let _r4 = caller_try_list(false)
}
`
	mod, cSrc := compileKoraToC(t, "v03_leak_check.kora", koraSrc)
	if !mod.UsesAlloc {
		t.Fatalf("expected UsesAlloc == true")
	}
	if !strings.Contains(cSrc, "#define KORA_USE_ALLOC 1") {
		t.Fatalf("expected #define KORA_USE_ALLOC 1 in emitted C")
	}
	// KORA_FREESTANDING omits the generated hosted int main(void), so our tracking harness owns main().
	harness := `#define KORA_FREESTANDING 1
#include <assert.h>
#include <stdio.h>
#include <stdlib.h>

typedef struct {
    void *ptr;
    size_t size;
} track_entry;

#define MAX_TRACK 4096
static track_entry g_live[MAX_TRACK];
static size_t g_live_count = 0;
static size_t g_live_bytes = 0;
static size_t g_alloc_count = 0;
static size_t g_free_count = 0;

static int track_find(void *ptr) {
    for (size_t i = 0; i < g_live_count; i++) {
        if (g_live[i].ptr == ptr) {
            return (int)i;
        }
    }
    return -1;
}

_Noreturn void kora_trap(const char *msg) {
    fprintf(stderr, "kora trap: %s\n", msg);
    exit(2);
}

void kora_write_bytes(const char *ptr, size_t len) {
    (void)ptr;
    (void)len;
}

void *kora_alloc(size_t size) {
    if (size == 0) {
        return NULL;
    }
    void *p = malloc(size);
    assert(p != NULL);
    assert(g_live_count < MAX_TRACK);
    g_live[g_live_count].ptr = p;
    g_live[g_live_count].size = size;
    g_live_count++;
    g_live_bytes += size;
    g_alloc_count++;
    return p;
}

void *kora_realloc(void *ptr, size_t size) {
    if (ptr == NULL) {
        return kora_alloc(size);
    }
    int idx = track_find(ptr);
    if (idx < 0) {
        fprintf(stderr, "INVALID REALLOC: pointer %p not live\n", ptr);
        exit(3);
    }
    if (size == 0) {
        size_t old_size = g_live[idx].size;
        g_live[idx] = g_live[g_live_count - 1];
        g_live_count--;
        g_live_bytes -= old_size;
        g_free_count++;
        free(ptr);
        return NULL;
    }
    size_t old_size = g_live[idx].size;
    void *p = realloc(ptr, size);
    assert(p != NULL);
    g_live[idx].ptr = p;
    g_live[idx].size = size;
    g_live_bytes = g_live_bytes - old_size + size;
    return p;
}

void kora_free(void *ptr) {
    if (ptr == NULL) {
        return;
    }
    int idx = track_find(ptr);
    if (idx < 0) {
        fprintf(stderr, "DOUBLE FREE OR INVALID FREE: pointer %p\n", ptr);
        exit(4);
    }
    size_t old_size = g_live[idx].size;
    g_live[idx] = g_live[g_live_count - 1];
    g_live_count--;
    g_live_bytes -= old_size;
    g_free_count++;
    free(ptr);
}

` + cSrc + `
int main(void) {
    kora_fn_main();
    if (g_alloc_count == 0) {
        fprintf(stderr, "expected dynamic allocations to occur\n");
        return 5;
    }
    if (g_alloc_count != g_free_count || g_live_bytes != 0 || g_live_count != 0) {
        fprintf(stderr, "MEMORY LEAK: alloc=%zu free=%zu live_count=%zu live_bytes=%zu\n",
                g_alloc_count, g_free_count, g_live_count, g_live_bytes);
        return 6;
    }
    puts("leak-free");
    return 0;
}
`
	stdout, _ := zigCompileAndRun(t, "v03_leak_free", map[string]string{"out.c": harness})
	if strings.TrimSpace(stdout) != "leak-free" {
		t.Fatalf("unexpected output: %q", stdout)
	}
}

func TestV04BitwiseShiftsWrappingSaturating(t *testing.T) {
	// 1. Exhaustive pure freestanding C11 runtime tests including OOB shift traps.
	harness := `#define KORA_FREESTANDING 1
#include "kora_rt.h"
#include <assert.h>
#include <setjmp.h>
#include <stdio.h>
#include <string.h>

static jmp_buf trap_env;
static const char *last_msg = NULL;

_Noreturn void kora_trap(const char *msg) {
    last_msg = msg;
    longjmp(trap_env, 1);
}

void kora_write_bytes(const char *ptr, size_t len) {
    (void)ptr;
    (void)len;
}

#define EXPECT_TRAP(label, expr, want) do { \
    last_msg = NULL; \
    if (setjmp(trap_env) == 0) { \
        volatile uint64_t _r = (uint64_t)(expr); \
        (void)_r; \
        fprintf(stderr, "EXPECTED TRAP FAILED: %s\n", label); \
        return 1; \
    } \
    assert(last_msg != NULL && strstr(last_msg, want) != NULL); \
} while (0)

int main(void) {
    /* Freestanding NaN/Inf/memcmp/memcpy fallbacks */
    assert(kora_isnan(kora_nan_f64()));
    assert(!kora_isinf(kora_nan_f64()));
    assert(kora_isinf(kora_inf_f64()));
    assert(kora_isinf(-kora_inf_f64()));
    assert(!kora_isnan(kora_inf_f64()));
    assert(!kora_isnan(0.0));
    assert(!kora_isinf(0.0));
    char src_buf[4] = { 'k', 'o', 'r', 'a' };
    char dst_buf[4] = { 0, 0, 0, 0 };
    kora_memcpy(dst_buf, src_buf, 4);
    assert(kora_memcmp(dst_buf, src_buf, 4) == 0);
    dst_buf[3] = 'b';
    assert(kora_memcmp(dst_buf, src_buf, 4) > 0);
    assert(kora_memcmp(src_buf, dst_buf, 4) < 0);
    assert(kora_memcmp(NULL, NULL, 0) == 0);
    kora_memcpy(NULL, NULL, 0);

    /* Bitwise &, |, ^, ~ across all widths */
    assert(kora_u8_bitand(0xF0u, 0x3Cu) == 0x30u);
    assert(kora_u8_bitor(0xF0u, 0x0Fu) == 0xFFu);
    assert(kora_u8_bitxor(0xAAu, 0xFFu) == 0x55u);
    assert(kora_u8_bitnot(0x0Fu) == 0xF0u);
    assert(kora_u8_bitnot(0u) == 0xFFu);

    assert(kora_u16_bitand(0xFF00u, 0x0FF0u) == 0x0F00u);
    assert(kora_u16_bitor(0x1200u, 0x0034u) == 0x1234u);
    assert(kora_u16_bitxor(0xFFFFu, 0x0F0Fu) == 0xF0F0u);
    assert(kora_u16_bitnot(0x00FFu) == 0xFF00u);

    assert(kora_u32_bitnot(0x0F0F0F0Fu) == 0xF0F0F0F0u);
    assert(kora_u64_bitnot(0x0000FFFF0000FFFFULL) == 0xFFFF0000FFFF0000ULL);

    assert(kora_i8_bitnot(0) == -1);
    assert(kora_i8_bitnot(-1) == 0);
    assert(kora_i8_bitnot(127) == -128);
    assert(kora_i8_bitnot(-128) == 127);
    assert(kora_i8_bitand(-1, 0x55) == 0x55);
    assert(kora_i8_bitor(-128, 1) == -127);
    assert(kora_i8_bitxor(-1, -1) == 0);

    assert(kora_i16_bitnot(-32768) == 32767);
    assert(kora_i32_bitnot(INT32_MIN) == INT32_MAX);
    assert(kora_i64_bitnot(INT64_MIN) == INT64_MAX);
    assert(kora_i64_bitnot(INT64_MAX) == INT64_MIN);

    /* Portable two's-complement reconstruction */
    assert(kora_u8_to_i8_bits(0x80u) == -128);
    assert(kora_u16_to_i16_bits(0x8000u) == -32768);
    assert(kora_u32_to_i32_bits(0x80000000u) == INT32_MIN);
    assert(kora_u64_to_i64_bits(0x8000000000000000ULL) == INT64_MIN);

    /* Shifts: logical unsigned, arithmetic signed */
    assert(kora_u8_shl(1u, 7u) == 128u);
    assert(kora_u8_shl(0xFFu, 4u) == 0xF0u);
    assert(kora_u8_shr(0x80u, 7u) == 1u);
    assert(kora_u8_shr(0xF0u, 0u) == 0xF0u);
    assert(kora_u16_shl(1u, 15u) == 0x8000u);
    assert(kora_u16_shr(0x8000u, 15u) == 1u);
    assert(kora_u32_shl(1u, 31u) == 0x80000000u);
    assert(kora_u32_shr(0x80000000u, 31u) == 1u);
    assert(kora_u64_shl(1ULL, 63ULL) == 0x8000000000000000ULL);
    assert(kora_u64_shr(0x8000000000000000ULL, 63ULL) == 1ULL);

    assert(kora_i8_shl(1, 7) == -128);
    assert(kora_i8_shr(-128, 0) == -128);
    assert(kora_i8_shr(-128, 1) == -64);
    assert(kora_i8_shr(-128, 7) == -1);
    assert(kora_i8_shr(-1, 3) == -1);
    assert(kora_i8_shr(64, 2) == 16);

    assert(kora_i16_shl(1, 15) == -32768);
    assert(kora_i16_shr(-32768, 0) == -32768);
    assert(kora_i16_shr(-32768, 15) == -1);

    assert(kora_i32_shl(1, 31) == INT32_MIN);
    assert(kora_i32_shr(INT32_MIN, 0) == INT32_MIN);
    assert(kora_i32_shr(INT32_MIN, 31) == -1);

    assert(kora_i64_shl(1LL, 63LL) == INT64_MIN);
    assert(kora_i64_shr(INT64_MIN, 0LL) == INT64_MIN);
    assert(kora_i64_shr(INT64_MIN, 1LL) == -4611686018427387904LL);
    assert(kora_i64_shr(INT64_MIN, 63LL) == -1LL);
    assert(kora_i64_shr(-16LL, 2LL) == -4LL);

    /* Shift OOB traps */
    EXPECT_TRAP("u8 shl 8", kora_u8_shl(1u, 8u), "shift amount");
    EXPECT_TRAP("u8 shr 8", kora_u8_shr(1u, 8u), "shift amount");
    EXPECT_TRAP("i8 shl -1", kora_i8_shl(1, -1), "shift amount");
    EXPECT_TRAP("i8 shl 8", kora_i8_shl(1, 8), "shift amount");
    EXPECT_TRAP("i8 shr -1", kora_i8_shr(-1, -1), "shift amount");
    EXPECT_TRAP("i8 shr 8", kora_i8_shr(-1, 8), "shift amount");
    EXPECT_TRAP("u16 shl 16", kora_u16_shl(1u, 16u), "shift amount");
    EXPECT_TRAP("i16 shr -1", kora_i16_shr(1, -1), "shift amount");
    EXPECT_TRAP("u32 shr 32", kora_u32_shr(1u, 32u), "shift amount");
    EXPECT_TRAP("i32 shl 32", kora_i32_shl(1, 32), "shift amount");
    EXPECT_TRAP("u64 shl 64", kora_u64_shl(1ULL, 64ULL), "shift amount");
    EXPECT_TRAP("i64 shl -1", kora_i64_shl(1LL, -1LL), "shift amount");
    EXPECT_TRAP("i64 shl 64", kora_i64_shl(1LL, 64LL), "shift amount");
    EXPECT_TRAP("i64 shr -1", kora_i64_shr(-1LL, -1LL), "shift amount");
    EXPECT_TRAP("i64 shr 64", kora_i64_shr(-1LL, 64LL), "shift amount");

    /* Wrapping arithmetic */
    assert(kora_u8_wadd(250u, 10u) == 4u);
    assert(kora_u8_wsub(4u, 10u) == 250u);
    assert(kora_u8_wmul(16u, 16u) == 0u);
    assert(kora_u16_wmul(65535u, 65535u) == 1u);
    assert(kora_u32_wadd(UINT32_MAX, 1u) == 0u);
    assert(kora_u64_wsub(0ULL, 1ULL) == UINT64_MAX);
    assert(kora_i8_wadd(127, 1) == -128);
    assert(kora_i8_wsub(-128, 1) == 127);
    assert(kora_i8_wmul(-128, -1) == -128);
    assert(kora_i16_wadd(32767, 1) == -32768);
    assert(kora_i32_wsub(INT32_MIN, 1) == INT32_MAX);
    assert(kora_i64_wadd(INT64_MAX, 1LL) == INT64_MIN);
    assert(kora_i64_wsub(INT64_MIN, 1LL) == INT64_MAX);
    assert(kora_i64_wmul(INT64_MIN, -1LL) == INT64_MIN);

    /* Saturating arithmetic */
    assert(kora_u8_sadd(250u, 10u) == 255u);
    assert(kora_u8_ssub(0u, 5u) == 0u);
    assert(kora_u8_smul(20u, 20u) == 255u);
    assert(kora_u16_sadd(65530u, 100u) == 65535u);
    assert(kora_u32_ssub(10u, 20u) == 0u);
    assert(kora_u64_sadd(UINT64_MAX - 2ULL, 10ULL) == UINT64_MAX);
    assert(kora_u64_ssub(5ULL, 10ULL) == 0ULL);
    assert(kora_u64_smul(UINT64_MAX, 2ULL) == UINT64_MAX);
    assert(kora_i8_sadd(120, 20) == 127);
    assert(kora_i8_ssub(-120, 20) == -128);
    assert(kora_i8_smul(16, 16) == 127);
    assert(kora_i8_smul(-16, 16) == -128);
    assert(kora_i16_sadd(32760, 100) == 32767);
    assert(kora_i32_ssub(INT32_MIN, 1) == INT32_MIN);
    assert(kora_i64_sadd(INT64_MAX, 1LL) == INT64_MAX);
    assert(kora_i64_ssub(INT64_MIN, 1LL) == INT64_MIN);
    assert(kora_i64_ssub(INT64_MAX, -1LL) == INT64_MAX);
    assert(kora_i64_smul(INT64_MIN, -1LL) == INT64_MAX);
    assert(kora_i64_smul(INT64_MIN, 2LL) == INT64_MIN);
    assert(kora_i64_smul(INT64_MAX, 2LL) == INT64_MAX);
    assert(kora_i64_smul(INT64_MAX, -2LL) == INT64_MIN);

    puts("ok");
    return 0;
}
`
	stdout, _ := zigCompileAndRun(t, "v04_rt_bit_dsp", map[string]string{
		"kora_rt.h": RuntimeHeader,
		"test.c":    harness,
	})
	if strings.TrimSpace(stdout) != "ok" {
		t.Fatalf("unexpected output: %q", stdout)
	}

	// 2. End-to-end Kora source exercising 0x/0b/_, bitwise, shifts, wrapping_*, saturating_*.
	koraSrc := `fn main() {
    let a: u8 = 0b1111_0000
    let b: u8 = 0x3C
    println(a & b)
    println(a | 0x0F)
    println(a ^ 0xFF)
    println(~a)
    let neg: i8 = -128
    println(neg >> 7)
    let wa: u8 = wrapping_add(250, 10)
    let sa: u8 = saturating_add(250, 10)
    let ss: u8 = saturating_sub(0, 5)
    println(wa)
    println(sa)
    println(ss)
    let wm: i8 = wrapping_add(127, 1)
    let sm: i64 = saturating_sub(-9223372036854775808, 1)
    println(wm)
    println(sm)
}
`
	_, cSrc := compileKoraToC(t, "v04_ops.kora", koraSrc)
	out, _ := zigCompileAndRun(t, "v04_ops_e2e", map[string]string{"out.c": cSrc})
	if runtime.GOOS == "windows" {
		out = strings.ReplaceAll(out, "\r\n", "\n")
	}
	want := "48\n255\n15\n15\n-1\n4\n255\n0\n-128\n-9223372036854775808\n"
	if out != want {
		t.Fatalf("unexpected stdout:\ngot:  %q\nwant: %q", out, want)
	}
}

func TestV04MMIOAndExternFFI(t *testing.T) {
	// 1. Direct freestanding MMIO trap + read/write verification.
	mmioHarness := `#define KORA_FREESTANDING 1
#include "kora_rt.h"
#include <assert.h>
#include <setjmp.h>
#include <stdio.h>
#include <string.h>

static jmp_buf trap_env;
static const char *last_msg = NULL;

_Noreturn void kora_trap(const char *msg) {
    last_msg = msg;
    longjmp(trap_env, 1);
}

void kora_write_bytes(const char *ptr, size_t len) {
    (void)ptr;
    (void)len;
}

#define EXPECT_TRAP_VOID(label, stmt, want) do { \
    last_msg = NULL; \
    if (setjmp(trap_env) == 0) { \
        stmt; \
        fprintf(stderr, "EXPECTED TRAP FAILED: %s\n", label); \
        return 1; \
    } \
    assert(last_msg != NULL && strstr(last_msg, want) != NULL); \
} while (0)

int main(void) {
    _Alignas(4) volatile uint32_t reg32 = 0;
    uint64_t base = (uint64_t)(uintptr_t)&reg32;

    kora_mmio_write_u32(base, 0xDEADBEEFu);
    assert(kora_mmio_read_u32(base) == 0xDEADBEEFu);

    kora_mmio_write_u16(base, 0x1234u);
    assert(kora_mmio_read_u16(base) == 0x1234u);

    kora_mmio_write_u8(base + 1ULL, 0xABu);
    assert(kora_mmio_read_u8(base + 1ULL) == 0xABu);

    EXPECT_TRAP_VOID("null read u8", (void)kora_mmio_read_u8(0ULL), "null mmio");
    EXPECT_TRAP_VOID("null write u32", kora_mmio_write_u32(0ULL, 1u), "null mmio");
    EXPECT_TRAP_VOID("unaligned read u16", (void)kora_mmio_read_u16(base + 1ULL), "unaligned");
    EXPECT_TRAP_VOID("unaligned write u16", kora_mmio_write_u16(base + 1ULL, 1u), "unaligned");
    EXPECT_TRAP_VOID("unaligned read u32", (void)kora_mmio_read_u32(base + 2ULL), "unaligned");
    EXPECT_TRAP_VOID("unaligned write u32", kora_mmio_write_u32(base + 1ULL, 1u), "unaligned");

    puts("ok");
    return 0;
}
`
	stdout, _ := zigCompileAndRun(t, "v04_mmio_traps", map[string]string{
		"kora_rt.h": RuntimeHeader,
		"test.c":    mmioHarness,
	})
	if strings.TrimSpace(stdout) != "ok" {
		t.Fatalf("unexpected output: %q", stdout)
	}

	// 2. End-to-end Kora extern fn (str -> const char *, Copy C-layout struct) + MMIO linked with sim_hal.c.
	koraSrc := `struct Vec2 {
    x: i32
    y: i32
}

@no_heap
extern fn sim_reg_addr() -> u64

@no_heap
extern fn sim_log_str(tag: str) -> i32

@no_heap
extern fn sim_dot(a: Vec2, b: Vec2) -> i32

fn main() {
    let addr = sim_reg_addr()
    mmio_write_u32(addr, 0xCAFE_BABE)
    println(mmio_read_u32(addr))
    let a = Vec2 { x: 3, y: 4 }
    let b = Vec2 { x: 5, y: 6 }
    println(sim_dot(a, b))
    println(sim_log_str("motor_ok"))
}
`
	_, cSrc := compileKoraToC(t, "v04_ffi.kora", koraSrc)

	// Confirm extern declaration is unmangled and emitted after Vec2 typedef.
	idxVec2 := strings.Index(cSrc, "} kora_struct_Vec2;")
	idxExt := strings.Index(cSrc, "extern int32_t sim_dot(kora_struct_Vec2, kora_struct_Vec2);")
	if idxVec2 < 0 || idxExt < 0 || idxExt < idxVec2 {
		t.Fatalf("expected unmangled extern sim_dot after Vec2 typedef (vec2=%d ext=%d)", idxVec2, idxExt)
	}
	if !strings.Contains(cSrc, "extern int32_t sim_log_str(const char *);") {
		t.Fatalf("expected extern sim_log_str(const char *), got:\n%s", cSrc)
	}
	if strings.Contains(cSrc, "kora_fn_sim_dot") || strings.Contains(cSrc, "kora_fn_sim_reg_addr") {
		t.Fatalf("extern calls must not have kora_fn_ prefix")
	}

	simHal := `#include <stdint.h>
#include <string.h>

typedef struct {
    int32_t x;
    int32_t y;
} Vec2C;

static volatile uint32_t g_reg = 0;

uint64_t sim_reg_addr(void) {
    return (uint64_t)(uintptr_t)&g_reg;
}

int32_t sim_log_str(const char *tag) {
    return (int32_t)strlen(tag);
}

int32_t sim_dot(Vec2C a, Vec2C b) {
    return a.x * b.x + a.y * b.y;
}
`
	out, _ := zigCompileAndRun(t, "v04_ffi_mmio", map[string]string{
		"out.c":     cSrc,
		"sim_hal.c": simHal,
	})
	if runtime.GOOS == "windows" {
		out = strings.ReplaceAll(out, "\r\n", "\n")
	}
	want := "3405691582\n39\n8\n"
	if out != want {
		t.Fatalf("unexpected stdout:\ngot:  %q\nwant: %q", out, want)
	}
}

func TestV04TrueBareMetalCrossCompile(t *testing.T) {
	// Library/firmware module A (NO fn main()) with @no_heap, structs, enums,
	// bitwise, shifts, wrapping_*, saturating_*, mmio_*, f64->i64 cast, str == str.
	modA := &ir.Module{
		Freestanding: true,
		Registry:     types.NewRegistry(),
	}
	regT := types.NewStruct("RegCfg")
	modA.Registry.DefineStruct(&types.StructDef{
		Name: "RegCfg",
		Fields: []types.StructField{
			{Name: "addr", Type: types.TypeU64},
			{Name: "mask", Type: types.TypeU32},
		},
	})
	modeT := types.NewEnum("CtrlMode")
	modA.Registry.DefineEnum(&types.EnumDef{
		Name: "CtrlMode",
		Variants: []types.EnumVariant{
			{Name: "Idle", Tag: 0},
			{Name: "Pwm", Tag: 1},
		},
	})
	modA.Funcs = []*ir.Function{
		{
			Name:   "ctrl_step",
			NoHeap: true,
			Params: []ir.Param{
				{ID: 1, Name: "cfg", Type: regT, Mode: ir.PassRead},
				{ID: 2, Name: "gain", Type: types.TypeF64, Mode: ir.PassRead},
				{ID: 3, Name: "name", Type: types.TypeStr, Mode: ir.PassRead},
			},
			Locals: []ir.Local{
				{ID: 4, Type: types.TypeU64},
				{ID: 5, Type: types.TypeU32},
				{ID: 6, Type: types.TypeU32},
				{ID: 7, Type: types.TypeU32},
				{ID: 8, Type: types.TypeI64},
				{ID: 9, Type: types.TypeI8},
				{ID: 10, Type: types.TypeI8},
				{ID: 11, Type: types.TypeI8},
				{ID: 12, Type: modeT},
				{ID: 13, Type: types.TypeStr},
				{ID: 14, Type: types.TypeBool},
				{ID: 15, Type: types.TypeF64},
			},
			Return: types.TypeU32,
			Body: &ir.Block{
				Stmts: []ir.Stmt{
					&ir.AssignStmt{Target: 4, Value: ir.Value{Op: ir.OpFieldGet, Type: types.TypeU64, Left: 1, FieldName: "addr"}},
					&ir.AssignStmt{Target: 5, Value: ir.Value{Op: ir.OpFieldGet, Type: types.TypeU32, Left: 1, FieldName: "mask"}},
					&ir.AssignStmt{Target: 6, Value: ir.Value{Op: ir.OpMmioRead, Type: types.TypeU32, Left: 4}},
					&ir.AssignStmt{Target: 7, Value: ir.Value{Op: ir.OpBitAnd, Type: types.TypeU32, Left: 6, Right: 5}},
					&ir.AssignStmt{Target: 7, Value: ir.Value{Op: ir.OpBitNot, Type: types.TypeU32, Left: 7}},
					&ir.AssignStmt{Target: 7, Value: ir.Value{Op: ir.OpWrappingAdd, Type: types.TypeU32, Left: 7, Right: 5}},
					&ir.AssignStmt{Target: 7, Value: ir.Value{Op: ir.OpSaturatingAdd, Type: types.TypeU32, Left: 7, Right: 5}},
					&ir.AssignStmt{Target: 15, Value: ir.Value{Op: ir.OpConstFloat, Type: types.TypeF64, FloatVal: math.NaN()}},
					&ir.AssignStmt{Target: 8, Value: ir.Value{Op: ir.OpCast, Type: types.TypeI64, SrcType: types.TypeF64, Left: 2}},
					&ir.AssignStmt{Target: 9, Value: ir.Value{Op: ir.OpConstInt, Type: types.TypeI8, IntVal: -16}},
					&ir.AssignStmt{Target: 10, Value: ir.Value{Op: ir.OpConstInt, Type: types.TypeI8, IntVal: 2}},
					&ir.AssignStmt{Target: 11, Value: ir.Value{Op: ir.OpShr, Type: types.TypeI8, Left: 9, Right: 10}},
					&ir.AssignStmt{Target: 12, Value: ir.Value{Op: ir.OpEnumLit, Type: modeT, Tag: 1}},
					&ir.AssignStmt{Target: 13, Value: ir.Value{Op: ir.OpConstStr, Type: types.TypeStr, StrVal: "pwm"}},
					&ir.AssignStmt{Target: 14, Value: ir.Value{Op: ir.OpEq, Type: types.TypeBool, Left: 3, Right: 13}},
					&ir.IfStmt{
						Cond: 14,
						Then: &ir.Block{
							Stmts: []ir.Stmt{
								&ir.CallStmt{Value: ir.Value{Op: ir.OpMmioWrite, Type: types.TypeVoid, SrcType: types.TypeU32, Left: 4, Right: 7}},
							},
						},
					},
					&ir.ReturnStmt{HasValue: true, Value: 7},
				},
			},
		},
	}

	cSrcA := Emit(modA, "ctrl.kora")
	if strings.Contains(cSrcA, "int main(void)") {
		t.Fatalf("library module without fn main() must not emit int main(void)")
	}
	if !strings.Contains(cSrcA, "#define KORA_FREESTANDING 1") {
		t.Fatalf("expected #define KORA_FREESTANDING 1 for freestanding module")
	}

	// Second freestanding module B to prove linking two freestanding .o files has zero duplicate kora_* symbols.
	modB := &ir.Module{
		Freestanding: true,
		Funcs: []*ir.Function{
			{
				Name:   "aux_mix",
				NoHeap: true,
				Params: []ir.Param{
					{ID: 1, Name: "x", Type: types.TypeU32, Mode: ir.PassRead},
					{ID: 2, Name: "y", Type: types.TypeU32, Mode: ir.PassRead},
				},
				Locals: []ir.Local{
					{ID: 3, Type: types.TypeU32},
				},
				Return: types.TypeU32,
				Body: &ir.Block{
					Stmts: []ir.Stmt{
						&ir.AssignStmt{Target: 3, Value: ir.Value{Op: ir.OpBitAnd, Type: types.TypeU32, Left: 1, Right: 2}},
						&ir.AssignStmt{Target: 3, Value: ir.Value{Op: ir.OpWrappingMul, Type: types.TypeU32, Left: 3, Right: 2}},
						&ir.ReturnStmt{HasValue: true, Value: 3},
					},
				},
			},
		},
	}
	cSrcB := Emit(modB, "helper.kora")

	dir := t.TempDir()
	pathA := filepath.Join(dir, "ctrl.c")
	pathB := filepath.Join(dir, "helper.c")
	if err := os.WriteFile(pathA, []byte(cSrcA), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pathB, []byte(cSrcB), 0o644); err != nil {
		t.Fatal(err)
	}

	// Cross-compile module A hosted for aarch64-linux-gnu.
	arm64Obj := filepath.Join(dir, "ctrl_arm64.o")
	modAHosted := *modA
	modAHosted.Freestanding = false
	pathAHosted := filepath.Join(dir, "ctrl_hosted.c")
	if err := os.WriteFile(pathAHosted, []byte(Emit(&modAHosted, "ctrl.kora")), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(zigBin, "cc", "-target", "aarch64-linux-gnu", "-std=c11", "-Wall", "-Wextra", "-Werror", "-c", pathAHosted, "-o", arm64Obj)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("aarch64-linux-gnu compile failed (%v):\n%s", err, string(out))
	}

	// Minimal freestanding stub providing platform hooks and calling both modules
	// so the linker must retain both object files and fail on any duplicate kora_* symbol.
	stubSrc := `#include <stddef.h>
#include <stdint.h>
typedef struct { uint64_t f_addr; uint32_t f_mask; } kora_struct_RegCfg_stub;
typedef struct { const char *data; size_t len; } kora_str_stub;
extern uint32_t kora_fn_ctrl_step(kora_struct_RegCfg_stub, double, kora_str_stub);
extern uint32_t kora_fn_aux_mix(uint32_t, uint32_t);

_Noreturn void kora_trap(const char *msg) {
    (void)msg;
    for (;;) {}
}

void kora_write_bytes(const char *ptr, size_t len) {
    (void)ptr;
    (void)len;
}

uint32_t _start(void) {
    kora_struct_RegCfg_stub cfg = { 0x40000000ULL, 0xFFu };
    kora_str_stub s = { "pwm", 3 };
    return kora_fn_ctrl_step(cfg, 1.0, s) + kora_fn_aux_mix(3u, 5u);
}
`
	stubPath := filepath.Join(dir, "stub.c")
	if err := os.WriteFile(stubPath, []byte(stubSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	// Cross-compile both modules for true bare-metal freestanding targets and link them together.
	for _, target := range []string{"thumb-freestanding-none", "riscv32-freestanding-none"} {
		t.Run(target, func(t *testing.T) {
			objA := filepath.Join(dir, target+"_a.o")
			objB := filepath.Join(dir, target+"_b.o")
			objStub := filepath.Join(dir, target+"_stub.o")
			linked := filepath.Join(dir, target+"_linked.elf")

			c1 := exec.Command(zigBin, "cc", "-target", target, "-std=c11", "-O2", "-fno-sanitize=undefined", "-DKORA_FREESTANDING", "-Wall", "-Wextra", "-Werror", "-c", pathA, "-o", objA)
			if out, err := c1.CombinedOutput(); err != nil {
				t.Fatalf("%s module A compile failed (%v):\n%s", target, err, string(out))
			}
			c2 := exec.Command(zigBin, "cc", "-target", target, "-std=c11", "-O2", "-fno-sanitize=undefined", "-DKORA_FREESTANDING", "-Wall", "-Wextra", "-Werror", "-c", pathB, "-o", objB)
			if out, err := c2.CombinedOutput(); err != nil {
				t.Fatalf("%s module B compile failed (%v):\n%s", target, err, string(out))
			}
			cs := exec.Command(zigBin, "cc", "-target", target, "-std=c11", "-O2", "-fno-sanitize=undefined", "-Wall", "-Wextra", "-Werror", "-c", stubPath, "-o", objStub)
			if out, err := cs.CombinedOutput(); err != nil {
				t.Fatalf("%s stub compile failed (%v):\n%s", target, err, string(out))
			}
			link := exec.Command(zigBin, "cc", "-target", target, "-O2", "-Wl,--entry=_start", objStub, objA, objB, "-o", linked)
			if out, err := link.CombinedOutput(); err != nil {
				t.Fatalf("%s link two freestanding objects failed (%v):\n%s", target, err, string(out))
			}
		})
	}
}
