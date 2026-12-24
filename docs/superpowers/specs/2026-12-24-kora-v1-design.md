# Kora v1.0 — AI & Future Compute Design

> **Date:** 2026-12-24  
> **Base commit:** `33e1c6d` (v0.5c complete)  
> **Pipeline:** Go (stdlib only) → Typed IR → ISO C11 (`kora_rt.h`) → `zig cc` + optional textual MLIR/LLVM-IR output (`kora emit-mlir`)

## Overview

Kora v1.0 delivers four cohesive capabilities on top of Kora v0.5c without adding any external Go dependencies, preserving zero-GC deterministic drops, `@no_heap` / freestanding readiness, and AI-friendly JSON diagnostics (`--format=json`):

1. **Design-by-Contract (`requires` / `ensures`)**
   - Function declarations may attach one or more `requires <bool_expr>` preconditions and `ensures <bool_expr>` postconditions between the signature and body:
     ```kora
     fn clamp(x: f64, lo: f64, hi: f64) -> f64
         requires lo <= hi
         ensures result >= lo and result <= hi
     {
         if x < lo { return lo }
         if x > hi { return hi }
         return x
     }
     ```
   - `requires` expressions see all function parameters; `ensures` expressions additionally see `result` bound to the function return type (disallowed when return type is `void`).
   - All contract expressions are type-checked as `bool` and obey `@no_heap` rules.
   - Lowered into `ir.Function.Requires` / `ir.Function.Ensures` and emitted as C11 runtime assertions calling `kora_trap("contract violation: ...")`, guarded by `#ifndef KORA_NO_CONTRACTS` so release/freestanding builds can opt out cleanly.
   - Works in freestanding builds with zero heap allocation.

2. **Owning `Tensor<T>` & Auto-Vectorized SIMD Ops**
   - First-class owning dense 2D/1D tensor type `Tensor<T>` (`T` in `f32`, `f64`, `i32`, `i64`, `u8`), stored as contiguous row-major memory with deterministic drop (`kora_alive_<ID>`), gated by `#ifdef KORA_USE_ALLOC` and rejected inside `@no_heap` functions.
   - Fields: `rows: i64`, `cols: i64`, `len: i64`.
   - Construction: `Tensor<T>(rows, cols)` (zero-initialized).
   - Element access: `tensor_get(t, r, c) -> T`, `tensor_set(mut t, r, c, val)` (bounds-checked, traps cleanly on OOB).
   - Portable C11 SIMD compute primitives (with `restrict` pointers and compiler vectorization pragmas for `zig cc`):
     - `tensor_fill(mut t, val)`
     - `tensor_add(a, b) -> Tensor<T>` (elementwise)
     - `tensor_sub(a, b) -> Tensor<T>` (elementwise)
     - `tensor_mul(a, b) -> Tensor<T>` (elementwise)
     - `tensor_scale(a, s) -> Tensor<T>`
     - `tensor_dot(a, b) -> T` (1D/flat inner product)
     - `tensor_matmul(a, b) -> Tensor<T>` (shape-checked matrix multiply `M×K * K×N -> M×N`)
     - `tensor_transpose(a) -> Tensor<T>`
     - `tensor_relu(a) -> Tensor<T>` (float/signed activation)
     - `tensor_sum(a) -> T`
     - `tensor_argmax(a) -> i64`
   - All binary/matrix ops trap cleanly on shape mismatches.

3. **`@kernel` Accelerator Annotation**
   - Functions annotated with `@kernel` mark pure compute kernels suitable for accelerator/parallel lowering.
   - Static checker rules:
     - `@kernel` implies `@no_heap` (no heap allocation inside a kernel).
     - Parameters must be `Copy` scalars or read/mut `Tensor<T>` / slice views (cannot take ownership of `String`/`List`/`Deque`/`Map`).
   - C11 backend emits `@kernel` functions with `restrict`/vectorization hints and a clean `/* @kernel: <name> */` marker comment.
   - MLIR backend emits `func.func @<name>(...) attributes { kora.kernel = true }` so downstream GPU/NPU/LLVM pipelines can target them directly.

4. **Optional Textual MLIR Backend (`kora emit-mlir`)**
   - New zero-dependency package `internal/codegen/mlir` lowering Kora's typed `ir.Module` into clean, readable textual MLIR (`builtin.module`, `func.func`, `arith.*`, `scf.*`, `memref.*`, `kora.kernel`, `kora.requires`, `kora.ensures`).
   - CLI subcommand: `kora emit-mlir <file.kora> [-o out.mlir] [--freestanding]`.
   - Lets AI tooling and compiler engineers inspect and pass Kora's typed IR/kernels to external LLVM/MLIR toolchains without linking LLVM into the Go binary.

## Non-Goals (for v1.0)
- No direct linking against `libLLVM`/`libMLIR` C++ libraries in Go (preserves zero-dependency single-binary build).
- No runtime GPU driver dependency (CUDA/Vulkan/Metal) required to pass `kora test`.
- No SMT solver required for `requires`/`ensures` (contracts are checked deterministically at runtime, with compile-time typing and `@no_heap` validation).
