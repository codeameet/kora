package c11

import (
	"fmt"

	"kora/internal/types"
)

func tensorHelperPrefix(t *types.Type) string {
	return "kora_tensor_" + t.Elem.Key()
}

// emitTensorHelpers emits portable ISO C11 SIMD-friendly helpers for a Tensor<T>
// element type. Helpers are emitted static inline / static unused-safe and gated
// on KORA_USE_ALLOC for allocating ops.
func (e *emitter) emitTensorHelpers(t *types.Type) {
	if t == nil || t.Kind != types.Tensor || t.Elem == nil {
		return
	}
	ct := cType(t)
	et := cType(t.Elem)
	pfx := tensorHelperPrefix(t)

	// Guard against duplicate emission when both fwd and def paths visit Tensor<T>.
	guard := "helper_" + pfx
	if e.emittedTypes[guard] {
		return
	}
	e.emittedTypes[guard] = true

	zero := "0"
	if t.Elem.IsFloat() {
		zero = "0.0"
	}

	fmt.Fprintf(e.b, "\n#ifndef KORA_SIMD_LOOP\n#if defined(__clang__)\n#define KORA_SIMD_LOOP _Pragma(\"clang loop vectorize(enable)\")\n#elif defined(__GNUC__)\n#define KORA_SIMD_LOOP _Pragma(\"GCC ivdep\")\n#else\n#define KORA_SIMD_LOOP\n#endif\n#endif\n")
	fmt.Fprintf(e.b, "#ifndef KORA_TENSOR_FN\n#if defined(__clang__) || defined(__GNUC__)\n#define KORA_TENSOR_FN __attribute__((unused)) static inline\n#else\n#define KORA_TENSOR_FN static inline\n#endif\n#endif\n")

	// Bounds-checked get/set/fill/dot/sum/argmax (zero-alloc, usable in @kernel).
	fmt.Fprintf(e.b, "KORA_TENSOR_FN %s %s_get(const %s *t, int64_t r, int64_t c) {\n", et, pfx, ct)
	e.b.WriteString("    if (r < 0 || r >= t->rows || c < 0 || c >= t->cols) { kora_trap(\"tensor index out of bounds\"); }\n")
	e.b.WriteString("    return t->data[r * t->cols + c];\n")
	e.b.WriteString("}\n")

	fmt.Fprintf(e.b, "KORA_TENSOR_FN void %s_set(%s *t, int64_t r, int64_t c, %s val) {\n", pfx, ct, et)
	e.b.WriteString("    if (r < 0 || r >= t->rows || c < 0 || c >= t->cols) { kora_trap(\"tensor index out of bounds\"); }\n")
	e.b.WriteString("    t->data[r * t->cols + c] = val;\n")
	e.b.WriteString("}\n")

	fmt.Fprintf(e.b, "KORA_TENSOR_FN void %s_fill(%s *t, %s val) {\n", pfx, ct, et)
	fmt.Fprintf(e.b, "    %s * restrict d = t->data;\n", et)
	e.b.WriteString("    int64_t n = t->len;\n")
	e.b.WriteString("    KORA_SIMD_LOOP\n")
	e.b.WriteString("    for (int64_t i = 0; i < n; i++) { d[i] = val; }\n")
	e.b.WriteString("}\n")

	fmt.Fprintf(e.b, "KORA_TENSOR_FN %s %s_dot(const %s *a, const %s *b) {\n", et, pfx, ct, ct)
	e.b.WriteString("    if (a->len != b->len) { kora_trap(\"tensor_dot shape mismatch\"); }\n")
	fmt.Fprintf(e.b, "    const %s * restrict ad = a->data;\n", et)
	fmt.Fprintf(e.b, "    const %s * restrict bd = b->data;\n", et)
	fmt.Fprintf(e.b, "    %s acc = (%s)%s;\n", et, et, zero)
	e.b.WriteString("    int64_t n = a->len;\n")
	e.b.WriteString("    KORA_SIMD_LOOP\n")
	fmt.Fprintf(e.b, "    for (int64_t i = 0; i < n; i++) { acc = (%s)(acc + (%s)(ad[i] * bd[i])); }\n", et, et)
	e.b.WriteString("    return acc;\n")
	e.b.WriteString("}\n")

	fmt.Fprintf(e.b, "KORA_TENSOR_FN %s %s_sum(const %s *a) {\n", et, pfx, ct)
	fmt.Fprintf(e.b, "    const %s * restrict ad = a->data;\n", et)
	fmt.Fprintf(e.b, "    %s acc = (%s)%s;\n", et, et, zero)
	e.b.WriteString("    int64_t n = a->len;\n")
	e.b.WriteString("    KORA_SIMD_LOOP\n")
	fmt.Fprintf(e.b, "    for (int64_t i = 0; i < n; i++) { acc = (%s)(acc + ad[i]); }\n", et)
	e.b.WriteString("    return acc;\n")
	e.b.WriteString("}\n")

	fmt.Fprintf(e.b, "KORA_TENSOR_FN int64_t %s_argmax(const %s *a) {\n", pfx, ct)
	e.b.WriteString("    if (a->len <= 0) { kora_trap(\"tensor_argmax on empty tensor\"); }\n")
	e.b.WriteString("    int64_t best = 0;\n")
	fmt.Fprintf(e.b, "    %s best_val = a->data[0];\n", et)
	e.b.WriteString("    for (int64_t i = 1; i < a->len; i++) {\n")
	e.b.WriteString("        if (a->data[i] > best_val) { best_val = a->data[i]; best = i; }\n")
	e.b.WriteString("    }\n")
	e.b.WriteString("    return best;\n")
	e.b.WriteString("}\n")

	// Allocating ops (gated by KORA_USE_ALLOC).
	e.b.WriteString("#ifdef KORA_USE_ALLOC\n")
	fmt.Fprintf(e.b, "KORA_TENSOR_FN %s %s_new(int64_t rows, int64_t cols, kora_arena *arena) {\n", ct, pfx)
	e.b.WriteString("    if (rows <= 0 || cols <= 0) { kora_trap(\"tensor dimensions must be positive\"); }\n")
	e.b.WriteString("    int64_t len = rows * cols;\n")
	fmt.Fprintf(e.b, "    size_t bytes = (size_t)len * sizeof(%s);\n", et)
	fmt.Fprintf(e.b, "    %s *data = NULL;\n", et)
	e.b.WriteString("    if (arena != NULL) {\n")
	fmt.Fprintf(e.b, "        data = (%s *)kora_arena_alloc_bytes(arena, bytes);\n", et)
	e.b.WriteString("    } else {\n")
	fmt.Fprintf(e.b, "        data = (%s *)kora_alloc(bytes);\n", et)
	e.b.WriteString("    }\n")
	e.b.WriteString("    memset(data, 0, bytes);\n")
	fmt.Fprintf(e.b, "    return (%s){ data, rows, cols, len, arena };\n", ct)
	e.b.WriteString("}\n")

	for _, op := range []struct {
		name string
		sym  string
	}{
		{"add", "+"},
		{"sub", "-"},
		{"mul", "*"},
	} {
		fmt.Fprintf(e.b, "KORA_TENSOR_FN %s %s_%s(const %s *a, const %s *b) {\n", ct, pfx, op.name, ct, ct)
		fmt.Fprintf(e.b, "    if (a->rows != b->rows || a->cols != b->cols) { kora_trap(\"tensor_%s shape mismatch\"); }\n", op.name)
		fmt.Fprintf(e.b, "    %s out = %s_new(a->rows, a->cols, NULL);\n", ct, pfx)
		fmt.Fprintf(e.b, "    const %s * restrict ad = a->data;\n", et)
		fmt.Fprintf(e.b, "    const %s * restrict bd = b->data;\n", et)
		fmt.Fprintf(e.b, "    %s * restrict od = out.data;\n", et)
		e.b.WriteString("    int64_t n = a->len;\n")
		e.b.WriteString("    KORA_SIMD_LOOP\n")
		fmt.Fprintf(e.b, "    for (int64_t i = 0; i < n; i++) { od[i] = (%s)(ad[i] %s bd[i]); }\n", et, op.sym)
		e.b.WriteString("    return out;\n")
		e.b.WriteString("}\n")
	}

	fmt.Fprintf(e.b, "KORA_TENSOR_FN %s %s_scale(const %s *a, %s s) {\n", ct, pfx, ct, et)
	fmt.Fprintf(e.b, "    %s out = %s_new(a->rows, a->cols, NULL);\n", ct, pfx)
	fmt.Fprintf(e.b, "    const %s * restrict ad = a->data;\n", et)
	fmt.Fprintf(e.b, "    %s * restrict od = out.data;\n", et)
	e.b.WriteString("    int64_t n = a->len;\n")
	e.b.WriteString("    KORA_SIMD_LOOP\n")
	fmt.Fprintf(e.b, "    for (int64_t i = 0; i < n; i++) { od[i] = (%s)(ad[i] * s); }\n", et)
	e.b.WriteString("    return out;\n")
	e.b.WriteString("}\n")

	fmt.Fprintf(e.b, "KORA_TENSOR_FN %s %s_matmul(const %s *a, const %s *b) {\n", ct, pfx, ct, ct)
	e.b.WriteString("    if (a->cols != b->rows) { kora_trap(\"tensor_matmul shape mismatch\"); }\n")
	e.b.WriteString("    int64_t M = a->rows, K = a->cols, N = b->cols;\n")
	fmt.Fprintf(e.b, "    %s out = %s_new(M, N, NULL);\n", ct, pfx)
	fmt.Fprintf(e.b, "    const %s * restrict ad = a->data;\n", et)
	fmt.Fprintf(e.b, "    const %s * restrict bd = b->data;\n", et)
	fmt.Fprintf(e.b, "    %s * restrict od = out.data;\n", et)
	e.b.WriteString("    for (int64_t i = 0; i < M; i++) {\n")
	e.b.WriteString("        for (int64_t k = 0; k < K; k++) {\n")
	fmt.Fprintf(e.b, "            %s aik = ad[i * K + k];\n", et)
	e.b.WriteString("            KORA_SIMD_LOOP\n")
	e.b.WriteString("            for (int64_t j = 0; j < N; j++) {\n")
	fmt.Fprintf(e.b, "                od[i * N + j] = (%s)(od[i * N + j] + (%s)(aik * bd[k * N + j]));\n", et, et)
	e.b.WriteString("            }\n")
	e.b.WriteString("        }\n")
	e.b.WriteString("    }\n")
	e.b.WriteString("    return out;\n")
	e.b.WriteString("}\n")

	e.b.WriteString("#ifdef KORA_USE_THREADS\n")
	fmt.Fprintf(e.b, "typedef struct { const %s *a; const %s *b; %s *out; int64_t r0; int64_t r1; } %s_mm_task;\n", ct, ct, ct, pfx)
	fmt.Fprintf(e.b, "static void %s_mm_worker(void *arg) {\n", pfx)
	fmt.Fprintf(e.b, "    %s_mm_task *tk = (%s_mm_task *)arg;\n", pfx, pfx)
	e.b.WriteString("    int64_t K = tk->a->cols, N = tk->b->cols;\n")
	fmt.Fprintf(e.b, "    const %s * restrict ad = tk->a->data;\n", et)
	fmt.Fprintf(e.b, "    const %s * restrict bd = tk->b->data;\n", et)
	fmt.Fprintf(e.b, "    %s * restrict od = tk->out->data;\n", et)
	e.b.WriteString("    for (int64_t i = tk->r0; i < tk->r1; i++) {\n")
	e.b.WriteString("        for (int64_t k = 0; k < K; k++) {\n")
	fmt.Fprintf(e.b, "            %s aik = ad[i * K + k];\n", et)
	e.b.WriteString("            KORA_SIMD_LOOP\n")
	e.b.WriteString("            for (int64_t j = 0; j < N; j++) {\n")
	fmt.Fprintf(e.b, "                od[i * N + j] = (%s)(od[i * N + j] + (%s)(aik * bd[k * N + j]));\n", et, et)
	e.b.WriteString("            }\n")
	e.b.WriteString("        }\n")
	e.b.WriteString("    }\n")
	e.b.WriteString("}\n")
	fmt.Fprintf(e.b, "KORA_TENSOR_FN %s %s_matmul_par(const %s *a, const %s *b) {\n", ct, pfx, ct, ct)
	e.b.WriteString("    if (a->cols != b->rows) { kora_trap(\"tensor_matmul_par shape mismatch\"); }\n")
	e.b.WriteString("    int64_t M = a->rows, N = b->cols;\n")
	fmt.Fprintf(e.b, "    if (M < 16) { return %s_matmul(a, b); }\n", pfx)
	fmt.Fprintf(e.b, "    %s out = %s_new(M, N, NULL);\n", ct, pfx)
	e.b.WriteString("    const int64_t nthreads = 4;\n")
	fmt.Fprintf(e.b, "    %s_mm_task tasks[4];\n", pfx)
	e.b.WriteString("    kora_thread threads[4];\n")
	e.b.WriteString("    int64_t chunk = (M + nthreads - 1) / nthreads;\n")
	e.b.WriteString("    int spawned = 0;\n")
	e.b.WriteString("    for (int64_t t = 0; t < nthreads; t++) {\n")
	e.b.WriteString("        int64_t r0 = t * chunk;\n")
	e.b.WriteString("        int64_t r1 = r0 + chunk; if (r1 > M) r1 = M;\n")
	e.b.WriteString("        if (r0 >= M) break;\n")
	e.b.WriteString("        tasks[spawned].a = a; tasks[spawned].b = b; tasks[spawned].out = &out;\n")
	e.b.WriteString("        tasks[spawned].r0 = r0; tasks[spawned].r1 = r1;\n")
	fmt.Fprintf(e.b, "        threads[spawned] = kora_thread_spawn(%s_mm_worker, &tasks[spawned]);\n", pfx)
	e.b.WriteString("        spawned++;\n")
	e.b.WriteString("    }\n")
	e.b.WriteString("    for (int t = 0; t < spawned; t++) { kora_thread_join(threads[t]); }\n")
	e.b.WriteString("    return out;\n")
	e.b.WriteString("}\n")
	e.b.WriteString("#else\n")
	fmt.Fprintf(e.b, "KORA_TENSOR_FN %s %s_matmul_par(const %s *a, const %s *b) { return %s_matmul(a, b); }\n", ct, pfx, ct, ct, pfx)
	e.b.WriteString("#endif\n")

	fmt.Fprintf(e.b, "KORA_TENSOR_FN %s %s_transpose(const %s *a) {\n", ct, pfx, ct)
	fmt.Fprintf(e.b, "    %s out = %s_new(a->cols, a->rows, NULL);\n", ct, pfx)
	e.b.WriteString("    for (int64_t i = 0; i < a->rows; i++) {\n")
	e.b.WriteString("        for (int64_t j = 0; j < a->cols; j++) {\n")
	e.b.WriteString("            out.data[j * a->rows + i] = a->data[i * a->cols + j];\n")
	e.b.WriteString("        }\n")
	e.b.WriteString("    }\n")
	e.b.WriteString("    return out;\n")
	e.b.WriteString("}\n")

	fmt.Fprintf(e.b, "KORA_TENSOR_FN %s %s_relu(const %s *a) {\n", ct, pfx, ct)
	fmt.Fprintf(e.b, "    %s out = %s_new(a->rows, a->cols, NULL);\n", ct, pfx)
	fmt.Fprintf(e.b, "    const %s * restrict ad = a->data;\n", et)
	fmt.Fprintf(e.b, "    %s * restrict od = out.data;\n", et)
	e.b.WriteString("    int64_t n = a->len;\n")
	e.b.WriteString("    KORA_SIMD_LOOP\n")
	fmt.Fprintf(e.b, "    for (int64_t i = 0; i < n; i++) { %s v = ad[i]; od[i] = v > (%s)%s ? v : (%s)%s; }\n", et, et, zero, et, zero)
	e.b.WriteString("    return out;\n")
	e.b.WriteString("}\n")
	if t.Elem.IsFloat() {
		e.b.WriteString("#ifndef KORA_FREESTANDING\n")
		e.b.WriteString("#include <math.h>\n")
		fmt.Fprintf(e.b, "KORA_TENSOR_FN %s %s_sigmoid(const %s *a) {\n", ct, pfx, ct)
		fmt.Fprintf(e.b, "    %s out = %s_new(a->rows, a->cols, NULL);\n", ct, pfx)
		e.b.WriteString("    for (int64_t i = 0; i < a->len; i++) {\n")
		fmt.Fprintf(e.b, "        out.data[i] = (%s)(1.0 / (1.0 + exp(-(double)a->data[i])));\n", et)
		e.b.WriteString("    }\n")
		e.b.WriteString("    return out;\n")
		e.b.WriteString("}\n")
		fmt.Fprintf(e.b, "KORA_TENSOR_FN %s %s_tanh(const %s *a) {\n", ct, pfx, ct)
		fmt.Fprintf(e.b, "    %s out = %s_new(a->rows, a->cols, NULL);\n", ct, pfx)
		e.b.WriteString("    for (int64_t i = 0; i < a->len; i++) {\n")
		fmt.Fprintf(e.b, "        out.data[i] = (%s)tanh((double)a->data[i]);\n", et)
		e.b.WriteString("    }\n")
		e.b.WriteString("    return out;\n")
		e.b.WriteString("}\n")
		fmt.Fprintf(e.b, "KORA_TENSOR_FN %s %s_softmax(const %s *a) {\n", ct, pfx, ct)
		e.b.WriteString("    if (a->len <= 0) { kora_trap(\"tensor_softmax on empty tensor\"); }\n")
		fmt.Fprintf(e.b, "    %s out = %s_new(a->rows, a->cols, NULL);\n", ct, pfx)
		e.b.WriteString("    for (int64_t r = 0; r < a->rows; r++) {\n")
		e.b.WriteString("        int64_t off = r * a->cols;\n")
		e.b.WriteString("        double maxv = (double)a->data[off];\n")
		e.b.WriteString("        for (int64_t c = 1; c < a->cols; c++) {\n")
		e.b.WriteString("            double v = (double)a->data[off + c];\n")
		e.b.WriteString("            if (v > maxv) maxv = v;\n")
		e.b.WriteString("        }\n")
		e.b.WriteString("        double sum = 0.0;\n")
		e.b.WriteString("        for (int64_t c = 0; c < a->cols; c++) {\n")
		e.b.WriteString("            double e = exp((double)a->data[off + c] - maxv);\n")
		fmt.Fprintf(e.b, "            out.data[off + c] = (%s)e;\n", et)
		e.b.WriteString("            sum += e;\n")
		e.b.WriteString("        }\n")
		e.b.WriteString("        for (int64_t c = 0; c < a->cols; c++) {\n")
		fmt.Fprintf(e.b, "            out.data[off + c] = (%s)((double)out.data[off + c] / sum);\n", et)
		e.b.WriteString("        }\n")
		e.b.WriteString("    }\n")
		e.b.WriteString("    return out;\n")
		e.b.WriteString("}\n")
		e.b.WriteString("#endif\n")
	}
	e.b.WriteString("#endif\n\n")
}
