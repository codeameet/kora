#ifndef KORA_RT_H
#define KORA_RT_H

/* =========================================================================
 * Kora v0.3 Freestanding Core Runtime (Pure Portable ISO C11)
 * Zero GCC/Clang extensions, zero signed overflow or conversion UB.
 * Dynamic allocation (List, String, Arena) is gated behind KORA_USE_ALLOC.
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

/* =========================================================================
 * Signed Checked Arithmetic (i64)
 * ========================================================================= */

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

/* =========================================================================
 * Signed Checked Arithmetic (i8, i16, i32) via int64_t
 * ========================================================================= */

static inline int8_t kora_i8_add(int8_t a, int8_t b) {
    int64_t r = (int64_t)a + (int64_t)b;
    if (r < INT8_MIN || r > INT8_MAX) {
        kora_trap("integer overflow in addition");
    }
    return (int8_t)r;
}

static inline int8_t kora_i8_sub(int8_t a, int8_t b) {
    int64_t r = (int64_t)a - (int64_t)b;
    if (r < INT8_MIN || r > INT8_MAX) {
        kora_trap("integer overflow in subtraction");
    }
    return (int8_t)r;
}

static inline int8_t kora_i8_mul(int8_t a, int8_t b) {
    int64_t r = (int64_t)a * (int64_t)b;
    if (r < INT8_MIN || r > INT8_MAX) {
        kora_trap("integer overflow in multiplication");
    }
    return (int8_t)r;
}

static inline int8_t kora_i8_neg(int8_t a) {
    if (a == INT8_MIN) {
        kora_trap("integer overflow in negation");
    }
    return (int8_t)(-(int64_t)a);
}

static inline int8_t kora_i8_div(int8_t a, int8_t b) {
    if (b == 0) {
        kora_trap("division by zero");
    }
    if (a == INT8_MIN && b == -1) {
        kora_trap("integer overflow in division");
    }
    int64_t r = kora_i64_div((int64_t)a, (int64_t)b);
    if (r < INT8_MIN || r > INT8_MAX) {
        kora_trap("integer overflow in division");
    }
    return (int8_t)r;
}

static inline int8_t kora_i8_mod(int8_t a, int8_t b) {
    if (b == 0) {
        kora_trap("modulo by zero");
    }
    if (a == INT8_MIN && b == -1) {
        kora_trap("integer overflow in modulo");
    }
    return (int8_t)kora_i64_mod((int64_t)a, (int64_t)b);
}

static inline int16_t kora_i16_add(int16_t a, int16_t b) {
    int64_t r = (int64_t)a + (int64_t)b;
    if (r < INT16_MIN || r > INT16_MAX) {
        kora_trap("integer overflow in addition");
    }
    return (int16_t)r;
}

static inline int16_t kora_i16_sub(int16_t a, int16_t b) {
    int64_t r = (int64_t)a - (int64_t)b;
    if (r < INT16_MIN || r > INT16_MAX) {
        kora_trap("integer overflow in subtraction");
    }
    return (int16_t)r;
}

static inline int16_t kora_i16_mul(int16_t a, int16_t b) {
    int64_t r = (int64_t)a * (int64_t)b;
    if (r < INT16_MIN || r > INT16_MAX) {
        kora_trap("integer overflow in multiplication");
    }
    return (int16_t)r;
}

static inline int16_t kora_i16_neg(int16_t a) {
    if (a == INT16_MIN) {
        kora_trap("integer overflow in negation");
    }
    return (int16_t)(-(int64_t)a);
}

static inline int16_t kora_i16_div(int16_t a, int16_t b) {
    if (b == 0) {
        kora_trap("division by zero");
    }
    if (a == INT16_MIN && b == -1) {
        kora_trap("integer overflow in division");
    }
    int64_t r = kora_i64_div((int64_t)a, (int64_t)b);
    if (r < INT16_MIN || r > INT16_MAX) {
        kora_trap("integer overflow in division");
    }
    return (int16_t)r;
}

static inline int16_t kora_i16_mod(int16_t a, int16_t b) {
    if (b == 0) {
        kora_trap("modulo by zero");
    }
    if (a == INT16_MIN && b == -1) {
        kora_trap("integer overflow in modulo");
    }
    return (int16_t)kora_i64_mod((int64_t)a, (int64_t)b);
}

static inline int32_t kora_i32_add(int32_t a, int32_t b) {
    int64_t r = (int64_t)a + (int64_t)b;
    if (r < INT32_MIN || r > INT32_MAX) {
        kora_trap("integer overflow in addition");
    }
    return (int32_t)r;
}

static inline int32_t kora_i32_sub(int32_t a, int32_t b) {
    int64_t r = (int64_t)a - (int64_t)b;
    if (r < INT32_MIN || r > INT32_MAX) {
        kora_trap("integer overflow in subtraction");
    }
    return (int32_t)r;
}

static inline int32_t kora_i32_mul(int32_t a, int32_t b) {
    int64_t r = (int64_t)a * (int64_t)b;
    if (r < INT32_MIN || r > INT32_MAX) {
        kora_trap("integer overflow in multiplication");
    }
    return (int32_t)r;
}

static inline int32_t kora_i32_neg(int32_t a) {
    if (a == INT32_MIN) {
        kora_trap("integer overflow in negation");
    }
    return (int32_t)(-(int64_t)a);
}

static inline int32_t kora_i32_div(int32_t a, int32_t b) {
    if (b == 0) {
        kora_trap("division by zero");
    }
    if (a == INT32_MIN && b == -1) {
        kora_trap("integer overflow in division");
    }
    int64_t r = kora_i64_div((int64_t)a, (int64_t)b);
    if (r < INT32_MIN || r > INT32_MAX) {
        kora_trap("integer overflow in division");
    }
    return (int32_t)r;
}

static inline int32_t kora_i32_mod(int32_t a, int32_t b) {
    if (b == 0) {
        kora_trap("modulo by zero");
    }
    if (a == INT32_MIN && b == -1) {
        kora_trap("integer overflow in modulo");
    }
    return (int32_t)kora_i64_mod((int64_t)a, (int64_t)b);
}

/* =========================================================================
 * Unsigned Checked Arithmetic (u8, u16, u32, u64)
 * ========================================================================= */

static inline uint8_t kora_u8_add(uint8_t a, uint8_t b) {
    uint64_t r = (uint64_t)a + (uint64_t)b;
    if (r > UINT8_MAX) {
        kora_trap("unsigned integer overflow in addition");
    }
    return (uint8_t)r;
}

static inline uint8_t kora_u8_sub(uint8_t a, uint8_t b) {
    if (b > a) {
        kora_trap("unsigned integer underflow in subtraction");
    }
    return (uint8_t)(a - b);
}

static inline uint8_t kora_u8_mul(uint8_t a, uint8_t b) {
    uint64_t r = (uint64_t)a * (uint64_t)b;
    if (r > UINT8_MAX) {
        kora_trap("unsigned integer overflow in multiplication");
    }
    return (uint8_t)r;
}

static inline uint8_t kora_u8_div(uint8_t a, uint8_t b) {
    if (b == 0) {
        kora_trap("division by zero");
    }
    return (uint8_t)(a / b);
}

static inline uint8_t kora_u8_mod(uint8_t a, uint8_t b) {
    if (b == 0) {
        kora_trap("modulo by zero");
    }
    return (uint8_t)(a % b);
}

static inline uint16_t kora_u16_add(uint16_t a, uint16_t b) {
    uint64_t r = (uint64_t)a + (uint64_t)b;
    if (r > UINT16_MAX) {
        kora_trap("unsigned integer overflow in addition");
    }
    return (uint16_t)r;
}

static inline uint16_t kora_u16_sub(uint16_t a, uint16_t b) {
    if (b > a) {
        kora_trap("unsigned integer underflow in subtraction");
    }
    return (uint16_t)(a - b);
}

static inline uint16_t kora_u16_mul(uint16_t a, uint16_t b) {
    uint64_t r = (uint64_t)a * (uint64_t)b;
    if (r > UINT16_MAX) {
        kora_trap("unsigned integer overflow in multiplication");
    }
    return (uint16_t)r;
}

static inline uint16_t kora_u16_div(uint16_t a, uint16_t b) {
    if (b == 0) {
        kora_trap("division by zero");
    }
    return (uint16_t)(a / b);
}

static inline uint16_t kora_u16_mod(uint16_t a, uint16_t b) {
    if (b == 0) {
        kora_trap("modulo by zero");
    }
    return (uint16_t)(a % b);
}

static inline uint32_t kora_u32_add(uint32_t a, uint32_t b) {
    uint64_t r = (uint64_t)a + (uint64_t)b;
    if (r > UINT32_MAX) {
        kora_trap("unsigned integer overflow in addition");
    }
    return (uint32_t)r;
}

static inline uint32_t kora_u32_sub(uint32_t a, uint32_t b) {
    if (b > a) {
        kora_trap("unsigned integer underflow in subtraction");
    }
    return (uint32_t)(a - b);
}

static inline uint32_t kora_u32_mul(uint32_t a, uint32_t b) {
    uint64_t r = (uint64_t)a * (uint64_t)b;
    if (r > UINT32_MAX) {
        kora_trap("unsigned integer overflow in multiplication");
    }
    return (uint32_t)r;
}

static inline uint32_t kora_u32_div(uint32_t a, uint32_t b) {
    if (b == 0) {
        kora_trap("division by zero");
    }
    return (uint32_t)(a / b);
}

static inline uint32_t kora_u32_mod(uint32_t a, uint32_t b) {
    if (b == 0) {
        kora_trap("modulo by zero");
    }
    return (uint32_t)(a % b);
}

static inline uint64_t kora_u64_add(uint64_t a, uint64_t b) {
    if (b > UINT64_MAX - a) {
        kora_trap("unsigned integer overflow in addition");
    }
    return a + b;
}

static inline uint64_t kora_u64_sub(uint64_t a, uint64_t b) {
    if (b > a) {
        kora_trap("unsigned integer underflow in subtraction");
    }
    return a - b;
}

static inline uint64_t kora_u64_mul(uint64_t a, uint64_t b) {
    if (a != 0 && b > UINT64_MAX / a) {
        kora_trap("unsigned integer overflow in multiplication");
    }
    return a * b;
}

static inline uint64_t kora_u64_div(uint64_t a, uint64_t b) {
    if (b == 0) {
        kora_trap("division by zero");
    }
    return a / b;
}

static inline uint64_t kora_u64_mod(uint64_t a, uint64_t b) {
    if (b == 0) {
        kora_trap("modulo by zero");
    }
    return a % b;
}

/* =========================================================================
 * Bounds Checks (arrays and slices)
 * ========================================================================= */

static inline size_t kora_check_index(int64_t idx, size_t len) {
    if (idx < 0 || (uint64_t)idx >= (uint64_t)len) {
        kora_trap("index out of bounds");
    }
    return (size_t)idx;
}

static inline void kora_check_slice(int64_t start, int64_t end, size_t len) {
    if (start < 0 || end < start || (uint64_t)end > (uint64_t)len) {
        kora_trap("slice bounds out of range");
    }
}

/* =========================================================================
 * Checked Numeric Casts: Int -> Int
 * ========================================================================= */

static inline int8_t kora_i64_to_i8(int64_t x) {
    if (x < INT8_MIN || x > INT8_MAX) {
        kora_trap("integer cast to i8 out of range");
    }
    return (int8_t)x;
}

static inline int16_t kora_i64_to_i16(int64_t x) {
    if (x < INT16_MIN || x > INT16_MAX) {
        kora_trap("integer cast to i16 out of range");
    }
    return (int16_t)x;
}

static inline int32_t kora_i64_to_i32(int64_t x) {
    if (x < INT32_MIN || x > INT32_MAX) {
        kora_trap("integer cast to i32 out of range");
    }
    return (int32_t)x;
}

static inline uint8_t kora_i64_to_u8(int64_t x) {
    if (x < 0 || x > UINT8_MAX) {
        kora_trap("integer cast to u8 out of range");
    }
    return (uint8_t)x;
}

static inline uint16_t kora_i64_to_u16(int64_t x) {
    if (x < 0 || x > UINT16_MAX) {
        kora_trap("integer cast to u16 out of range");
    }
    return (uint16_t)x;
}

static inline uint32_t kora_i64_to_u32(int64_t x) {
    if (x < 0 || x > UINT32_MAX) {
        kora_trap("integer cast to u32 out of range");
    }
    return (uint32_t)x;
}

static inline uint64_t kora_i64_to_u64(int64_t x) {
    if (x < 0) {
        kora_trap("integer cast to u64 out of range");
    }
    return (uint64_t)x;
}

static inline int8_t kora_u64_to_i8(uint64_t x) {
    if (x > (uint64_t)INT8_MAX) {
        kora_trap("integer cast to i8 out of range");
    }
    return (int8_t)x;
}

static inline int16_t kora_u64_to_i16(uint64_t x) {
    if (x > (uint64_t)INT16_MAX) {
        kora_trap("integer cast to i16 out of range");
    }
    return (int16_t)x;
}

static inline int32_t kora_u64_to_i32(uint64_t x) {
    if (x > (uint64_t)INT32_MAX) {
        kora_trap("integer cast to i32 out of range");
    }
    return (int32_t)x;
}

static inline int64_t kora_u64_to_i64(uint64_t x) {
    if (x > (uint64_t)INT64_MAX) {
        kora_trap("integer cast to i64 out of range");
    }
    return (int64_t)x;
}

static inline uint8_t kora_u64_to_u8(uint64_t x) {
    if (x > UINT8_MAX) {
        kora_trap("integer cast to u8 out of range");
    }
    return (uint8_t)x;
}

static inline uint16_t kora_u64_to_u16(uint64_t x) {
    if (x > UINT16_MAX) {
        kora_trap("integer cast to u16 out of range");
    }
    return (uint16_t)x;
}

static inline uint32_t kora_u64_to_u32(uint64_t x) {
    if (x > UINT32_MAX) {
        kora_trap("integer cast to u32 out of range");
    }
    return (uint32_t)x;
}

/* =========================================================================
 * Checked Numeric Casts: Float -> Int (raw float bounds [MIN, MAX])
 * ========================================================================= */

static inline int8_t kora_f64_to_i8(double x) {
    if (isnan(x) || isinf(x) || x < -128.0 || x > 127.0) {
        kora_trap("float to i8 conversion out of range");
    }
    return (int8_t)x;
}

static inline int16_t kora_f64_to_i16(double x) {
    if (isnan(x) || isinf(x) || x < -32768.0 || x > 32767.0) {
        kora_trap("float to i16 conversion out of range");
    }
    return (int16_t)x;
}

static inline int32_t kora_f64_to_i32(double x) {
    if (isnan(x) || isinf(x) || x < -2147483648.0 || x > 2147483647.0) {
        kora_trap("float to i32 conversion out of range");
    }
    return (int32_t)x;
}

static inline int64_t kora_f64_to_i64(double x) {
    if (isnan(x) || isinf(x) || x < -9223372036854775808.0 || x >= 9223372036854775808.0) {
        kora_trap("float to i64 conversion out of range");
    }
    return (int64_t)x;
}

static inline uint8_t kora_f64_to_u8(double x) {
    if (isnan(x) || isinf(x) || x < 0.0 || x > 255.0) {
        kora_trap("float to u8 conversion out of range");
    }
    return (uint8_t)x;
}

static inline uint16_t kora_f64_to_u16(double x) {
    if (isnan(x) || isinf(x) || x < 0.0 || x > 65535.0) {
        kora_trap("float to u16 conversion out of range");
    }
    return (uint16_t)x;
}

static inline uint32_t kora_f64_to_u32(double x) {
    if (isnan(x) || isinf(x) || x < 0.0 || x > 4294967295.0) {
        kora_trap("float to u32 conversion out of range");
    }
    return (uint32_t)x;
}

static inline uint64_t kora_f64_to_u64(double x) {
    if (isnan(x) || isinf(x) || x < 0.0 || x >= 18446744073709551616.0) {
        kora_trap("float to u64 conversion out of range");
    }
    return (uint64_t)x;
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
 * Dynamic Allocation Runtime (gated behind KORA_USE_ALLOC)
 * ========================================================================= */
#ifdef KORA_USE_ALLOC

/* Allocator hooks: implemented by the hosted shim below, or by the embedder
 * when compiling with -DKORA_FREESTANDING -DKORA_USE_ALLOC.
 * Contract:
 *   - kora_alloc(0) returns NULL.
 *   - kora_realloc(NULL, n) behaves like kora_alloc(n).
 *   - kora_free(NULL) is a safe no-op. */
void *kora_alloc(size_t size);
void *kora_realloc(void *ptr, size_t size);
void kora_free(void *ptr);

static inline size_t kora_checked_mul_size(size_t count, size_t elem_size) {
    if (count != 0 && elem_size > SIZE_MAX / count) {
        kora_trap("allocation size overflow");
    }
    return count * elem_size;
}

/* --- Arena --- */

typedef struct {
    uint8_t *data;
    size_t used;
    size_t cap;
} kora_arena;

static inline kora_arena kora_arena_new(int64_t cap_bytes) {
    if (cap_bytes < 0) {
        kora_trap("arena capacity cannot be negative");
    }
    if (cap_bytes == 0) {
        return (kora_arena){ NULL, 0, 0 };
    }
    if ((uint64_t)cap_bytes > (uint64_t)SIZE_MAX) {
        kora_trap("arena capacity overflow");
    }
    size_t cap = (size_t)cap_bytes;
    uint8_t *data = (uint8_t *)kora_alloc(cap);
    return (kora_arena){ data, 0, cap };
}

static inline void kora_arena_reset(kora_arena *a) {
    a->used = 0;
}

static inline int64_t kora_arena_used(const kora_arena *a) {
    return (int64_t)a->used;
}

static inline int64_t kora_arena_cap(const kora_arena *a) {
    return (int64_t)a->cap;
}

static inline void kora_drop_Arena(kora_arena *a) {
    if (a->data != NULL) {
        kora_free(a->data);
    }
    a->data = NULL;
    a->used = 0;
    a->cap = 0;
}

static inline void *kora_arena_alloc_bytes(kora_arena *a, size_t size) {
    if (size == 0) {
        return NULL;
    }
    size_t align = _Alignof(max_align_t);
    size_t rem = a->used % align;
    size_t pad = (rem == 0) ? 0 : (align - rem);
    if (pad > SIZE_MAX - a->used) {
        kora_trap("arena out of memory");
    }
    size_t aligned = a->used + pad;
    if (size > SIZE_MAX - aligned || aligned + size > a->cap) {
        kora_trap("arena out of memory");
    }
    void *ptr = a->data + aligned;
    a->used = aligned + size;
    return ptr;
}

/* --- Owned Growable String --- */

typedef struct {
    char *data;
    size_t len;
    size_t cap;
    kora_arena *arena;
} kora_string;

static inline kora_string kora_string_new(kora_arena *arena) {
    return (kora_string){ NULL, 0, 0, arena };
}

static inline void kora_string_reserve(kora_string *s, size_t needed) {
    if (needed == SIZE_MAX) {
        kora_trap("string capacity overflow");
    }
    size_t req = needed + 1; /* +1 for trailing '\0' */
    if (req <= s->cap) {
        return;
    }
    size_t new_cap = (s->cap == 0) ? 16 : s->cap;
    while (new_cap < req) {
        if (new_cap > SIZE_MAX / 2) {
            new_cap = req;
            break;
        }
        new_cap *= 2;
    }
    if (s->arena != NULL) {
        char *new_data = (char *)kora_arena_alloc_bytes(s->arena, new_cap);
        if (s->data != NULL && s->len > 0) {
            memcpy(new_data, s->data, s->len);
        }
        s->data = new_data;
        s->cap = new_cap;
    } else {
        s->data = (char *)kora_realloc(s->data, new_cap);
        s->cap = new_cap;
    }
}

static inline kora_string kora_string_from_str(kora_str view, kora_arena *arena) {
    kora_string s = { NULL, 0, 0, arena };
    if (view.len == 0) {
        return s;
    }
    kora_string_reserve(&s, view.len);
    memcpy(s.data, view.data, view.len);
    s.data[view.len] = '\0';
    s.len = view.len;
    return s;
}

static inline void kora_string_push_str(kora_string *dst, kora_str part) {
    if (part.len == 0) {
        return;
    }
    if (dst->len > SIZE_MAX - part.len) {
        kora_trap("string length overflow");
    }
    size_t new_len = dst->len + part.len;
    kora_string_reserve(dst, new_len);
    memcpy(dst->data + dst->len, part.data, part.len);
    dst->len = new_len;
    dst->data[new_len] = '\0';
}

static inline void kora_string_clear(kora_string *dst) {
    dst->len = 0;
    if (dst->data != NULL) {
        dst->data[0] = '\0';
    }
}

static inline kora_str kora_string_view(const kora_string *s) {
    if (s->len == 0 || s->data == NULL) {
        return (kora_str){ "", 0 };
    }
    return (kora_str){ s->data, s->len };
}

static inline bool kora_string_eq(kora_string a, kora_string b) {
    if (a.len != b.len) {
        return false;
    }
    if (a.len == 0) {
        return true;
    }
    return memcmp(a.data, b.data, a.len) == 0;
}

static inline void kora_drop_String(kora_string *s) {
    if (s->arena == NULL && s->data != NULL) {
        kora_free(s->data);
    }
    s->data = NULL;
    s->len = 0;
    s->cap = 0;
    s->arena = NULL;
}

#endif /* KORA_USE_ALLOC */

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

#ifdef KORA_USE_ALLOC
void *kora_alloc(size_t size) {
    if (size == 0) {
        return NULL;
    }
    void *p = malloc(size);
    if (p == NULL) {
        kora_trap("out of memory");
    }
    return p;
}

void *kora_realloc(void *ptr, size_t size) {
    if (ptr == NULL) {
        return kora_alloc(size);
    }
    if (size == 0) {
        free(ptr);
        return NULL;
    }
    void *p = realloc(ptr, size);
    if (p == NULL) {
        kora_trap("out of memory");
    }
    return p;
}

void kora_free(void *ptr) {
    if (ptr != NULL) {
        free(ptr);
    }
}
#endif /* KORA_USE_ALLOC */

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

static inline void kora_print_u64(uint64_t x) {
    char buf[64];
    int n = snprintf(buf, sizeof(buf), "%" PRIu64, x);
    if (n > 0) {
        kora_write_bytes(buf, (size_t)n);
    }
}

static inline void kora_println_u64(uint64_t x) {
    kora_print_u64(x);
    kora_write_bytes("\n", 1);
}

static inline void kora_print_f32(float x) {
    char buf[64];
    int n = snprintf(buf, sizeof(buf), "%.7g", (double)x);
    if (n > 0) {
        kora_write_bytes(buf, (size_t)n);
    }
}

static inline void kora_println_f32(float x) {
    kora_print_f32(x);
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
