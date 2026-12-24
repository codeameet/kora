# Kora Programming Language — Master Roadmap (v1.5 → v3.0)

> **Current Baseline:** `v1.4.0` (`93e6d1c`) — Go (stdlib-only) → Typed IR → portable ISO C11 (`kora_rt.h`) → `zig cc` + textual MLIR export.  
> **Mission:** Make Kora a **beloved, high-demand, and security-first** language spanning **bare-metal robotics**, **AI/tensor compute**, and **high-level safe systems**, designed so both **humans and AI agents** write bug-free native software effortlessly.

---

## Completed Foundation (`v0.1` → `v1.4.0`)
- ✅ **v0.1–v0.3:** Lexer/ASI, parser, checker, typed IR, C11 backend, structs/enums/`match`/`Result<T, E>`/`?`, zero-GC ownership (`read`/`mut`/`take`), deterministic drops, `List<T>`, `String`, `Arena`.
- ✅ **v0.4:** Robotics & bare-metal (`0x`/`0b`/`_`, bitwise, safe shifts, `wrapping_*`/`saturating_*`, transitive `@no_heap`, `extern fn`, MMIO, `-ffreestanding`, cross-compile `arm-none-eabi`/`riscv32`/`linux-arm64`).
- ✅ **v0.5:** `kora.toml`, `import`/`pub` modules, `kora fmt`, `kora test`, `kora lsp`, `Deque<T>`, `Map<K, V>`, in-place `sort`, structured `spawn`/`join`/`Task<T>`.
- ✅ **v1.0–v1.4:** `requires`/`ensures` contracts, `Tensor<T>` SIMD ops + `tensor_matmul_par` (4T), `@kernel`, `kora emit-mlir`, NN activations (`sigmoid`/`tanh`/`softmax`), practical stdlib (math, string utils, parsing, file I/O, CLI args, env, timing), `for _ in ...`, `examples/drone_autopilot/`, `TUTORIAL.md`, `docs/tutorial.html`, 6-language benchmark.

---

## Milestone 1 — `v1.5`: Developer Love & Raw Speed
**Goal:** Make coding in Kora feel *effortless* and push tensor performance close to hand-tuned BLAS.

### Deliverables
- **VS Code Extension (`editors/vscode/`)**
  - TextMate syntax highlighting (keywords, `@no_heap`, `@kernel`, `requires`/`ensures`, `Tensor<T>`).
  - Auto-connect to `kora lsp` for live red squiggles, diagnostics, and format-on-save (`kora fmt`).
  - Snippets for `fn`, `match`, `@test`, `@kernel`, and `kora.toml`.
- **`kora lsp` v2**
  - Completion (keywords, builtins, local symbols, struct fields).
  - Hover signatures & types.
  - Go-to-definition across imported modules.
- **Cache-Blocked Tiled `tensor_matmul_par`**
  - 32×32 / 64×64 L1/L2 cache tiling + dynamic CPU core count detection.
  - Benchmark target on `1024×1024` `f64`: drop from **`516 ms` → `< 220 ms`** (near OpenBLAS NumPy `148 ms`, zero external BLAS deps).
- **Cross-Platform CI (GitHub Actions)**
  - Run `go test ./...` + `kora test` on **Windows, Linux (x64 + arm64), and macOS (arm64)** on every push.

### Exit Criteria
- Opening any `.kora` file in VS Code gives highlighting, live errors, hover, and format-on-save.
- CI green on Windows, Linux, and macOS.
- New benchmark results published in `benchmarks/README.md`.

---

## Milestone 2 — `v1.6`: Security-by-Default & Hardening
**Goal:** Make Kora one of the **safest, most auditable** languages for robotics, edge AI, and AI-agent-generated code.

### Deliverables
- **Fuzzing & Sanitizer Gates**
  - Go native fuzz targets (`FuzzLexer`, `FuzzParser`, `FuzzChecker`, `FuzzIRLower`).
  - Compile generated C11 under **ASan + UBSan** in CI across all E2E tests.
  - Zero crashes, zero undefined behavior, zero memory leaks (`alloc_count == free_count && live_bytes == 0`).
- **Capability Effects (Zero-Trust Security)**
  - Expand `@no_heap` into clean, composable static capability attributes:
    - `@no_fs` — forbids `read_file` / `write_file` (transitively checked!)
    - `@no_env` — forbids `env_get` / `arg_get`
    - `@no_unsafe` — forbids `extern fn` and MMIO reads/writes
  - Crucial for **running AI-generated code safely** and verifying third-party packages at compile time.
- **`kora audit` Command**
  - Static security & supply-chain report in human + `--format=json`: lists every `extern fn`, heap allocation site, file/env capability, contract coverage, and potential unchecked FFI boundary.
- **Secure Runtime Primitives**
  - Constant-time byte comparison (`ct_eq`) for secrets/tokens.
  - Explicit zeroize helper for sensitive buffers on drop.
  - Hardened integer/bounds/shift trapping verified by negative tests.

### Exit Criteria
- Fuzzing runs 10M+ inputs with zero panics.
- ASan/UBSan suite green across all E2E tests.
- `kora audit --format=json` works on `examples/drone_autopilot/` and emits accurate capability graph.

---

## Milestone 3 — `v1.7`: Rich Core Stdlib & Data Formats
**Goal:** Write real CLI tools, ETL scripts, and edge services **without** needing C FFI.

### Deliverables
- **String & Text:** `str_split`, `str_replace`, `str_to_lower`, `str_to_upper`, `StringBuilder` / `push_str` ergonomics.
- **Filesystem & OS:** `file_exists`, `delete_file`, `list_dir`, `mkdir_all`, `cwd`, `exit_code`.
- **Structured Data (Zero-Dep, Strict Bounds Checks):**
  - `json_parse` / `json_stringify` (safe `Result` errors, recursion depth cap to block DoS).
  - `csv_parse` for telemetry / robotics / ML datasets.
- **Math & PRNG:** seeded deterministic PRNG (`rng_next_u64`, `rng_f64`) for simulations, ML init, and tests; `atan2_f64`, `pow_f64`, `hypot_f64`.
- **Interactive Playground / Docs Site:**
  - Upgrade `docs/tutorial.html` with live search, cookbook recipes, and standard library reference generated from the compiler's single source of truth.

### Exit Criteria
- Build a real JSON telemetry analyzer CLI tool purely in Kora stdlib with zero `extern fn`.

---

## Milestone 4 — `v2.0`: Expressive Language & Reproducible Packages
**Goal:** Unlock high-level library authoring and a trustworthy ecosystem.

### Deliverables
- **User-Defined Generics:** `struct Pair<A, B>`, `enum Option<T>`, `fn map_val<T, U>(...)` (monomorphized in IR for zero runtime cost!).
- **Traits / Interfaces (Lightweight):** behavioral constraints without OOP class hierarchies or inheritance.
- **Closures & Zero-Cost Iterators:** clean data pipelines (`xs.filter(...).map(...)`) lowered to tight C11 loops.
- **`kora pkg` — Secure Package Manager:**
  - Manifest dependencies in `kora.toml` with **SHA-256 content-hashed `kora.lock`**.
  - **Capability transparency:** every package declares required capabilities (`fs`, `net`, `ffi`, `heap`) — `kora build` refuses silent privilege escalation!
  - Local offline vendor cache for air-gapped robotics/defence builds.
- **Stable Error Code Contract:** versioned `--format=json` schema so AI agents and editors never break across releases.

### Exit Criteria
- Publish 3 official zero-dep packages: `kora-linalg`, `kora-json`, `kora-pid`.
- Reproducible bit-identical builds verified via `kora.lock`.

---

## Milestone 5 — `v2.1`: Networking & Enterprise Edge Services
**Goal:** Connect bare-metal/edge devices and compute engines directly to enterprise cloud infrastructure.

### Deliverables
- Portable TCP / UDP sockets (`std/net`) with timeouts and non-blocking errors as `Result<T, NetErr>`.
- Audited TLS wrapper (linking BoringSSL/mbedTLS via `--link=` — never roll custom crypto!).
- Minimal HTTP/1.1 client & server + WebSocket support.
- Structured concurrency channels (`Channel<T>`) for safe producer/consumer pipelines without data races.
- Built-in structured telemetry logging (`log_json`) and Prometheus-friendly metrics export.

### Exit Criteria
- End-to-end demo: Kora drone simulator streams JSON telemetry over HTTP/WebSocket to a Kora collector service with zero GC pauses and bounded memory.

---

## Milestone 6 — `v2.2`: Real Hardware BSPs & GPU/NPU Compute
**Goal:** Go from "compiles for ARM/RISC-V" to "flashes onto real boards and runs real GPU kernels."

### Deliverables
- **Embedded Board Support Packages (BSPs):**
  - Ready-to-flash templates for **RP2040**, **STM32F4**, and **ESP32-C3 (RISC-V)** with linker scripts and safe GPIO/UART/SPI/I2C/PWM/CAN drivers.
- **Full MLIR / LLVM Lowering:**
  - Expand `internal/codegen/mlir` so `kora emit-mlir` output validates cleanly through `mlir-opt` and lowers via LLVM.
- **GPU / Accelerator `@kernel` Backend:**
  - Dispatch `@kernel` tensor functions to **Vulkan Compute / WebGPU** (cross-platform!) or optional CUDA on NVIDIA GPUs, with automatic CPU SIMD fallback.
- **Quantized Edge Inference:**
  - `i8` / `f16` tensor support + weight loader for running small transformer/MLP models on edge hardware.

### Exit Criteria
- Blink LED + read IMU + run quantized MLP inference on real RP2040/STM32 hardware in pure Kora.

---

## Milestone 7 — `v3.0`: Enterprise Trust, Formal Verification & LTS
**Goal:** Make Kora safe enough for **aerospace, medical, fintech, and critical infrastructure**.

### Deliverables
- **Formal Language Specification & Conformance Suite** (1,000+ versioned spec tests).
- **Optional Static Contract Prover (`kora verify`):** integrate SMT backend (e.g., Z3 optional external tool) to *mathematically prove* `requires`/`ensures` and bounds-safety at compile time.
- **Supply-Chain Integrity:** signed compiler releases, SLSA provenance, reproducible compiler binaries, SBOM export.
- **Long-Term Support (LTS):** semantic versioning guarantees and automated `kora fix` migration tooling across major versions.

### Exit Criteria
- Zero known soundness bugs in ownership/capability checker.
- LTS release branch supported with security-only backports.

---

## Guiding Principles (Never Break These)
1. **Zero GC pauses, ever.** Deterministic memory for robotics and low-latency enterprise.
2. **Readable by humans and AI.** Clean Python-like syntax + structured `--format=json` errors.
3. **Security is opt-out, never opt-in.** Bounds checks, overflow traps, capability gates, and contracts on by default.
4. **Minimal dependencies.** Keep the core compiler fast, portable, and auditable.
5. **Measure, don't guess.** Every performance and safety claim must be backed by real benchmarks and automated tests.
