# Kora Programming Language

Kora is a readable, zero-GC, systems + robotics + AI programming language that compiles through a permanent **Go (stdlib-only) → Typed IR → portable ISO C11 (`kora_rt.h`) → `zig cc`** pipeline, with an optional textual **MLIR** export (`kora emit-mlir`).

## Highlights
- **Python-like readability:** `and`/`or`/`not`, `for i in 0..5`, friendly aliases (`int`, `float`, `byte`), optional `;`, no OOP classes, no manual `malloc`/`free`, no lifetime syntax.
- **Zero-GC memory:** `read`/`mut`/`take` pass modes, Law of Exclusivity, deterministic drops, `List<T>`, `Deque<T>`, `Map<K, V>`, `String`, and `Arena` (`arena pool { ... }`).
- **Robotics & bare-metal:** `0x`/`0b`/`_` literals, bitwise ops & safe shifts, `wrapping_*`/`saturating_*`, `@no_heap`, `extern fn` C FFI (`--link=`), `volatile` MMIO, `-ffreestanding`, and cross-compile targets (`windows-x64`, `linux-x64`, `linux-arm64`, `macos-arm64`, `arm-none-eabi`, `riscv32`).
- **Structured concurrency:** `spawn` / `join` / `Task<T>` with automatic join on scope exit (`CreateThread` / `pthread`).
- **AI & Compute (v1.0–v1.2):**
  - Design-by-contract: `requires` / `ensures` (with `result` bound in `ensures`)
  - Owning `Tensor<T>` with auto-vectorized C11 SIMD ops (`tensor_get`/`set`/`fill`/`add`/`sub`/`mul`/`scale`/`dot`/`matmul`/`transpose`/`relu`/`sigmoid`/`tanh`/`softmax`/`sum`/`argmax`)
  - `@kernel` pure compute functions (imply `@no_heap`, allow borrowed `Tensor<T>` views)
  - Textual MLIR export via `kora emit-mlir`
- **Practical Stdlib (v1.1):**
  - Math: `abs_i64`, `min_i64`, `max_i64`, `abs_f64`, `min_f64`, `max_f64`, `sqrt_f64`, `floor_f64`, `ceil_f64`, `sin_f64`, `cos_f64`, `exp_f64`, `ln_f64`
  - Zero-alloc string queries: `str_eq`, `str_contains`, `str_starts_with`, `str_ends_with`
  - Hosted I/O & CLI: `read_file`, `write_file`, `arg_count`, `arg_get`, `clock_ms`
- **Tooling:** `kora.toml` manifests, `import`/`pub` modules, `kora fmt`, `kora test`, `kora lsp`, and AI-friendly `--format=json` diagnostics.

## CLI Usage

```text
kora check [file.kora] [--format=json] [--freestanding]
kora emit-c [file.kora] [-o out.c] [--freestanding]
kora emit-mlir [file.kora] [-o out.mlir] [--freestanding]
kora build [file.kora] [-o out] [--target=<alias>] [--freestanding] [--link=<path>]...
kora run [file.kora] [--link=<path>]...
kora fmt [-w] [--check] <path>...
kora test [path]... [--format=json] [--link=<path>]...
kora lsp
```

## Learn Kora
Start with **[TUTORIAL.md](TUTORIAL.md)** (or open **[docs/tutorial.html](docs/tutorial.html)** in your browser for an interactive offline HTML guide with dark/light mode and copy buttons).

See **[docs/ROADMAP.md](docs/ROADMAP.md)** for the full v1.5 → v3.0 milestones (developer experience, security hardening, capability effects, stdlib, generics/packages, networking, real hardware BSPs, GPU/MLIR, and formal verification).

## Build & Run

```powershell
go build -o kora.exe ./cmd/kora
.\kora.exe run examples\ai_v10.kora
.\kora.exe run examples\mlp_v12.kora
.\kora.exe emit-mlir examples\ai_v10.kora
```

## Examples
- `examples/hello.kora` — basics
- `examples/robotics_v02.kora` — data-oriented structs, enums, `Result<T, E>`
- `examples/robotics_v03.kora` — arenas & zero-GC control loop
- `examples/firmware_v04.kora` — freestanding bare-metal firmware
- `examples/project_v05/` — multi-file `kora.toml` project + tests
- `examples/ai_v10.kora` — `@kernel`, `requires`/`ensures`, `Tensor<f64>`
- `examples/mlp_v12.kora` — 2-layer MLP forward pass with `softmax`/`sigmoid`/`tanh`
