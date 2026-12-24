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
		cSrc, err := os.ReadFile(emittedC)
		if err != nil {
			t.Fatalf("read emitted C: %v", err)
		}
		if strings.Contains(string(cSrc), "#define KORA_USE_ALLOC") {
			t.Fatalf("expected freestanding v0.2 C output NOT to define KORA_USE_ALLOC")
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

	t.Run("robotics_v03_example", func(t *testing.T) {
		stdout, stderr, code, err := runCmd(koraBin, "run", filepath.Join("examples", "robotics_v03.kora"))
		if err != nil {
			t.Fatalf("exec error: %v", err)
		}
		if code != 0 {
			t.Fatalf("expected exit 0, got %d; stderr:\n%s", code, stderr)
		}
		want := strings.Join([]string{
			"ticks:",
			"1000",
			"ok_ticks:",
			"1000",
			"zero_used_ticks:",
			"1000",
			"arena_cap:",
			"4096",
			"arena_used:",
			"0",
			"peak_cmds_len:",
			"1",
			"last_torque:",
			"1.75",
			"last_log_bytes:",
			"7",
			"summary_bytes:",
			"8",
		}, "\n") + "\n"
		if got := normalizeNewlines(stdout); got != want {
			t.Fatalf("stdout mismatch:\ngot:\n%q\nwant:\n%q", got, want)
		}
	})

	t.Run("v03_happy_paths", func(t *testing.T) {
		cases := []struct {
			name string
			file string
			want string
		}{
			{
				name: "v03_pass_modes",
				file: filepath.Join("testdata", "v03_pass_modes.kora"),
				want: strings.Join([]string{
					"42",
					"3",
					"15",
					"4",
					"300",
					"kora-v03",
					"2",
					"8",
				}, "\n") + "\n",
			},
			{
				name: "v03_moves_and_drops",
				file: filepath.Join("testdata", "v03_moves_and_drops.kora"),
				want: strings.Join([]string{
					"5",
					"reborn",
					"reborn!",
					"4",
					"after-if",
					"20",
					"boom",
					"live-local",
				}, "\n") + "\n",
			},
			{
				name: "v03_lists",
				file: filepath.Join("testdata", "v03_lists.kora"),
				want: strings.Join([]string{
					"0",
					"0",
					"list is empty",
					"4",
					"30",
					"100",
					"50",
					"40",
					"3",
					"0",
					"77",
					"alpha-1",
					"4",
					"gamma",
					"3",
					"3",
					"1",
					"1",
					"2",
				}, "\n") + "\n",
			},
			{
				name: "v03_strings",
				file: filepath.Join("testdata", "v03_strings.kora"),
				want: strings.Join([]string{
					"0",
					"0",
					"true",
					"hi",
					"hi there",
					"8",
					"true",
					"true",
					"0",
					"true",
					"3",
					"true",
					"false",
					"true",
					"ok",
				}, "\n") + "\n",
			},
			{
				name: "v03_arenas",
				file: filepath.Join("testdata", "v03_arenas.kora"),
				want: strings.Join([]string{
					"0",
					"0",
					"4096",
					"0",
					"1000",
					"0",
					"true",
					"0",
					"0",
					"0",
					"2",
					"10",
					"20",
					"start-mid",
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
			})
		}
	})

	t.Run("v03_runtime_traps", func(t *testing.T) {
		cases := []struct {
			name        string
			file        string
			stderrMatch string
		}{
			{
				name:        "v03_trap_list_oob",
				file:        filepath.Join("testdata", "v03_trap_list_oob.kora"),
				stderrMatch: "index out of bounds",
			},
			{
				name:        "v03_trap_arena_oom",
				file:        filepath.Join("testdata", "v03_trap_arena_oom.kora"),
				stderrMatch: "arena out of memory",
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

	t.Run("v03_check_json_errors", func(t *testing.T) {
		cases := []struct {
			name     string
			file     string
			wantLen  int
			wantLine int
			wantCol  int
			wantCode string
		}{
			{
				name:     "v03_err_exclusivity",
				file:     filepath.Join("testdata", "v03_err_exclusivity.kora"),
				wantLen:  1,
				wantLine: 3,
				wantCol:  17,
				wantCode: "E2018",
			},
			{
				name:     "v03_err_use_after_move",
				file:     filepath.Join("testdata", "v03_err_use_after_move.kora"),
				wantLen:  1,
				wantLine: 8,
				wantCol:  13,
				wantCode: "E2017",
			},
			{
				name:     "v03_err_arena_escape",
				file:     filepath.Join("testdata", "v03_err_arena_escape.kora"),
				wantLen:  1,
				wantLine: 9,
				wantCol:  9,
				wantCode: "E2019",
			},
			{
				name:     "v03_err_try_move",
				file:     filepath.Join("testdata", "v03_err_try_move.kora"),
				wantLen:  1,
				wantLine: 2,
				wantCol:  13,
				wantCode: "E2017",
			},
			{
				name:     "v03_err_list_slice_pin",
				file:     filepath.Join("testdata", "v03_err_list_slice_pin.kora"),
				wantLen:  1,
				wantLine: 5,
				wantCol:  10,
				wantCode: "E2018",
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

	t.Run("freestanding_v03_arena_c11_compile", func(t *testing.T) {
		zig := findZig(t)
		tmp := t.TempDir()
		emittedC := filepath.Join(tmp, "freestanding_v03.c")
		outObj := filepath.Join(tmp, "freestanding_v03.o")

		_, stderr, code, err := runCmd(koraBin, "emit-c", filepath.Join("testdata", "v03_freestanding_arena.kora"), "-o", emittedC)
		if err != nil {
			t.Fatalf("exec error: %v", err)
		}
		if code != 0 {
			t.Fatalf("emit-c failed with exit %d; stderr:\n%s", code, stderr)
		}
		cSrc, err := os.ReadFile(emittedC)
		if err != nil {
			t.Fatalf("read emitted C: %v", err)
		}
		if !strings.Contains(string(cSrc), "#define KORA_USE_ALLOC") {
			t.Fatalf("expected freestanding v0.3 arena C output to define KORA_USE_ALLOC")
		}

		_, ccStderr, ccCode, ccErr := runCmd(zig, "cc", "-std=c11", "-DKORA_FREESTANDING", "-Wall", "-Wextra", "-Werror", "-c", emittedC, "-o", outObj)
		if ccErr != nil {
			t.Fatalf("zig cc exec error: %v", ccErr)
		}
		if ccCode != 0 {
			t.Fatalf("freestanding v0.3 compilation failed with exit %d; stderr:\n%s", ccCode, ccStderr)
		}
		info, err := os.Stat(outObj)
		if err != nil || info.Size() == 0 {
			t.Fatalf("expected non-empty object file at %s (err=%v)", outObj, err)
		}
	})

	t.Run("v04_happy_paths", func(t *testing.T) {
		cases := []struct {
			name string
			file string
			want string
		}{
			{
				name: "v04_literals_bitwise",
				file: filepath.Join("testdata", "v04_literals_bitwise.kora"),
				want: strings.Join([]string{
					"10",
					"65280",
					"2571",
					"165",
					"15",
					"1000000",
					"-128",
					"4",
					"240",
					"48",
					"-4",
					"-8",
					"-128",
					"1",
					"0",
				}, "\n") + "\n",
			},
			{
				name: "v04_dsp_math",
				file: filepath.Join("testdata", "v04_dsp_math.kora"),
				want: strings.Join([]string{
					"4",
					"251",
					"144",
					"255",
					"0",
					"255",
					"127",
					"-128",
					"-128",
					"-128",
					"-128",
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
				if got := normalizeNewlines(stdout); got != tc.want {
					t.Fatalf("stdout mismatch:\ngot:\n%q\nwant:\n%q", got, tc.want)
				}
			})
		}
	})

	t.Run("v04_ffi_mmio_linked", func(t *testing.T) {
		koraFile := filepath.Join("testdata", "v04_ffi_mmio.kora")
		halFile := filepath.Join("testdata", "sim_hal.c")
		stdout, stderr, code, err := runCmd(koraBin, "run", koraFile, "--link="+halFile)
		if err != nil {
			t.Fatalf("exec error: %v", err)
		}
		if code != 0 {
			t.Fatalf("expected exit 0, got %d; stderr:\n%s", code, stderr)
		}
		// 0xCAFE1234 = 3405648436
		want := "3405648436\n42\n8\n"
		if got := normalizeNewlines(stdout); got != want {
			t.Fatalf("stdout mismatch:\ngot:\n%q\nwant:\n%q", got, want)
		}
	})

	t.Run("v04_runtime_traps", func(t *testing.T) {
		cases := []struct {
			name        string
			file        string
			stderrMatch string
		}{
			{
				name:        "v04_trap_shift_oob",
				file:        filepath.Join("testdata", "v04_trap_shift_oob.kora"),
				stderrMatch: "shift",
			},
			{
				name:        "v04_trap_shift_neg",
				file:        filepath.Join("testdata", "v04_trap_shift_neg.kora"),
				stderrMatch: "shift",
			},
			{
				name:        "v04_trap_mmio_null",
				file:        filepath.Join("testdata", "v04_trap_mmio_null.kora"),
				stderrMatch: "null mmio",
			},
			{
				name:        "v04_trap_mmio_unaligned",
				file:        filepath.Join("testdata", "v04_trap_mmio_unaligned.kora"),
				stderrMatch: "unaligned mmio",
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

	t.Run("v04_check_json_errors", func(t *testing.T) {
		cases := []struct {
			name     string
			file     string
			wantCode string
		}{
			{
				name:     "v04_err_no_heap_alloc",
				file:     filepath.Join("testdata", "v04_err_no_heap_alloc.kora"),
				wantCode: "E2020",
			},
			{
				name:     "v04_err_no_heap_call",
				file:     filepath.Join("testdata", "v04_err_no_heap_call.kora"),
				wantCode: "E2020",
			},
			{
				name:     "v04_err_extern_str_return",
				file:     filepath.Join("testdata", "v04_err_extern_str_return.kora"),
				wantCode: "",
			},
			{
				name:     "v04_err_hex_invalid",
				file:     filepath.Join("testdata", "v04_err_hex_invalid.kora"),
				wantCode: "E1005",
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
				if len(diags) == 0 {
					t.Fatalf("expected at least 1 diagnostic, got none")
				}
				if tc.wantCode != "" {
					found := false
					for _, d := range diags {
						if d.Code == tc.wantCode {
							found = true
							break
						}
					}
					if !found {
						t.Fatalf("expected diagnostic code %s, got %+v", tc.wantCode, diags)
					}
				}
			})
		}
	})

	t.Run("v04_firmware_cross_compile", func(t *testing.T) {
		fwPath := filepath.Join("examples", "firmware_v04.kora")
		tmp := t.TempDir()

		// Verify freestanding check passes.
		stdout, stderr, code, err := runCmd(koraBin, "check", "--freestanding", fwPath)
		if err != nil || code != 0 {
			t.Fatalf("kora check --freestanding failed (code=%d, err=%v): stdout=%s stderr=%s", code, err, stdout, stderr)
		}

		// Verify emitted C contains no KORA_USE_ALLOC.
		emittedC := filepath.Join(tmp, "firmware_v04.c")
		if _, stderr, code, err := runCmd(koraBin, "emit-c", "--freestanding", "-o", emittedC, fwPath); err != nil || code != 0 {
			t.Fatalf("emit-c --freestanding failed (code=%d, err=%v): %s", code, err, stderr)
		}
		cBytes, err := os.ReadFile(emittedC)
		if err != nil {
			t.Fatalf("read emitted C: %v", err)
		}
		if strings.Contains(string(cBytes), "#define KORA_USE_ALLOC") {
			t.Fatalf("firmware_v04.kora must not define KORA_USE_ALLOC")
		}

		for _, tc := range []struct {
			target  string
			outName string
			extra   []string
		}{
			{target: "arm-none-eabi", outName: "firmware_arm.o"},
			{target: "riscv32", outName: "firmware_rv32.o"},
			{target: "linux-arm64", outName: "firmware_arm64.o", extra: []string{"--freestanding"}},
		} {
			outPath := filepath.Join(tmp, tc.outName)
			args := append([]string{"build", "--target=" + tc.target}, tc.extra...)
			args = append(args, "-o", outPath, fwPath)
			if _, stderr, code, err := runCmd(koraBin, args...); err != nil || code != 0 {
				t.Fatalf("kora build %v failed (code=%d, err=%v): %s", args, code, err, stderr)
			}
			data, err := os.ReadFile(outPath)
			if err != nil || len(data) < 4 || string(data[:4]) != "\x7fELF" {
				t.Fatalf("expected valid ELF output for %s at %s (len=%d, err=%v)", tc.target, outPath, len(data), err)
			}
		}
	})

	t.Run("v04_freestanding_multi_object_link", func(t *testing.T) {
		zig := findZig(t)
		tmp := t.TempDir()
		fileA := filepath.Join("testdata", "v04_freestanding_a.kora")
		fileB := filepath.Join("testdata", "v04_freestanding_b.kora")

		for _, tc := range []struct {
			target string
			triple string
		}{
			{target: "arm-none-eabi", triple: "thumb-freestanding-none"},
			{target: "riscv32", triple: "riscv32-freestanding-none"},
		} {
			objA := filepath.Join(tmp, tc.target+"_a.o")
			objB := filepath.Join(tmp, tc.target+"_b.o")
			outElf := filepath.Join(tmp, tc.target+"_linked.elf")

			if _, stderr, code, err := runCmd(koraBin, "build", "--target="+tc.target, "-o", objA, fileA); err != nil || code != 0 {
				t.Fatalf("build A (%s) failed (code=%d, err=%v): %s", tc.target, code, err, stderr)
			}
			if _, stderr, code, err := runCmd(koraBin, "build", "--target="+tc.target, "-o", objB, fileB); err != nil || code != 0 {
				t.Fatalf("build B (%s) failed (code=%d, err=%v): %s", tc.target, code, err, stderr)
			}

			_, ccStderr, ccCode, ccErr := runCmd(zig, "cc", "-target", tc.triple, "-nostdlib", "-Wl,--no-entry", "-o", outElf, objA, objB)
			if ccErr != nil || ccCode != 0 {
				t.Fatalf("linking %s objects failed (code=%d, err=%v): %s", tc.target, ccCode, ccErr, ccStderr)
			}
			data, err := os.ReadFile(outElf)
			if err != nil || len(data) < 4 || string(data[:4]) != "\x7fELF" {
				t.Fatalf("expected valid linked ELF for %s (len=%d, err=%v)", tc.target, len(data), err)
			}
		}
	})

	t.Run("v05_project_manifest", func(t *testing.T) {
		projDir := filepath.Join("examples", "project_v05")
		runInDir := func(args ...string) (string, string, int) {
			cmd := exec.Command(koraBin, args...)
			cmd.Dir = projDir
			var outBuf, errBuf bytes.Buffer
			cmd.Stdout = &outBuf
			cmd.Stderr = &errBuf
			err := cmd.Run()
			code := 0
			if err != nil {
				var exitErr *exec.ExitError
				if errors.As(err, &exitErr) {
					code = exitErr.ExitCode()
				} else {
					t.Fatalf("exec %v failed: %v", args, err)
				}
			}
			return normalizeNewlines(outBuf.String()), errBuf.String(), code
		}

		// Zero-arg check, run, and test driven by kora.toml.
		if _, stderr, code := runInDir("check"); code != 0 {
			t.Fatalf("kora check (manifest) failed (code=%d): %s", code, stderr)
		}
		stdout, stderr, code := runInDir("run")
		if code != 0 {
			t.Fatalf("kora run (manifest) failed (code=%d): %s", code, stderr)
		}
		if stdout != "4\n6\n25\n" {
			t.Fatalf("kora run (manifest) stdout = %q, want %q", stdout, "4\n6\n25\n")
		}
		testOut, testErr, testCode := runInDir("test", "--format=json")
		if testCode != 0 {
			t.Fatalf("kora test --format=json failed (code=%d): stdout=%s stderr=%s", testCode, testOut, testErr)
		}
		var results []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
		}
		if err := json.Unmarshal([]byte(testOut), &results); err != nil {
			t.Fatalf("invalid test JSON: %v\n%s", err, testOut)
		}
		if len(results) != 2 || results[0].Status != "PASS" || results[1].Status != "PASS" {
			t.Fatalf("unexpected test results: %+v", results)
		}
	})

	t.Run("v05_fmt_check_and_write", func(t *testing.T) {
		dir := t.TempDir()
		f := filepath.Join(dir, "messy.kora")
		if err := os.WriteFile(f, []byte("fn   main(){\nlet x:i64=1\nprintln(x)\n}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, _, code, err := runCmd(koraBin, "fmt", "--check", f); err != nil || code != 1 {
			t.Fatalf("expected fmt --check to fail on messy file (code=%d, err=%v)", code, err)
		}
		if _, stderr, code, err := runCmd(koraBin, "fmt", "-w", f); err != nil || code != 0 {
			t.Fatalf("fmt -w failed (code=%d, err=%v): %s", code, err, stderr)
		}
		if _, stderr, code, err := runCmd(koraBin, "fmt", "--check", f); err != nil || code != 0 {
			t.Fatalf("expected fmt --check to pass after -w (code=%d, err=%v): %s", code, err, stderr)
		}
	})

	t.Run("v05_test_runner_failure", func(t *testing.T) {
		dir := t.TempDir()
		f := filepath.Join(dir, "fail_test.kora")
		src := "@test\nfn test_pass() {\n    assert_eq(2 + 2, 4)\n}\n\n@test\nfn test_fail() {\n    assert_eq(2 + 2, 5)\n}\n"
		if err := os.WriteFile(f, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		stdout, stderr, code, err := runCmd(koraBin, "test", f)
		if err != nil {
			t.Fatalf("exec error: %v", err)
		}
		if code != 1 {
			t.Fatalf("expected exit 1 on failing test, got %d; stdout=%s stderr=%s", code, stdout, stderr)
		}
		if !strings.Contains(stdout, "PASS") || !strings.Contains(stdout, "FAIL") || !strings.Contains(stdout, "1 passed, 1 failed") {
			t.Fatalf("unexpected kora test output:\n%s", stdout)
		}
	})

	t.Run("v05b_sort", func(t *testing.T) {
		stdout, stderr, code, err := runCmd(koraBin, "run", filepath.Join("testdata", "v05b_sort.kora"))
		if err != nil {
			t.Fatalf("exec error: %v", err)
		}
		if code != 0 {
			t.Fatalf("expected exit 0, got %d; stderr:\n%s", code, stderr)
		}
		want := "-3\n0\n7\n19\n42\n-1.25\n2\n3.5\n9\n"
		if got := normalizeNewlines(stdout); got != want {
			t.Fatalf("stdout mismatch:\ngot:\n%q\nwant:\n%q", got, want)
		}
	})

	t.Run("v05b_deque_and_map", func(t *testing.T) {
		cases := []struct {
			name string
			file string
			want string
		}{
			{
				name: "deque",
				file: filepath.Join("testdata", "v05b_deque.kora"),
				want: "4\n14\n1\n109\n0\ndeque is empty\n",
			},
			{
				name: "map",
				file: filepath.Join("testdata", "v05b_map.kora"),
				want: "2\ntrue\nfalse\n42\nkey not found\ntrue\nfalse\n1\n40\n78\n0\n",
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
				if got := normalizeNewlines(stdout); got != tc.want {
					t.Fatalf("stdout mismatch:\ngot:\n%q\nwant:\n%q", got, tc.want)
				}
			})
		}
	})

	t.Run("v05c_spawn_join", func(t *testing.T) {
		stdout, stderr, code, err := runCmd(koraBin, "run", filepath.Join("testdata", "v05c_spawn_join.kora"))
		if err != nil {
			t.Fatalf("exec error: %v", err)
		}
		if code != 0 {
			t.Fatalf("expected exit 0, got %d; stderr:\n%s", code, stderr)
		}
		want := "5050\n100\ndone\n"
		if got := normalizeNewlines(stdout); got != want {
			t.Fatalf("stdout mismatch:\ngot:\n%q\nwant:\n%q", got, want)
		}
	})

	t.Run("v10_ai_and_compute", func(t *testing.T) {
		cases := []struct {
			name string
			file string
			want string
		}{
			{
				name: "v10_contracts",
				file: filepath.Join("testdata", "v10_contracts.kora"),
				want: "10\n0\n4.5\n42\n",
			},
			{
				name: "v10_tensor_simd",
				file: filepath.Join("testdata", "v10_tensor_simd.kora"),
				want: "2\n2\n4\n3\n10\n6\n12\n19\n22\n43\n50\n20\n3\n0\n7.5\n2\n70\n0\n",
			},
			{
				name: "v10_ai_example",
				file: filepath.Join("examples", "ai_v10.kora"),
				want: "0\n4.5\n8.5\n",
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
				if got := normalizeNewlines(stdout); got != tc.want {
					t.Fatalf("stdout mismatch:\ngot:\n%q\nwant:\n%q", got, tc.want)
				}
			})
		}

		t.Run("v10_trap_requires", func(t *testing.T) {
			stdout, stderr, code, err := runCmd(koraBin, "run", filepath.Join("testdata", "v10_trap_requires.kora"))
			if err != nil {
				t.Fatalf("exec error: %v", err)
			}
			if code != 1 {
				t.Fatalf("expected exit 1, got %d; stdout:\n%s\nstderr:\n%s", code, stdout, stderr)
			}
			if !strings.Contains(stderr, "requires contract violated") {
				t.Fatalf("expected contract violation message, got:\n%s", stderr)
			}
		})

		t.Run("v10_emit_mlir", func(t *testing.T) {
			stdout, stderr, code, err := runCmd(koraBin, "emit-mlir", filepath.Join("testdata", "v10_tensor_simd.kora"))
			if err != nil {
				t.Fatalf("exec error: %v", err)
			}
			if code != 0 {
				t.Fatalf("expected exit 0, got %d; stderr:\n%s", code, stderr)
			}
			for _, want := range []string{"kora.kernel = true", "tensor.empty", "linalg.matmul"} {
				if !strings.Contains(stdout, want) {
					t.Fatalf("emit-mlir output missing %q:\n%s", want, stdout)
				}
			}
		})
	})

	t.Run("v11_stdlib", func(t *testing.T) {
		defer os.Remove("kora_v11_tmp.txt")
		stdout, stderr, code, err := runCmd(koraBin, "run", filepath.Join("testdata", "v11_stdlib.kora"))
		if err != nil {
			t.Fatalf("exec error: %v", err)
		}
		if code != 0 {
			t.Fatalf("expected exit 0, got %d; stderr:\n%s", code, stderr)
		}
		want := "42\n3\n7\n2.5\n3\n3\n4\ntrue\nfalse\ntrue\ntrue\ntrue\nfalse\ntrue\ntrue\ntrue\n15\n"
		if got := normalizeNewlines(stdout); got != want {
			t.Fatalf("stdout mismatch:\ngot:\n%q\nwant:\n%q", got, want)
		}
	})

	t.Run("v12_mlp_activations", func(t *testing.T) {
		stdout, stderr, code, err := runCmd(koraBin, "run", filepath.Join("examples", "mlp_v12.kora"))
		if err != nil {
			t.Fatalf("exec error: %v", err)
		}
		if code != 0 {
			t.Fatalf("expected exit 0, got %d; stderr:\n%s", code, stderr)
		}
		want := "0\ntrue\n0.5\n0\n"
		if got := normalizeNewlines(stdout); got != want {
			t.Fatalf("stdout mismatch:\ngot:\n%q\nwant:\n%q", got, want)
		}
	})

	t.Run("v13_env_strings", func(t *testing.T) {
		stdout, stderr, code, err := runCmd(koraBin, "run", filepath.Join("testdata", "v13_env_strings.kora"))
		if err != nil {
			t.Fatalf("exec error: %v", err)
		}
		if code != 0 {
			t.Fatalf("expected exit 0, got %d; stderr:\n%s", code, stderr)
		}
		want := "6\n-1\nkora\nkora\n-12345\ninvalid integer\n3.5\nenv var not found\ntrue\n"
		if got := normalizeNewlines(stdout); got != want {
			t.Fatalf("stdout mismatch:\ngot:\n%q\nwant:\n%q", got, want)
		}
	})
}
