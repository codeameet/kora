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

	"kora/internal/diag"
	"kora/internal/ir"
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

func TestCodegenPortableNoExtensions(t *testing.T) {
	mod := &ir.Module{
		Funcs: []*ir.Function{
			{
				Name: "helper",
				Params: []ir.Param{
					{ID: 1, Name: "a", Type: types.I64, Mode: ir.PassRead},
					{ID: 2, Name: "b", Type: types.I64, Mode: ir.PassRead},
				},
				Locals: []ir.Local{
					{ID: 3, Name: "sum", Type: types.I64, Mutable: false},
				},
				Return: types.I64,
				Body: &ir.Block{
					Span: diag.Span{File: "test.kora", Line: 2},
					Stmts: []ir.Stmt{
						&ir.AssignStmt{
							Target: 3,
							Value:  ir.Value{Op: ir.OpAdd, Type: types.I64, Left: 1, Right: 2},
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
					{ID: 1, Name: "unused_i", Type: types.I64},
					{ID: 2, Name: "unused_f", Type: types.F64},
					{ID: 3, Name: "unused_b", Type: types.Bool},
					{ID: 4, Name: "unused_s", Type: types.Str},
				},
				Return: types.Void,
				Body: &ir.Block{
					Span: diag.Span{File: "test.kora", Line: 7},
					Stmts: []ir.Stmt{
						&ir.AssignStmt{
							Target: 1,
							Value:  ir.Value{Op: ir.OpConstInt, Type: types.I64, IntVal: 40},
							Span:   diag.Span{File: "test.kora", Line: 8},
						},
						&ir.AssignStmt{
							Target: 1,
							Value:  ir.Value{Op: ir.OpCall, Type: types.I64, Callee: "helper", Args: []ir.TempID{1, 1}},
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
							{ID: 1, Name: "s", Type: types.Str},
						},
						Return: types.Void,
						Body: &ir.Block{
							Stmts: []ir.Stmt{
								&ir.AssignStmt{
									Target: 1,
									Value:  ir.Value{Op: ir.OpConstStr, Type: types.Str, StrVal: tc.sample},
									Span:   diag.Span{File: "s.kora", Line: 1},
								},
								&ir.CallStmt{
									Value: ir.Value{Op: ir.OpPrint, Type: types.Void, Args: []ir.TempID{1}},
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
					{ID: 1, Name: "m", Type: types.I64},
				},
				Return: types.Void,
				Body: &ir.Block{
					Stmts: []ir.Stmt{
						&ir.AssignStmt{
							Target: 1,
							Value:  ir.Value{Op: ir.OpConstInt, Type: types.I64, IntVal: math.MinInt64},
							Span:   diag.Span{File: "m.kora", Line: 1},
						},
						&ir.CallStmt{
							Value: ir.Value{Op: ir.OpPrintln, Type: types.Void, Args: []ir.TempID{1}},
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
	// Sums even numbers in [0, 6) using WhileStmt with non-empty CondBlock and continue,
	// then prints i64, f64 (1.0 and 0.4), bool, and str.
	mod := &ir.Module{
		Funcs: []*ir.Function{
			{
				Name: "main",
				Locals: []ir.Local{
					{ID: 1, Name: "i", Type: types.I64, Mutable: true},
					{ID: 2, Name: "acc", Type: types.I64, Mutable: true},
					{ID: 3, Type: types.I64},
					{ID: 4, Type: types.Bool},
					{ID: 5, Type: types.I64},
					{ID: 6, Type: types.I64},
					{ID: 7, Type: types.Bool},
					{ID: 8, Type: types.F64},
					{ID: 9, Type: types.F64},
					{ID: 10, Type: types.Bool},
					{ID: 11, Type: types.Str},
				},
				Return: types.Void,
				Body: &ir.Block{
					Stmts: []ir.Stmt{
						&ir.AssignStmt{Target: 1, Value: ir.Value{Op: ir.OpConstInt, Type: types.I64, IntVal: 0}},
						&ir.AssignStmt{Target: 2, Value: ir.Value{Op: ir.OpConstInt, Type: types.I64, IntVal: 0}},
						&ir.WhileStmt{
							CondBlock: &ir.Block{
								Stmts: []ir.Stmt{
									&ir.AssignStmt{Target: 3, Value: ir.Value{Op: ir.OpConstInt, Type: types.I64, IntVal: 6}},
									&ir.AssignStmt{Target: 4, Value: ir.Value{Op: ir.OpLt, Type: types.Bool, Left: 1, Right: 3}},
								},
							},
							Cond: 4,
							Body: &ir.Block{
								Stmts: []ir.Stmt{
									&ir.AssignStmt{Target: 5, Value: ir.Value{Op: ir.OpConstInt, Type: types.I64, IntVal: 1}},
									&ir.AssignStmt{Target: 1, Value: ir.Value{Op: ir.OpAdd, Type: types.I64, Left: 1, Right: 5}},
									&ir.AssignStmt{Target: 6, Value: ir.Value{Op: ir.OpConstInt, Type: types.I64, IntVal: 2}},
									&ir.AssignStmt{Target: 5, Value: ir.Value{Op: ir.OpMod, Type: types.I64, Left: 1, Right: 6}},
									&ir.AssignStmt{Target: 6, Value: ir.Value{Op: ir.OpConstInt, Type: types.I64, IntVal: 0}},
									&ir.AssignStmt{Target: 7, Value: ir.Value{Op: ir.OpNe, Type: types.Bool, Left: 5, Right: 6}},
									&ir.IfStmt{
										Cond: 7,
										Then: &ir.Block{Stmts: []ir.Stmt{&ir.ContinueStmt{}}},
									},
									&ir.AssignStmt{Target: 2, Value: ir.Value{Op: ir.OpAdd, Type: types.I64, Left: 2, Right: 1}},
								},
							},
						},
						&ir.CallStmt{Value: ir.Value{Op: ir.OpPrintln, Type: types.Void, Args: []ir.TempID{2}}},
						&ir.AssignStmt{Target: 8, Value: ir.Value{Op: ir.OpConstFloat, Type: types.F64, FloatVal: 1.0}},
						&ir.AssignStmt{Target: 9, Value: ir.Value{Op: ir.OpConstFloat, Type: types.F64, FloatVal: 0.4}},
						&ir.CallStmt{Value: ir.Value{Op: ir.OpPrintln, Type: types.Void, Args: []ir.TempID{8}}},
						&ir.CallStmt{Value: ir.Value{Op: ir.OpPrintln, Type: types.Void, Args: []ir.TempID{9}}},
						&ir.AssignStmt{Target: 10, Value: ir.Value{Op: ir.OpConstBool, Type: types.Bool, BoolVal: true}},
						&ir.CallStmt{Value: ir.Value{Op: ir.OpPrintln, Type: types.Void, Args: []ir.TempID{10}}},
						&ir.AssignStmt{Target: 11, Value: ir.Value{Op: ir.OpConstStr, Type: types.Str, StrVal: "hi"}},
						&ir.CallStmt{Value: ir.Value{Op: ir.OpPrintln, Type: types.Void, Args: []ir.TempID{11}}},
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
    /* Floored division and modulo */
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

    /* Safe add/sub/neg */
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

func TestRTFloatToIntBoundaries(t *testing.T) {
	harness := `#include "kora_rt.h"
#include <assert.h>
#include <stdio.h>

int main(void) {
    assert(kora_f64_to_i64(-9223372036854775808.0) == INT64_MIN);
    assert(kora_f64_to_i64(9223372036854774784.0) == 9223372036854774784LL);
    assert(kora_f64_to_i64(42.9) == 42);
    assert(kora_f64_to_i64(-42.9) == -42);
    assert(kora_f64_to_i64(0.0) == 0);
    assert(kora_f64_to_i64(-0.0) == 0);
    puts("ok");
    return 0;
}
`
	stdout, _ := zigCompileAndRun(t, "rt_f2i", map[string]string{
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
        volatile int64_t _r = (expr); \
        (void)_r; \
        fprintf(stderr, "EXPECTED TRAP FAILED: %s\n", label); \
        return 1; \
    } \
    assert(last_msg != NULL && last_msg[0] != '\0'); \
} while (0)

int main(void) {
    EXPECT_TRAP("add overflow+", kora_i64_add(INT64_MAX, 1));
    EXPECT_TRAP("add overflow-", kora_i64_add(INT64_MIN, -1));
    EXPECT_TRAP("sub overflow-", kora_i64_sub(INT64_MIN, 1));
    EXPECT_TRAP("sub overflow+", kora_i64_sub(INT64_MAX, -1));
    EXPECT_TRAP("sub overflow min", kora_i64_sub(0, INT64_MIN));
    EXPECT_TRAP("mul min*-1", kora_i64_mul(INT64_MIN, -1));
    EXPECT_TRAP("mul -1*min", kora_i64_mul(-1, INT64_MIN));
    EXPECT_TRAP("mul max*2", kora_i64_mul(INT64_MAX, 2));
    EXPECT_TRAP("mul min*2", kora_i64_mul(INT64_MIN, 2));
    EXPECT_TRAP("mul 2*min", kora_i64_mul(2, INT64_MIN));
    EXPECT_TRAP("mul neg*neg", kora_i64_mul(-3074457345618258603LL, -3));
    EXPECT_TRAP("mul min*min", kora_i64_mul(INT64_MIN, INT64_MIN));
    EXPECT_TRAP("neg min", kora_i64_neg(INT64_MIN));
    EXPECT_TRAP("div min/-1", kora_i64_div(INT64_MIN, -1));
    EXPECT_TRAP("mod min/-1", kora_i64_mod(INT64_MIN, -1));
    EXPECT_TRAP("div by zero", kora_i64_div(1, 0));
    EXPECT_TRAP("mod by zero", kora_i64_mod(1, 0));
    EXPECT_TRAP("f2i +2^63", kora_f64_to_i64(9223372036854775808.0));
    EXPECT_TRAP("f2i -2^63-2048", kora_f64_to_i64(-9223372036854775808.0 - 2048.0));
    EXPECT_TRAP("f2i NaN", kora_f64_to_i64(NAN));
    EXPECT_TRAP("f2i +Inf", kora_f64_to_i64(INFINITY));
    EXPECT_TRAP("f2i -Inf", kora_f64_to_i64(-INFINITY));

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
