# Kora Programming Language — Master Roadmap (v1.5 → v3.0)

> **Current Baseline:** `v1.4.0` (`93e6d1c`) — Go (stdlib-only) → Typed IR → portable ISO C11 (`kora_rt.h`) → `zig cc` + textual MLIR export.  
> **Strategy:** Each major milestone is split into small, independently shippable **sub-milestones** (`a`, `b`, `c`, `d`...) so every step can be built, tested, benchmarked, and merged cleanly.

---

## Completed Foundation (`v0.1` → `v1.4.0`)
- ✅ **v0.1–v0.3:** Lexer/ASI, parser, checker, typed IR, C11 backend, structs/enums/`match`/`Result<T, E>`/`?`, zero-GC ownership (`read`/`mut`/`take`), deterministic drops, `List<T>`, `String`, `Arena`.
- ✅ **v0.4:** Robotics & bare-metal (`0x`/`0b`/`_`, bitwise, safe shifts, `wrapping_*`/`saturating_*`, transitive `@no_heap`, `extern fn`, MMIO, `-ffreestanding`, cross-compile `arm-none-eabi`/`riscv32`/`linux-arm64`).
- ✅ **v0.5:** `kora.toml`, `import`/`pub` modules, `kora fmt`, `kora test`, `kora lsp`, `Deque<T>`, `Map<K, V>`, in-place `sort`, structured `spawn`/`join`/`Task<T>`.
- ✅ **v1.0–v1.4:** `requires`/`ensures` contracts, `Tensor<T>` SIMD ops + `tensor_matmul_par` (4T), `@kernel`, `kora emit-mlir`, NN activations (`sigmoid`/`tanh`/`softmax`), practical stdlib (math, string utils, parsing, file I/O, CLI args, env, timing), `for _ in ...`, `examples/drone_autopilot/`, `TUTORIAL.md`, `docs/tutorial.html`, 6-language benchmark.

---

## Milestone 1 — `v1.5`: Developer Experience & Raw Speed
- **`v1.5a` — VS Code Extension (`editors/vscode/`):** TextMate syntax highlighting, snippets (`fn`, `match`, `@test`, `@kernel`, `kora.toml`), auto-start `kora lsp`, format-on-save.
- **`v1.5b` — `kora lsp` v2:** autocomplete (keywords, builtins, locals, struct fields), hover types/signatures, cross-file go-to-definition.
- **`v1.5c` — Cache-Blocked Tiled `tensor_matmul_par`:** 32×32 / 64×64 L1/L2 tiling + dynamic CPU core detection (target `1024×1024` `f64`: `516 ms` → `< 220 ms`, zero external BLAS).
- **`v1.5d` — Cross-Platform CI:** GitHub Actions running `go test ./...` + `kora test` on **Windows, Linux (x64/arm64), and macOS (arm64)**.

---

## Milestone 2 — `v1.6`: Security-by-Default & Memory Hardening
- **`v1.6a` — Compiler Fuzzing:** Go native fuzz targets (`FuzzLexer`, `FuzzParser`, `FuzzChecker`, `FuzzIRLower`) running continuously in CI.
- **`v1.6b` — Sanitizer Gates:** compile and run generated C11 under **ASan + UBSan** across the full E2E suite; enforce `alloc_count == free_count && live_bytes == 0`.
- **`v1.6c` — Capability Effects:** transitive static attributes `@no_fs`, `@no_env`, and `@no_unsafe` (blocks `extern fn` / MMIO) for safely running AI-generated and third-party code.
- **`v1.6d` — `kora audit` Security Linter:** human + `--format=json` capability graph listing every FFI call, heap alloc site, file/env usage, and contract coverage.
- **`v1.6e` — Secure Runtime Primitives:** constant-time comparison (`ct_eq`) and explicit buffer zeroize-on-drop.

---

## Milestone 3 — `v1.7`: Rich Core Stdlib & Project Scaffolding
- **`v1.7a` — String & Text Helpers:** `str_split`, `str_replace`, `str_to_lower`, `str_to_upper`, ergonomic string builder.
- **`v1.7b` — Filesystem & OS:** `file_exists`, `delete_file`, `list_dir`, `mkdir_all`, `cwd`, `exit_code`.
- **`v1.7c` — Zero-Dep Data Formats:** safe `json_parse`/`json_stringify` (recursion depth cap against DoS) and `csv_parse`.
- **`v1.7d` — Math & Deterministic PRNG:** `rng_next_u64`, `rng_f64`, `atan2_f64`, `pow_f64`, `hypot_f64`.
- **`v1.7e` — `kora init` Templates:** `kora init --template=cli|robotics|ai|baremetal` to start new projects in one command.

---

## Milestone 4 — `v1.8`: Debugging, Build Speed & Docs Tooling
- **`v1.8a` — Source-Level Debugging & Stack Traces:** emit clean DWARF / `#line` debug info for GDB/LLDB, plus readable line-accurate runtime trap traces.
- **`v1.8b` — Profiling Support:** lightweight built-in timing/alloc profiler (`kora run --profile`) for robotics & AI loops.
- **`v1.8c` — Incremental Compilation & Build Cache:** content-hashed module caching so large 100+ file projects rebuild in milliseconds.
- **`v1.8d` — Auto Doc Generator (`kora doc`):** generate clean offline HTML API docs directly from `///` doc comments (single source of truth).
- **`v1.8e` — Interactive Playground:** browser-based Kora playground & starter cookbook for instant onboarding.

---

## Milestone 5 — `v2.0`: Expressive Language & Secure Package Manager
- **`v2.0a` — User-Defined Generics:** `struct Pair<A, B>`, `enum Option<T>`, `fn id<T>(x: T) -> T` (monomorphized in IR, zero runtime overhead).
- **`v2.0b` — Lightweight Traits / Interfaces:** behavioral constraints without OOP classes or inheritance.
- **`v2.0c` — Closures & Zero-Cost Iterators:** clean pipelines (`filter`/`map`/`fold`) lowered to tight C11 loops.
- **`v2.0d` — `kora pkg` & `kora.lock`:** SHA-256 content-hashed lockfile, mandatory capability declarations (`fs`, `net`, `ffi`, `heap`), offline vendor cache for air-gapped builds.
- **`v2.0e` — Official Zero-Dep Packages:** `kora-linalg`, `kora-json`, `kora-pid`, plus versioned `--format=json` error schema.

---

## Milestone 6 — `v2.1`: Networking & Enterprise Edge Services
- **`v2.1a` — Portable Sockets (`std/net`):** TCP/UDP with explicit timeouts and `Result<T, NetErr>` error handling.
- **`v2.1b` — Audited TLS Wrapper:** link BoringSSL / mbedTLS via `--link=` (no homegrown crypto).
- **`v2.1c` — HTTP/1.1 & WebSocket:** minimal client & server suitable for edge APIs and telemetry collectors.
- **`v2.1d` — Channels (`Channel<T>`):** typed bounded producer/consumer channels on top of structured concurrency.
- **`v2.1e` — Structured Observability:** `log_json` and Prometheus-style metrics helper.

---

## Milestone 7 — `v2.2`: Real Hardware BSPs & GPU/NPU Compute
- **`v2.2a` — Embedded BSPs:** ready-to-flash templates for **RP2040**, **STM32F4**, and **ESP32-C3 (RISC-V)** with linker scripts and safe GPIO/UART/SPI/I2C/PWM/CAN drivers.
- **`v2.2b` — Full MLIR → LLVM Lowering:** validate `kora emit-mlir` output cleanly through `mlir-opt` and lower to native/accelerator LLVM IR.
- **`v2.2c` — GPU `@kernel` Backend:** cross-platform **Vulkan Compute / WebGPU** dispatch (optional CUDA on NVIDIA) with automatic CPU SIMD fallback.
- **`v2.2d` — Quantized Edge AI:** `i8` / `f16` tensor types and compact model weight loader for on-device inference.

---

## Milestone 8 — `v3.0`: Formal Trust, Compatibility & LTS
- **`v3.0a` — Formal Spec & Conformance Suite:** 1,000+ versioned language specification tests.
- **`v3.0b` — Static Contract Prover (`kora verify`):** optional external SMT backend (e.g., Z3) to mathematically prove `requires`/`ensures` and bounds safety at compile time.
- **`v3.0c` — Compatibility & `kora fix`:** automated codemod tool to migrate older Kora codebases safely across major versions.
- **`v3.0d` — Supply-Chain Signing & SBOM:** signed compiler releases, SLSA provenance, reproducible compiler binaries, and SBOM export.
- **`v3.0e` — LTS Release Branch:** semantic versioning guarantees with security-only backports.

---

## Guiding Principles (Never Break These)
1. **Zero GC pauses, ever.** Deterministic memory for robotics and low-latency enterprise.
2. **Readable by humans and AI.** Clean Python-like syntax + structured `--format=json` errors.
3. **Security is opt-out, never opt-in.** Bounds checks, overflow traps, capability gates, and contracts on by default.
4. **Minimal dependencies.** Keep the core compiler fast, portable, and auditable.
5. **Measure, don't guess.** Every performance and safety claim must be backed by real benchmarks and automated tests.
