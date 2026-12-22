# Cooperative VRAM cap: gpunode sets GPUNODE_VRAM_FRACTION to the share of the
# card the job reserved. HAMi-core does not work under WSL, so this is a hint
# the job's own code honours; the gpunode watchdog stops jobs that overrun.
import os

_f = os.environ.get("GPUNODE_VRAM_FRACTION")
if _f:
    try:
        import torch

        if torch.cuda.is_available():
            torch.cuda.set_per_process_memory_fraction(min(max(float(_f), 0.05), 1.0))
    except Exception as e:  # never stop the job over the hint
        print(f"[gpunode] memory fraction not set: {e}", flush=True)
