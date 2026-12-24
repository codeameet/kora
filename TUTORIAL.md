# Kora Programming Language — Tutorial

Welcome to **Kora**! This guide takes you from your first program to robotics firmware, concurrency, contracts, tensors, and stdlib I/O using exact Kora syntax.

---

## 1. Install / Build & Run

```powershell
# Build the compiler (Go stdlib only, zero third-party deps)
go build -o kora.exe ./cmd/kora

# Run a program
.\kora.exe run hello.kora

# Type-check with AI-friendly JSON diagnostics
.\kora.exe check hello.kora --format=json

# Format code canonically
.\kora.exe fmt -w hello.kora

# Build a native binary
.\kora.exe build hello.kora -o hello.exe
```

---

## 2. Hello World, Variables & Types

```kora
fn main() {
    let name = "Kora"           // immutable by default
    let mut count: int = 0      // 'int' is alias for i64
    let pi: float = 3.14159     // 'float' is alias for f64
    let flag: byte = 0xFF       // 'byte' is alias for u8

    count = count + 1
    println(name)
    println(count)
    println(pi)
    println(flag)
}
```

### Numeric Types & Friendly Aliases
- Signed ints: `i8`, `i16`, `i32`, `i64` (`int`)
- Unsigned ints: `u8` (`byte`), `u16`, `u32`, `u64`
- Floats: `f32`, `f64` (`float`)
- Other primitives: `bool`, `str` (borrowed slice), `String` (owned heap string)

---

## 3. Control Flow

Use readable keywords (`and`, `or`, `not`) and half-open ranges (`0..5`):

```kora
fn main() {
    let x = 7
    if x > 5 and x < 10 {
        println("between 5 and 10")
    } else {
        println("other")
    }

    for i in 0..5 {
        println(i)
    }

    // Wildcard loop when you don't need the index
    let mut ticks = 0
    for _ in 0..3 {
        ticks = ticks + 1
    }
    println(ticks)
}
```

---

## 4. Structs, Enums, `match` & `Result<T, E>`

No classes or inheritance — Kora uses clean data-oriented structs, enums, and exhaustive pattern matching:

```kora
struct Vec2 {
    x: f64
    y: f64
}

enum Mode {
    Idle
    Running(i64)
}

fn safe_div(a: i64, b: i64) -> Result<i64, str> {
    if b == 0 {
        return Err("division by zero")
    }
    return Ok(a / b)
}

fn main() {
    let p = Vec2 { x: 1.0, y: 2.0 }
    println(p.x + p.y)

    let m = Mode.Running(42)
    match m {
        Mode.Idle => println("idle")
        Mode.Running(speed) => println(speed)
    }

    match safe_div(10, 2) {
        Ok(val) => println(val)
        Err(msg) => println(msg)
    }
}
```

Use `?` to propagate `Err(...)` automatically inside functions returning `Result<T, E>`.

---

## 5. Zero-GC Memory & Collections

Kora frees owning values deterministically at scope exit — **zero garbage collector pauses**:

- **`read` (default):** immutable borrow
- **`mut`:** exclusive mutable borrow
- **`take`:** transfer ownership

```kora
fn main() {
    // Dynamic list
    let mut xs = List<i64>()
    push(xs, 10)
    push(xs, 20)
    push(xs, 5)
    sort(xs)                  // zero-alloc in-place sort
    println(xs.len)           // 3

    // Double-ended ring buffer
    let mut dq = Deque<i64>()
    push_back(dq, 1)
    push_front(dq, 2)
    println(dq.len)           // 2

    // Hash map
    let mut m = Map<str, i64>()
    map_set(m, "score", 100)
    println(map_has(m, "score"))

    // Arena for real-time loops (zero heap churn)
    let mut pool = Arena(4096)
    arena pool {
        let mut tmp = List<i64>()
        push(tmp, 99)
        println(tmp.len)
    }
    println(arena_used(pool)) // 0 — restored automatically!
}
```

---

## 6. Robotics & Bare-Metal

Mark functions `@no_heap` to guarantee zero heap allocation (checked transitively by the compiler):

```kora
@no_heap
fn mask_and_clamp(reg: u32) -> u32 {
    let masked = reg & 0x00FF_u32
    return saturating_add(masked, 10_u32)
}
```

Cross-compile bare-metal / embedded targets using `zig cc`:

```powershell
.\kora.exe check examples\firmware_v04.kora --freestanding
.\kora.exe build --target=arm-none-eabi -o fw.o examples\firmware_v04.kora
.\kora.exe build --target=riscv32 -o fw_rv32.o examples\firmware_v04.kora
.\kora.exe build --target=linux-arm64 --freestanding -o fw_arm64.o examples\firmware_v04.kora
```

Link C libraries with `extern fn` and `--link=path/to/lib.c`.

---

## 7. Structured Concurrency

```kora
fn work(n: i64) -> i64 {
    return n * n
}

fn main() {
    let t1 = spawn work(6)
    let t2 = spawn work(8)
    println(join(t1) + join(t2)) // 100
    // Unjoined tasks are automatically joined when leaving scope.
}
```

---

## 8. Contracts (`requires` / `ensures`)

Guard function preconditions and postconditions directly in the signature (`result` holds the return value in `ensures`):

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

Disable runtime checks in ultra-tight builds by compiling generated C with `-DKORA_NO_CONTRACTS`.

---

## 9. Tensors, SIMD, `@kernel` & MLIR

```kora
@kernel
fn dot_score(w: Tensor<f64>, x: Tensor<f64>) -> f64 {
    return tensor_dot(w, x)
}

fn main() {
    let mut a = Tensor<f64>(2, 2)
    tensor_set(a, 0, 0, 1.0)
    tensor_set(a, 0, 1, 2.0)
    tensor_set(a, 1, 0, 3.0)
    tensor_set(a, 1, 1, 4.0)

    let act = tensor_relu(a)
    let probs = tensor_softmax(act)
    println(tensor_argmax(probs))
    println(dot_score(a, a))
}
```

Available tensor ops: `Tensor<T>(rows, cols)`, `.rows`, `.cols`, `.len`, `tensor_get`, `tensor_set`, `tensor_fill`, `tensor_add`, `tensor_sub`, `tensor_mul`, `tensor_scale`, `tensor_dot`, `tensor_matmul`, `tensor_transpose`, `tensor_relu`, `tensor_sigmoid`, `tensor_tanh`, `tensor_softmax`, `tensor_sum`, `tensor_argmax`.

Export textual MLIR with `@kernel` and contract attributes:

```powershell
.\kora.exe emit-mlir examples\ai_v10.kora
```

---

## 10. Practical Stdlib (v1.1–v1.3)

| Category | Builtins |
|---|---|
| **Math** | `abs_i64`, `min_i64`, `max_i64`, `abs_f64`, `min_f64`, `max_f64`, `sqrt_f64`, `floor_f64`, `ceil_f64`, `sin_f64`, `cos_f64`, `exp_f64`, `ln_f64` |
| **Strings (zero-alloc)** | `str_eq`, `str_contains`, `str_starts_with`, `str_ends_with`, `str_index_of`, `str_trim`, `str_slice` |
| **Parsing** | `str_to_i64(s) -> Result<i64, str>`, `str_to_f64(s) -> Result<f64, str>` |
| **File I/O** | `read_file(path) -> Result<String, str>`, `write_file(path, content) -> Result<bool, str>` |
| **CLI / Env / Time** | `arg_count() -> i64`, `arg_get(i) -> str`, `env_get(name) -> Result<String, str>`, `clock_ms() -> i64` |

---

## 11. Multi-File Projects & Tests

Create a `kora.toml`:

```toml
[package]
name = "my_app"
entry = "src/main.kora"
```

Put tests anywhere under `tests/` using `@test`:

```kora
@test
fn test_math() {
    assert(abs_i64(-5) == 5)
}
```

Then run with zero arguments inside the project folder:

```powershell
.\kora.exe check
.\kora.exe test
.\kora.exe run
```

For a full working example, explore [examples/drone_autopilot/](examples/drone_autopilot/) and [examples/mlp_v12.kora](examples/mlp_v12.kora).
