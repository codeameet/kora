package c11

import (
	"fmt"
	"strings"

	"kora/internal/ir"
	"kora/internal/types"
)

// emitStdlibHelpers emits compact, portable ISO C11 helpers for Kora v1.1
// stdlib builtins (math, string queries, CLI args, timing, and file I/O).
// Called only when the lowered module actually uses a v1.1 stdlib builtin.
func (e *emitter) emitStdlibHelpers(mod *ir.Module) {
	if mod == nil || !mod.UsesStdlib {
		return
	}
	b := e.b
	b.WriteString("/* --- Kora v1.1 Practical Stdlib --- */\n")
	b.WriteString("#ifndef KORA_STDLIB_UNUSED\n")
	b.WriteString("#if defined(__clang__) || defined(__GNUC__)\n")
	b.WriteString("#define KORA_STDLIB_FN __attribute__((unused)) static inline\n")
	b.WriteString("#else\n")
	b.WriteString("#define KORA_STDLIB_FN static inline\n")
	b.WriteString("#endif\n")
	b.WriteString("#define KORA_STDLIB_UNUSED 1\n")
	b.WriteString("#endif\n\n")

	// Zero-alloc math helpers (portable; no libm dependency for integer/min/max/abs).
	b.WriteString("KORA_STDLIB_FN int64_t kora_std_abs_i64(int64_t x) {\n")
	b.WriteString("    if (x == INT64_MIN) { kora_trap(\"abs_i64 overflow\"); }\n")
	b.WriteString("    return x < 0 ? -x : x;\n")
	b.WriteString("}\n")
	b.WriteString("KORA_STDLIB_FN int64_t kora_std_min_i64(int64_t a, int64_t b) { return a < b ? a : b; }\n")
	b.WriteString("KORA_STDLIB_FN int64_t kora_std_max_i64(int64_t a, int64_t b) { return a > b ? a : b; }\n")
	b.WriteString("KORA_STDLIB_FN double kora_std_abs_f64(double x) { return x < 0.0 ? -x : x; }\n")
	b.WriteString("KORA_STDLIB_FN double kora_std_min_f64(double a, double b) { return a < b ? a : b; }\n")
	b.WriteString("KORA_STDLIB_FN double kora_std_max_f64(double a, double b) { return a > b ? a : b; }\n")

	// Zero-alloc string query helpers.
	b.WriteString("KORA_STDLIB_FN bool kora_std_str_eq(kora_str a, kora_str b) {\n")
	b.WriteString("    if (a.len != b.len) return false;\n")
	b.WriteString("    for (size_t i = 0; i < a.len; i++) { if (a.data[i] != b.data[i]) return false; }\n")
	b.WriteString("    return true;\n")
	b.WriteString("}\n")
	b.WriteString("KORA_STDLIB_FN bool kora_std_str_starts_with(kora_str s, kora_str p) {\n")
	b.WriteString("    if (p.len > s.len) return false;\n")
	b.WriteString("    for (size_t i = 0; i < p.len; i++) { if (s.data[i] != p.data[i]) return false; }\n")
	b.WriteString("    return true;\n")
	b.WriteString("}\n")
	b.WriteString("KORA_STDLIB_FN bool kora_std_str_ends_with(kora_str s, kora_str suf) {\n")
	b.WriteString("    if (suf.len > s.len) return false;\n")
	b.WriteString("    size_t off = s.len - suf.len;\n")
	b.WriteString("    for (size_t i = 0; i < suf.len; i++) { if (s.data[off + i] != suf.data[i]) return false; }\n")
	b.WriteString("    return true;\n")
	b.WriteString("}\n")
	b.WriteString("KORA_STDLIB_FN bool kora_std_str_contains(kora_str h, kora_str n) {\n")
	b.WriteString("    if (n.len == 0) return true;\n")
	b.WriteString("    if (n.len > h.len) return false;\n")
	b.WriteString("    size_t limit = h.len - n.len;\n")
	b.WriteString("    for (size_t i = 0; i <= limit; i++) {\n")
	b.WriteString("        bool ok = true;\n")
	b.WriteString("        for (size_t j = 0; j < n.len; j++) {\n")
	b.WriteString("            if (h.data[i + j] != n.data[j]) { ok = false; break; }\n")
	b.WriteString("        }\n")
	b.WriteString("        if (ok) return true;\n")
	b.WriteString("    }\n")
	b.WriteString("    return false;\n")
	b.WriteString("}\n")
	b.WriteString("KORA_STDLIB_FN int64_t kora_std_str_index_of(kora_str h, kora_str n) {\n")
	b.WriteString("    if (n.len == 0) return 0;\n")
	b.WriteString("    if (n.len > h.len) return -1;\n")
	b.WriteString("    size_t limit = h.len - n.len;\n")
	b.WriteString("    for (size_t i = 0; i <= limit; i++) {\n")
	b.WriteString("        bool ok = true;\n")
	b.WriteString("        for (size_t j = 0; j < n.len; j++) {\n")
	b.WriteString("            if (h.data[i + j] != n.data[j]) { ok = false; break; }\n")
	b.WriteString("        }\n")
	b.WriteString("        if (ok) return (int64_t)i;\n")
	b.WriteString("    }\n")
	b.WriteString("    return -1;\n")
	b.WriteString("}\n")
	b.WriteString("KORA_STDLIB_FN kora_str kora_std_str_trim(kora_str s) {\n")
	b.WriteString("    size_t lo = 0, hi = s.len;\n")
	b.WriteString("    while (lo < hi) { unsigned char c = (unsigned char)s.data[lo]; if (c == ' ' || c == '\\t' || c == '\\r' || c == '\\n') lo++; else break; }\n")
	b.WriteString("    while (hi > lo) { unsigned char c = (unsigned char)s.data[hi - 1]; if (c == ' ' || c == '\\t' || c == '\\r' || c == '\\n') hi--; else break; }\n")
	b.WriteString("    return (kora_str){ s.data + lo, hi - lo };\n")
	b.WriteString("}\n")
	b.WriteString("KORA_STDLIB_FN kora_str kora_std_str_slice(kora_str s, int64_t start, int64_t end) {\n")
	b.WriteString("    if (start < 0 || end < start || (size_t)end > s.len) { kora_trap(\"str_slice out of bounds\"); }\n")
	b.WriteString("    return (kora_str){ s.data + start, (size_t)(end - start) };\n")
	b.WriteString("}\n")

	// Hosted-only math, CLI args, timing, and file I/O.
	b.WriteString("#ifndef KORA_FREESTANDING\n")
	b.WriteString("#include <math.h>\n")
	b.WriteString("#include <stdio.h>\n")
	b.WriteString("#if defined(_WIN32)\n")
	b.WriteString("#ifndef WIN32_LEAN_AND_MEAN\n")
	b.WriteString("#define WIN32_LEAN_AND_MEAN\n")
	b.WriteString("#endif\n")
	b.WriteString("#include <windows.h>\n")
	b.WriteString("#else\n")
	b.WriteString("#include <time.h>\n")
	b.WriteString("#endif\n\n")

	b.WriteString("KORA_STDLIB_FN double kora_std_sqrt_f64(double x) { return sqrt(x); }\n")
	b.WriteString("KORA_STDLIB_FN double kora_std_floor_f64(double x) { return floor(x); }\n")
	b.WriteString("KORA_STDLIB_FN double kora_std_ceil_f64(double x) { return ceil(x); }\n")
	b.WriteString("KORA_STDLIB_FN double kora_std_sin_f64(double x) { return sin(x); }\n")
	b.WriteString("KORA_STDLIB_FN double kora_std_cos_f64(double x) { return cos(x); }\n")
	b.WriteString("KORA_STDLIB_FN double kora_std_exp_f64(double x) { return exp(x); }\n")
	b.WriteString("KORA_STDLIB_FN double kora_std_ln_f64(double x) { return log(x); }\n")

	b.WriteString("KORA_STDLIB_FN int64_t kora_std_clock_ms(void) {\n")
	b.WriteString("#if defined(_WIN32)\n")
	b.WriteString("    return (int64_t)GetTickCount64();\n")
	b.WriteString("#else\n")
	b.WriteString("    struct timespec ts;\n")
	b.WriteString("    clock_gettime(CLOCK_MONOTONIC, &ts);\n")
	b.WriteString("    return (int64_t)ts.tv_sec * 1000LL + (int64_t)(ts.tv_nsec / 1000000L);\n")
	b.WriteString("#endif\n")
	b.WriteString("}\n")

	if mod.UsesArgs {
		b.WriteString("static int kora_argc = 0;\n")
		b.WriteString("static char **kora_argv = NULL;\n")
		b.WriteString("KORA_STDLIB_FN int64_t kora_std_arg_count(void) { return (int64_t)kora_argc; }\n")
		b.WriteString("KORA_STDLIB_FN kora_str kora_std_arg_get(int64_t i) {\n")
		b.WriteString("    if (i < 0 || i >= (int64_t)kora_argc) { kora_trap(\"arg_get index out of bounds\"); }\n")
		b.WriteString("    const char *s = kora_argv[i];\n")
		b.WriteString("    return (kora_str){ s, strlen(s) };\n")
		b.WriteString("}\n")
	}

	// Emit read_file / write_file / env_get / str_to_i64 / str_to_f64 only when the matching Result type exists.
	resI64 := types.NewResult(types.TypeI64, types.TypeStr)
	if hasResultType(mod, resI64) {
		e.emitTypeDecl(resI64)
		resCT := cType(resI64)
		fmt.Fprintf(b, "KORA_STDLIB_FN %s kora_std_str_to_i64(kora_str s) {\n", resCT)
		fmt.Fprintf(b, "    %s out = {0};\n", resCT)
		b.WriteString("    if (s.len == 0) { out.tag = 1; out.data.err = (kora_str){ \"empty integer string\", 20 }; return out; }\n")
		b.WriteString("    size_t i = 0; bool neg = false;\n")
		b.WriteString("    if (s.data[0] == '-') { neg = true; i = 1; } else if (s.data[0] == '+') { i = 1; }\n")
		b.WriteString("    if (i >= s.len) { out.tag = 1; out.data.err = (kora_str){ \"invalid integer\", 15 }; return out; }\n")
		b.WriteString("    uint64_t acc = 0;\n")
		b.WriteString("    uint64_t limit = neg ? ((uint64_t)INT64_MAX + 1ULL) : (uint64_t)INT64_MAX;\n")
		b.WriteString("    for (; i < s.len; i++) {\n")
		b.WriteString("        unsigned char c = (unsigned char)s.data[i];\n")
		b.WriteString("        if (c < '0' || c > '9') { out.tag = 1; out.data.err = (kora_str){ \"invalid integer\", 15 }; return out; }\n")
		b.WriteString("        uint64_t d = (uint64_t)(c - '0');\n")
		b.WriteString("        if (acc > (limit - d) / 10ULL) { out.tag = 1; out.data.err = (kora_str){ \"integer overflow\", 16 }; return out; }\n")
		b.WriteString("        acc = acc * 10ULL + d;\n")
		b.WriteString("    }\n")
		b.WriteString("    out.tag = 0;\n")
		b.WriteString("    out.data.ok = neg ? (acc == ((uint64_t)INT64_MAX + 1ULL) ? INT64_MIN : -(int64_t)acc) : (int64_t)acc;\n")
		b.WriteString("    return out;\n")
		b.WriteString("}\n")
	}

	resF64 := types.NewResult(types.TypeF64, types.TypeStr)
	if hasResultType(mod, resF64) {
		e.emitTypeDecl(resF64)
		resCT := cType(resF64)
		fmt.Fprintf(b, "KORA_STDLIB_FN %s kora_std_str_to_f64(kora_str s) {\n", resCT)
		fmt.Fprintf(b, "    %s out = {0};\n", resCT)
		b.WriteString("    char *buf = (char *)malloc(s.len + 1);\n")
		b.WriteString("    if (buf == NULL) { kora_trap(\"out of memory\"); }\n")
		b.WriteString("    memcpy(buf, s.data, s.len);\n")
		b.WriteString("    buf[s.len] = '\\0';\n")
		b.WriteString("    char *endp = NULL;\n")
		b.WriteString("    double v = strtod(buf, &endp);\n")
		b.WriteString("    bool ok = (s.len > 0 && endp == buf + s.len);\n")
		b.WriteString("    free(buf);\n")
		b.WriteString("    if (!ok) { out.tag = 1; out.data.err = (kora_str){ \"invalid float\", 13 }; return out; }\n")
		b.WriteString("    out.tag = 0;\n")
		b.WriteString("    out.data.ok = v;\n")
		b.WriteString("    return out;\n")
		b.WriteString("}\n")
	}

	resStr := types.NewResult(types.TypeString, types.TypeStr)
	resBool := types.NewResult(types.TypeBool, types.TypeStr)
	if hasResultType(mod, resStr) {
		e.emitTypeDecl(resStr)
		resCT := cType(resStr)
		b.WriteString("#ifdef KORA_USE_ALLOC\n")
		fmt.Fprintf(b, "KORA_STDLIB_FN %s kora_std_env_get(kora_str name) {\n", resCT)
		fmt.Fprintf(b, "    %s out = {0};\n", resCT)
		b.WriteString("    char *cname = (char *)kora_alloc(name.len + 1);\n")
		b.WriteString("    memcpy(cname, name.data, name.len);\n")
		b.WriteString("    cname[name.len] = '\\0';\n")
		b.WriteString("    const char *val = getenv(cname);\n")
		b.WriteString("    kora_free(cname);\n")
		b.WriteString("    if (val == NULL) {\n")
		b.WriteString("        out.tag = 1;\n")
		b.WriteString("        out.data.err = (kora_str){ \"env var not found\", 17 };\n")
		b.WriteString("        return out;\n")
		b.WriteString("    }\n")
		b.WriteString("    size_t vlen = strlen(val);\n")
		b.WriteString("    char *buf = (char *)kora_alloc(vlen + 1);\n")
		b.WriteString("    memcpy(buf, val, vlen + 1);\n")
		b.WriteString("    out.tag = 0;\n")
		b.WriteString("    out.data.ok = (kora_string){ buf, vlen, vlen + 1, NULL };\n")
		b.WriteString("    return out;\n")
		b.WriteString("}\n")
		fmt.Fprintf(b, "KORA_STDLIB_FN %s kora_std_read_file(kora_str path) {\n", resCT)
		fmt.Fprintf(b, "    %s out = {0};\n", resCT)
		b.WriteString("    char *cpath = (char *)kora_alloc(path.len + 1);\n")
		b.WriteString("    memcpy(cpath, path.data, path.len);\n")
		b.WriteString("    cpath[path.len] = '\\0';\n")
		b.WriteString("    FILE *fp = fopen(cpath, \"rb\");\n")
		b.WriteString("    kora_free(cpath);\n")
		b.WriteString("    if (fp == NULL) {\n")
		b.WriteString("        out.tag = 1;\n")
		b.WriteString("        out.data.err = (kora_str){ \"failed to open file\", 19 };\n")
		b.WriteString("        return out;\n")
		b.WriteString("    }\n")
		b.WriteString("    fseek(fp, 0, SEEK_END);\n")
		b.WriteString("    long sz = ftell(fp);\n")
		b.WriteString("    fseek(fp, 0, SEEK_SET);\n")
		b.WriteString("    if (sz < 0) sz = 0;\n")
		b.WriteString("    char *buf = (char *)kora_alloc((size_t)sz + 1);\n")
		b.WriteString("    size_t n = sz > 0 ? fread(buf, 1, (size_t)sz, fp) : 0;\n")
		b.WriteString("    fclose(fp);\n")
		b.WriteString("    buf[n] = '\\0';\n")
		b.WriteString("    out.tag = 0;\n")
		b.WriteString("    out.data.ok = (kora_string){ buf, n, (size_t)sz + 1, NULL };\n")
		b.WriteString("    return out;\n")
		b.WriteString("}\n")
		b.WriteString("#endif\n")
	}

	if hasResultType(mod, resBool) {
		e.emitTypeDecl(resBool)
		resCT := cType(resBool)
		fmt.Fprintf(b, "KORA_STDLIB_FN %s kora_std_write_file(kora_str path, kora_str content) {\n", resCT)
		fmt.Fprintf(b, "    %s out = {0};\n", resCT)
		b.WriteString("    char *cpath = (char *)malloc(path.len + 1);\n")
		b.WriteString("    if (cpath == NULL) { kora_trap(\"out of memory\"); }\n")
		b.WriteString("    memcpy(cpath, path.data, path.len);\n")
		b.WriteString("    cpath[path.len] = '\\0';\n")
		b.WriteString("    FILE *fp = fopen(cpath, \"wb\");\n")
		b.WriteString("    free(cpath);\n")
		b.WriteString("    if (fp == NULL) {\n")
		b.WriteString("        out.tag = 1;\n")
		b.WriteString("        out.data.err = (kora_str){ \"failed to open file for write\", 29 };\n")
		b.WriteString("        return out;\n")
		b.WriteString("    }\n")
		b.WriteString("    size_t written = content.len > 0 ? fwrite(content.data, 1, content.len, fp) : 0;\n")
		b.WriteString("    fclose(fp);\n")
		b.WriteString("    if (written != content.len) {\n")
		b.WriteString("        out.tag = 1;\n")
		b.WriteString("        out.data.err = (kora_str){ \"failed to write all bytes\", 25 };\n")
		b.WriteString("        return out;\n")
		b.WriteString("    }\n")
		b.WriteString("    out.tag = 0;\n")
		b.WriteString("    out.data.ok = true;\n")
		b.WriteString("    return out;\n")
		b.WriteString("}\n")
	}
	b.WriteString("#endif /* !KORA_FREESTANDING */\n\n")
}

func hasResultType(mod *ir.Module, want *types.Type) bool {
	if mod == nil {
		return false
	}
	for _, fn := range mod.Funcs {
		if fn == nil {
			continue
		}
		if fn.Return != nil && fn.Return.Equal(want) {
			return true
		}
		for _, loc := range fn.Locals {
			if loc.Type != nil && loc.Type.Equal(want) {
				return true
			}
		}
		if fn.Body != nil && blockHasStdlibCall(fn.Body, want) {
			return true
		}
	}
	return false
}

func blockHasStdlibCall(blk *ir.Block, want *types.Type) bool {
	if blk == nil {
		return false
	}
	for _, st := range blk.Stmts {
		switch s := st.(type) {
		case *ir.AssignStmt:
			if s.Value.Op == ir.OpStdlib && s.Value.Type != nil && s.Value.Type.Equal(want) {
				return true
			}
		case *ir.IfStmt:
			if blockHasStdlibCall(s.Then, want) || blockHasStdlibCall(s.Else, want) {
				return true
			}
		case *ir.WhileStmt:
			if blockHasStdlibCall(s.CondBlock, want) || blockHasStdlibCall(s.Body, want) {
				return true
			}
		case *ir.Block:
			if blockHasStdlibCall(s, want) {
				return true
			}
		}
	}
	return false
}

func (e *emitter) emitStdlibExpr(v ir.Value) {
	var args []string
	for _, a := range v.Args {
		args = append(args, e.tempExpr(a))
	}
	fmt.Fprintf(e.b, "kora_std_%s(%s)", v.Callee, strings.Join(args, ", "))
}
