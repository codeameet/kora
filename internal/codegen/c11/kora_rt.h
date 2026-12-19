#ifndef KORA_RT_H
#define KORA_RT_H

/* =========================================================================
 * Kora v0.1 Freestanding Core Runtime (Pure Portable ISO C11)
 * Zero GCC/Clang extensions, zero signed overflow or conversion UB.
 * ========================================================================= */

#include <math.h>
#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>
#include <string.h>

typedef struct {
    const char *data;
    size_t len;
} kora_str;

/* Platform hooks: implemented by the hosted shim below, or by the embedder
 * when compiling with -DKORA_FREESTANDING. */
_Noreturn void kora_trap(const char *msg);
void kora_write_bytes(const char *ptr, size_t len);

static inline int64_t kora_i64_add(int64_t a, int64_t b) {
    if ((b > 0 && a > INT64_MAX - b) || (b < 0 && a < INT64_MIN - b)) {
        kora_trap("integer overflow in addition");
    }
    return a + b;
}

static inline int64_t kora_i64_sub(int64_t a, int64_t b) {
    if ((b < 0 && a > INT64_MAX + b) || (b > 0 && a < INT64_MIN + b)) {
        kora_trap("integer overflow in subtraction");
    }
    return a - b;
}

static inline int64_t kora_i64_mul(int64_t a, int64_t b) {
    if (a == 0 || b == 0) {
        return 0;
    }
    if (a > 0) {
        if (b > 0) {
            if (a > INT64_MAX / b) {
                kora_trap("integer overflow in multiplication");
            }
        } else {
            /* a > 0, b < 0: product < 0; check b < INT64_MIN / a */
            if (b < INT64_MIN / a) {
                kora_trap("integer overflow in multiplication");
            }
        }
    } else {
        if (b > 0) {
            /* a < 0, b > 0: product < 0; check a < INT64_MIN / b */
            if (a < INT64_MIN / b) {
                kora_trap("integer overflow in multiplication");
            }
        } else {
            /* a < 0, b < 0: product > 0; INT64_MAX / b never overflows even for b == -1 */
            if (a < INT64_MAX / b) {
                kora_trap("integer overflow in multiplication");
            }
        }
    }
    return a * b;
}

static inline int64_t kora_i64_neg(int64_t a) {
    if (a == INT64_MIN) {
        kora_trap("integer overflow in negation");
    }
    return -a;
}

/* Python-style floored division toward negative infinity. */
static inline int64_t kora_i64_div(int64_t a, int64_t b) {
    if (b == 0) {
        kora_trap("division by zero");
    }
    if (a == INT64_MIN && b == -1) {
        kora_trap("integer overflow in division");
    }
    int64_t q = a / b;
    int64_t r = a % b;
    if (r != 0 && ((a < 0) != (b < 0))) {
        q -= 1;
    }
    return q;
}

/* Python-style floored modulo whose sign matches the divisor b. */
static inline int64_t kora_i64_mod(int64_t a, int64_t b) {
    if (b == 0) {
        kora_trap("modulo by zero");
    }
    if (a == INT64_MIN && b == -1) {
        kora_trap("integer overflow in modulo");
    }
    int64_t r = a % b;
    if (r != 0 && ((r < 0) != (b < 0))) {
        r += b;
    }
    return r;
}

static inline int64_t kora_f64_to_i64(double x) {
    if (isnan(x) || isinf(x) || x < -9223372036854775808.0 || x >= 9223372036854775808.0) {
        kora_trap("float to i64 conversion out of range");
    }
    return (int64_t)x;
}

static inline bool kora_str_eq(kora_str a, kora_str b) {
    if (a.len != b.len) {
        return false;
    }
    if (a.len == 0) {
        return true;
    }
    return memcmp(a.data, b.data, a.len) == 0;
}

/* =========================================================================
 * Hosted OS Shim (omitted when KORA_FREESTANDING is defined)
 * ========================================================================= */
#ifndef KORA_FREESTANDING

#include <inttypes.h>
#include <stdio.h>
#include <stdlib.h>

_Noreturn void kora_trap(const char *msg) {
    fprintf(stderr, "kora runtime error: %s\n", msg);
    exit(1);
}

void kora_write_bytes(const char *ptr, size_t len) {
    if (len > 0 && ptr != NULL) {
        (void)fwrite(ptr, 1, len, stdout);
    }
}

static inline void kora_print_i64(int64_t x) {
    char buf[64];
    int n = snprintf(buf, sizeof(buf), "%" PRId64, x);
    if (n > 0) {
        kora_write_bytes(buf, (size_t)n);
    }
}

static inline void kora_println_i64(int64_t x) {
    kora_print_i64(x);
    kora_write_bytes("\n", 1);
}

static inline void kora_print_f64(double x) {
    char buf[64];
    int n = snprintf(buf, sizeof(buf), "%.15g", x);
    if (n > 0) {
        kora_write_bytes(buf, (size_t)n);
    }
}

static inline void kora_println_f64(double x) {
    kora_print_f64(x);
    kora_write_bytes("\n", 1);
}

static inline void kora_print_bool(bool x) {
    if (x) {
        kora_write_bytes("true", 4);
    } else {
        kora_write_bytes("false", 5);
    }
}

static inline void kora_println_bool(bool x) {
    kora_print_bool(x);
    kora_write_bytes("\n", 1);
}

static inline void kora_print_str(kora_str s) {
    kora_write_bytes(s.data, s.len);
}

static inline void kora_println_str(kora_str s) {
    kora_print_str(s);
    kora_write_bytes("\n", 1);
}

#endif /* KORA_FREESTANDING */

#endif /* KORA_RT_H */
