package kora_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"kora/internal/diag"
)

func goBinary() string {
	exe := "go"
	if runtime.GOOS == "windows" {
		exe = "go.exe"
	}
	candidate := filepath.Join(runtime.GOROOT(), "bin", exe)
	if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
		return candidate
	}
	return "go"
}

func findZig(t *testing.T) string {
	t.Helper()
	if p, err := exec.LookPath("zig"); err == nil {
		return p
	}
	if runtime.GOOS == "windows" {
		if localAppData := os.Getenv("LOCALAPPDATA"); localAppData != "" {
			winGetZig := filepath.Join(localAppData, "Microsoft", "WinGet", "Links", "zig.exe")
			if info, err := os.Stat(winGetZig); err == nil && !info.IsDir() {
				return winGetZig
			}
		}
	}
	t.Fatal("zig compiler not found on PATH or WinGet Links")
	return ""
}

func buildKora(t *testing.T) string {
	t.Helper()
	name := "kora"
	if runtime.GOOS == "windows" {
		name = "kora.exe"
	}
	binPath := filepath.Join(t.TempDir(), name)
	cmd := exec.Command(goBinary(), "build", "-o", binPath, "./cmd/kora")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go build ./cmd/kora failed: %v\n%s", err, string(out))
	}
	return binPath
}

func runCmd(bin string, args ...string) (stdout, stderr string, exitCode int, err error) {
	cmd := exec.Command(bin, args...)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	runErr := cmd.Run()
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			return outBuf.String(), errBuf.String(), exitErr.ExitCode(), nil
		}
		return outBuf.String(), errBuf.String(), -1, runErr
	}
	return outBuf.String(), errBuf.String(), 0, nil
}

func normalizeNewlines(s string) string {
	return strings.ReplaceAll(s, "\r\n", "\n")
}

func TestE2E(t *testing.T) {
	koraBin := buildKora(t)

	t.Run("hello_example", func(t *testing.T) {
		stdout, stderr, code, err := runCmd(koraBin, "run", filepath.Join("examples", "hello.kora"))
		if err != nil {
			t.Fatalf("exec error: %v", err)
		}
		if code != 0 {
			t.Fatalf("expected exit 0, got %d; stderr:\n%s", code, stderr)
		}
		want := "0.4\n0.8\n1\n1\n1\n10.5\n"
		if got := normalizeNewlines(stdout); got != want {
			t.Fatalf("stdout mismatch:\ngot:\n%q\nwant:\n%q", got, want)
		}
	})

	t.Run("happy_paths", func(t *testing.T) {
		cases := []struct {
			name string
			file string
			want string
		}{
			{
				name: "fibonacci",
				file: filepath.Join("testdata", "fibonacci.kora"),
				want: "0\n1\n13\n55\n",
			},
			{
				name: "for_range",
				file: filepath.Join("testdata", "for_range.kora"),
				want: "0\n1\n2\n3\n4\neval_start\neval_end\n0\n1\n3\n4\n",
			},
			{
				name: "floored_math",
				file: filepath.Join("testdata", "floored_math.kora"),
				want: "-3\n2\n-3\n-2\ninf\n",
			},
			{
				name: "str_ops",
				file: filepath.Join("testdata", "str_ops.kora"),
				want: strings.Join([]string{
					"true",
					"true",
					"false",
					"false",
					"quote:\" backslash:\\ tab:\tend",
					"line1",
					"line2",
					"false",
					"true",
					"true",
					"नमस्ते",
					"true",
					"wait??!",
					"a??/",
					"true",
				}, "\n") + "\n",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				stdout, stderr, code, err := runCmd(koraBin, "run", tc.file)
				if err != nil {
					t.Fatalf("exec error: %v", err)
				}
				if code != 0 {
					t.Fatalf("expected exit 0, got %d; stderr:\n%s", code, stderr)
				}
				got := normalizeNewlines(stdout)
				if got != tc.want {
					t.Fatalf("stdout mismatch:\ngot:\n%q\nwant:\n%q", got, tc.want)
				}
				if tc.name == "for_range" {
					if c := strings.Count(got, "eval_start"); c != 1 {
						t.Fatalf("expected eval_start exactly once, got %d in %q", c, got)
					}
					if c := strings.Count(got, "eval_end"); c != 1 {
						t.Fatalf("expected eval_end exactly once, got %d in %q", c, got)
					}
				}
			})
		}
	})

	t.Run("runtime_traps", func(t *testing.T) {
		cases := []struct {
			name        string
			file        string
			stderrMatch string
		}{
			{
				name:        "trap_overflow",
				file:        filepath.Join("testdata", "trap_overflow.kora"),
				stderrMatch: "overflow",
			},
			{
				name:        "trap_int64_min_neg",
				file:        filepath.Join("testdata", "trap_int64_min_neg.kora"),
				stderrMatch: "overflow",
			},
			{
				name:        "trap_int64_min_div",
				file:        filepath.Join("testdata", "trap_int64_min_div.kora"),
				stderrMatch: "overflow",
			},
			{
				name:        "trap_div_zero",
				file:        filepath.Join("testdata", "trap_div_zero.kora"),
				stderrMatch: "division by zero",
			},
			{
				name:        "trap_cast_overflow",
				file:        filepath.Join("testdata", "trap_cast_overflow.kora"),
				stderrMatch: "out of range",
			},
			{
				name:        "trap_cast_nan",
				file:        filepath.Join("testdata", "trap_cast_nan.kora"),
				stderrMatch: "out of range",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				stdout, stderr, code, err := runCmd(koraBin, "run", tc.file)
				if err != nil {
					t.Fatalf("exec error: %v", err)
				}
				if code != 1 {
					t.Fatalf("expected exit 1, got %d; stdout:\n%s\nstderr:\n%s", code, stdout, stderr)
				}
				if !strings.Contains(strings.ToLower(stderr), tc.stderrMatch) {
					t.Fatalf("expected stderr to contain %q, got:\n%s", tc.stderrMatch, stderr)
				}
			})
		}
	})

	t.Run("check_json_error", func(t *testing.T) {
		target := filepath.Join("testdata", "err_type_mismatch.kora")
		stdout, stderr, code, err := runCmd(koraBin, "check", "--format=json", target)
		if err != nil {
			t.Fatalf("exec error: %v", err)
		}
		if code != 1 {
			t.Fatalf("expected exit 1, got %d; stdout:\n%s\nstderr:\n%s", code, stdout, stderr)
		}
		var diags []diag.Diagnostic
		if err := json.Unmarshal([]byte(stdout), &diags); err != nil {
			t.Fatalf("stdout is not valid JSON array: %v\nstdout:\n%s", err, stdout)
		}
		if len(diags) != 1 {
			t.Fatalf("expected exactly 1 diagnostic, got %d: %+v", len(diags), diags)
		}
		d := diags[0]
		if d.Line != 2 || d.Col != 5 || d.Code != "E2004" || d.Severity != diag.SeverityError {
			t.Fatalf("unexpected diagnostic fields: %+v", d)
		}
		if d.Message != "cannot initialize variable 'x' of type 'i64' with 'str'" {
			t.Fatalf("unexpected message: %q", d.Message)
		}
		if d.Suggestion != "provide a value of type 'i64'" {
			t.Fatalf("unexpected suggestion: %q", d.Suggestion)
		}
	})

	t.Run("freestanding_c11_compile", func(t *testing.T) {
		zig := findZig(t)
		tmp := t.TempDir()
		emittedC := filepath.Join(tmp, "freestanding.c")
		outObj := filepath.Join(tmp, "freestanding.o")

		_, stderr, code, err := runCmd(koraBin, "emit-c", filepath.Join("testdata", "freestanding_sample.kora"), "-o", emittedC)
		if err != nil {
			t.Fatalf("exec error: %v", err)
		}
		if code != 0 {
			t.Fatalf("emit-c failed with exit %d; stderr:\n%s", code, stderr)
		}

		_, ccStderr, ccCode, ccErr := runCmd(zig, "cc", "-std=c11", "-DKORA_FREESTANDING", "-Wall", "-Wextra", "-Werror", "-c", emittedC, "-o", outObj)
		if ccErr != nil {
			t.Fatalf("zig cc exec error: %v", ccErr)
		}
		if ccCode != 0 {
			t.Fatalf("freestanding compilation failed with exit %d; stderr:\n%s", ccCode, ccStderr)
		}
		info, err := os.Stat(outObj)
		if err != nil || info.Size() == 0 {
			t.Fatalf("expected non-empty object file at %s (err=%v)", outObj, err)
		}
	})

	t.Run("build_standalone_exe", func(t *testing.T) {
		name := "hello"
		if runtime.GOOS == "windows" {
			name = "hello.exe"
		}
		outExe := filepath.Join(t.TempDir(), name)

		_, stderr, code, err := runCmd(koraBin, "build", filepath.Join("examples", "hello.kora"), "-o", outExe)
		if err != nil {
			t.Fatalf("exec error: %v", err)
		}
		if code != 0 {
			t.Fatalf("kora build failed with exit %d; stderr:\n%s", code, stderr)
		}

		stdout, runStderr, runCode, runErr := runCmd(outExe)
		if runErr != nil {
			t.Fatalf("standalone binary exec error: %v", runErr)
		}
		if runCode != 0 {
			t.Fatalf("standalone binary exited %d; stderr:\n%s", runCode, runStderr)
		}
		want := "0.4\n0.8\n1\n1\n1\n10.5\n"
		if got := normalizeNewlines(stdout); got != want {
			t.Fatalf("standalone stdout mismatch:\ngot:\n%q\nwant:\n%q", got, want)
		}
	})

	t.Run("robotics_v02_example", func(t *testing.T) {
		stdout, stderr, code, err := runCmd(koraBin, "run", filepath.Join("examples", "robotics_v02.kora"))
		if err != nil {
			t.Fatalf("exec error: %v", err)
		}
		if code != 0 {
			t.Fatalf("expected exit 0, got %d; stderr:\n%s", code, stderr)
		}
		want := strings.Join([]string{
			"avg:",
			"1.25",
			"idle:",
			"0",
			"reading:",
			"1.25",
			"fault:",
			"sensor fault",
			"cmd_enabled:",
			"true",
			"cmd_torque:",
			"0.75",
		}, "\n") + "\n"
		if got := normalizeNewlines(stdout); got != want {
			t.Fatalf("stdout mismatch:\ngot:\n%q\nwant:\n%q", got, want)
		}
	})

	t.Run("v02_happy_paths", func(t *testing.T) {
		cases := []struct {
			name string
			file string
			want string
		}{
			{
				name: "v02_widths_and_casts",
				file: filepath.Join("testdata", "v02_widths_and_casts.kora"),
				want: strings.Join([]string{
					"-128",
					"-120",
					"-32000",
					"100000",
					"-9000000000",
					"42",
					"50",
					"65000",
					"4000000000",
					"18446744073709551615",
					"1.5",
					"0",
					"3.25",
					"7",
					"0.25",
					"-5",
					"-128",
					"42",
					"200",
					"-32000",
					"100000",
					"1.5",
					"3.25",
					"12",
					"255",
					"-128",
					"60000",
					"127",
					"0",
					"-3",
				}, "\n") + "\n",
			},
			{
				name: "v02_structs_arrays",
				file: filepath.Join("testdata", "v02_structs_arrays.kora"),
				want: strings.Join([]string{
					"3.5",
					"1",
					"true",
					"make_val_called",
					"4",
					"7",
					"7",
					"0.5",
					"4.25",
					"true",
				}, "\n") + "\n",
			},
			{
				name: "v02_slices",
				file: filepath.Join("testdata", "v02_slices.kora"),
				want: strings.Join([]string{
					"4",
					"10",
					"2",
					"5",
					"11",
					"12",
					"13",
					"14",
					"6",
					"3",
				}, "\n") + "\n",
			},
			{
				name: "v02_enums_match",
				file: filepath.Join("testdata", "v02_enums_match.kora"),
				want: strings.Join([]string{
					"true",
					"true",
					"false",
					"1",
					"11",
					"-7",
					"42",
					"-1",
					"yes",
					"4",
				}, "\n") + "\n",
			},
			{
				name: "v02_result_try",
				file: filepath.Join("testdata", "v02_result_try.kora"),
				want: strings.Join([]string{
					"ok",
					"12",
					"err",
					"non-positive",
					"ok",
					"12",
					"err",
					"non-positive",
				}, "\n") + "\n",
			},
			{
				name: "v02_friendly_aliases",
				file: filepath.Join("testdata", "v02_friendly_aliases.kora"),
				want: strings.Join([]string{
					"173",
					"33",
					"7",
					"33",
					"200",
					"200",
					"2.5",
					"5",
					"non-positive",
				}, "\n") + "\n",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				stdout, stderr, code, err := runCmd(koraBin, "run", tc.file)
				if err != nil {
					t.Fatalf("exec error: %v", err)
				}
				if code != 0 {
					t.Fatalf("expected exit 0, got %d; stderr:\n%s", code, stderr)
				}
				got := normalizeNewlines(stdout)
				if got != tc.want {
					t.Fatalf("stdout mismatch:\ngot:\n%q\nwant:\n%q", got, tc.want)
				}
				if tc.name == "v02_structs_arrays" {
					if c := strings.Count(got, "make_val_called"); c != 1 {
						t.Fatalf("expected make_val_called exactly once, got %d in %q", c, got)
					}
				}
			})
		}
	})

	t.Run("v02_runtime_traps", func(t *testing.T) {
		cases := []struct {
			name        string
			file        string
			stderrMatch string
		}{
			{
				name:        "v02_trap_u8_underflow",
				file:        filepath.Join("testdata", "v02_trap_u8_underflow.kora"),
				stderrMatch: "underflow",
			},
			{
				name:        "v02_trap_u8_overflow",
				file:        filepath.Join("testdata", "v02_trap_u8_overflow.kora"),
				stderrMatch: "overflow",
			},
			{
				name:        "v02_trap_float_neg_to_u8",
				file:        filepath.Join("testdata", "v02_trap_float_neg_to_u8.kora"),
				stderrMatch: "out of range",
			},
			{
				name:        "v02_trap_float_over_u8",
				file:        filepath.Join("testdata", "v02_trap_float_over_u8.kora"),
				stderrMatch: "out of range",
			},
			{
				name:        "v02_trap_index_oob",
				file:        filepath.Join("testdata", "v02_trap_index_oob.kora"),
				stderrMatch: "index out of bounds",
			},
			{
				name:        "v02_trap_slice_oob",
				file:        filepath.Join("testdata", "v02_trap_slice_oob.kora"),
				stderrMatch: "slice bounds out of range",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				stdout, stderr, code, err := runCmd(koraBin, "run", tc.file)
				if err != nil {
					t.Fatalf("exec error: %v", err)
				}
				if code != 1 {
					t.Fatalf("expected exit 1, got %d; stdout:\n%s\nstderr:\n%s", code, stdout, stderr)
				}
				if !strings.Contains(strings.ToLower(stderr), tc.stderrMatch) {
					t.Fatalf("expected stderr to contain %q, got:\n%s", tc.stderrMatch, stderr)
				}
			})
		}
	})

	t.Run("v02_check_json_errors", func(t *testing.T) {
		cases := []struct {
			name     string
			file     string
			wantLen  int
			wantLine int
			wantCol  int
			wantCode string
		}{
			{
				name:     "v02_err_slice_escape",
				file:     filepath.Join("testdata", "v02_err_slice_escape.kora"),
				wantLen:  1,
				wantLine: 1,
				wantCol:  14,
				wantCode: "E2013",
			},
			{
				name:     "v02_err_exhaustive_match",
				file:     filepath.Join("testdata", "v02_err_exhaustive_match.kora"),
				wantLen:  1,
				wantLine: 9,
				wantCol:  16,
				wantCode: "E2015",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				stdout, stderr, code, err := runCmd(koraBin, "check", "--format=json", tc.file)
				if err != nil {
					t.Fatalf("exec error: %v", err)
				}
				if code != 1 {
					t.Fatalf("expected exit 1, got %d; stdout:\n%s\nstderr:\n%s", code, stdout, stderr)
				}
				var diags []diag.Diagnostic
				if err := json.Unmarshal([]byte(stdout), &diags); err != nil {
					t.Fatalf("stdout is not valid JSON array: %v\nstdout:\n%s", err, stdout)
				}
				if len(diags) != tc.wantLen {
					t.Fatalf("expected %d diagnostic(s), got %d: %+v", tc.wantLen, len(diags), diags)
				}
				d := diags[0]
				if d.Line != tc.wantLine || d.Col != tc.wantCol || d.Code != tc.wantCode || d.Severity != diag.SeverityError {
					t.Fatalf("unexpected diagnostic fields: got %+v, want line=%d col=%d code=%s severity=%s",
						d, tc.wantLine, tc.wantCol, tc.wantCode, diag.SeverityError)
				}
				if strings.TrimSpace(d.Message) == "" {
					t.Fatalf("expected non-empty diagnostic message, got %+v", d)
				}
			})
		}
	})

	t.Run("freestanding_v02_c11_compile", func(t *testing.T) {
		zig := findZig(t)
		tmp := t.TempDir()
		emittedC := filepath.Join(tmp, "freestanding_v02.c")
		outObj := filepath.Join(tmp, "freestanding_v02.o")

		_, stderr, code, err := runCmd(koraBin, "emit-c", filepath.Join("testdata", "v02_freestanding.kora"), "-o", emittedC)
		if err != nil {
			t.Fatalf("exec error: %v", err)
		}
		if code != 0 {
			t.Fatalf("emit-c failed with exit %d; stderr:\n%s", code, stderr)
		}

		_, ccStderr, ccCode, ccErr := runCmd(zig, "cc", "-std=c11", "-DKORA_FREESTANDING", "-Wall", "-Wextra", "-Werror", "-c", emittedC, "-o", outObj)
		if ccErr != nil {
			t.Fatalf("zig cc exec error: %v", ccErr)
		}
		if ccCode != 0 {
			t.Fatalf("freestanding v0.2 compilation failed with exit %d; stderr:\n%s", ccCode, ccStderr)
		}
		info, err := os.Stat(outObj)
		if err != nil || info.Size() == 0 {
			t.Fatalf("expected non-empty object file at %s (err=%v)", outObj, err)
		}
	})
}
