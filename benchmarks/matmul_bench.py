import time

n = 256
a = [[1.0] * n for _ in range(n)]
b = [[2.0] * n for _ in range(n)]
out = [[0.0] * n for _ in range(n)]

t0 = time.perf_counter()
for i in range(n):
    ai = a[i]
    oi = out[i]
    for k in range(n):
        aik = ai[k]
        bk = b[k]
        for j in range(n):
            oi[j] += aik * bk[j]
t1 = time.perf_counter()
print(f"python_ms: {(t1 - t0) * 1000.0:.2f}")
