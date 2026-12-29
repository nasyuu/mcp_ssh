"""Measure fresh CLI processes, without flushing the host's filesystem cache."""
import os
from pathlib import Path
import statistics
import subprocess
import sys
import tempfile
import time

binary = Path(sys.argv[1]).resolve(strict=True)
with tempfile.TemporaryDirectory() as home:
    env = {"HOME": home, "XDG_CONFIG_HOME": home, "PATH": os.defpath}

    def measure():
        start = time.perf_counter_ns()
        output = subprocess.check_output(
            [str(binary), "version"], env=env, cwd=home, timeout=10
        )
        elapsed = time.perf_counter_ns() - start
        if not output.startswith(b"mssh "):
            raise ValueError("unexpected version response")
        return elapsed / 1e6

    warmup = measure()
    samples = [measure() for _ in range(100)]
    print(f"# binary_bytes={binary.stat().st_size} warmup_ms={warmup:.3f}")
    print(f"# median_ms={statistics.median(samples):.3f} p95_ms={sorted(samples)[94]:.3f}")
    print("sample,elapsed_ms")
    for i, value in enumerate(samples, 1):
        print(f"{i},{value:.3f}")
