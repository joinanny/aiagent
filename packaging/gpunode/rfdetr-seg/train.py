"""gpunode recipe rfdetr-seg: fine-tune RF-DETR-Seg on a COCO dataset mounted at --data.

Writes /out/model.pth (best checkpoint) and /out/result.json (classes, metrics),
which gpunode registers as a model version. Arguments are validated by gpunode.
"""
import argparse
import csv
import json
import os
import shutil
import time
from pathlib import Path

ap = argparse.ArgumentParser()
ap.add_argument("--data", required=True)
ap.add_argument("--out", required=True)
ap.add_argument("--size", default="nano", choices=["nano", "small"])
ap.add_argument("--resolution", type=int, default=0)
ap.add_argument("--epochs", type=int, default=20)
ap.add_argument("--batch", type=int, default=4)
ap.add_argument("--accum", type=int, default=4)
ap.add_argument("--lr", type=float, default=1e-4)
ap.add_argument("--patience", type=int, default=10)
ap.add_argument("--base", help="fine-tune from this checkpoint (a gpunode model version)")
a = ap.parse_args()

import torch  # noqa: E402
from rfdetr import RFDETRSegNano, RFDETRSegSmall  # noqa: E402

import partial_labels  # noqa: E402

torch.set_num_threads(2)
out = Path(a.out)
out.mkdir(parents=True, exist_ok=True)
cats = json.loads((Path(a.data) / "train" / "_annotations.coco.json").read_text())["categories"]
classes = [c["name"] for c in sorted(cats, key=lambda c: c["id"])]
partial = partial_labels.uses_partial_labels(a.data)
if partial:
    partial_labels.install()
print(f"=== GPUNODE partial labels: {'on' if partial else 'none in this dataset, stock rfdetr losses'}", flush=True)

cls = RFDETRSegNano if a.size == "nano" else RFDETRSegSmall
kw = {"pretrain_weights": a.base or f"/opt/weights/rf-detr-seg-{a.size}.pt"}
if a.resolution:
    kw["resolution"] = a.resolution
model = cls(**kw)
t0 = time.time()
model.train(dataset_dir=a.data, output_dir=str(out), epochs=a.epochs, batch_size=a.batch, grad_accum_steps=a.accum,
            lr=a.lr, num_workers=2, early_stopping=True, early_stopping_patience=a.patience,
            tensorboard=False, progress_bar=None, device="cuda")
train_s = round(time.time() - t0, 1)

best = next((out / n for n in ("checkpoint_best_total.pth", "checkpoint_best_ema.pth", "checkpoint_best_regular.pth",
                               "checkpoint.pth") if (out / n).exists()), None)
if best is None:
    raise SystemExit("no checkpoint written")
shutil.copyfile(best, out / "model.pth")
for f in list(out.glob("*.pth")) + list(out.glob("*.ckpt")):  # ~1 GB of other checkpoints per job
    if f.name != "model.pth":
        f.unlink()

metrics = {}
mcsv = next(iter(sorted(out.rglob("metrics.csv"))), None)
if mcsv:
    rows = list(csv.DictReader(mcsv.open()))
    for row in rows:  # keep the last non-empty value of each mAP column
        for k, v in row.items():
            if k and "mAP" in k and v not in ("", None):
                try:
                    metrics[k] = round(float(v), 4)
                except ValueError:
                    pass
peak = round(torch.cuda.max_memory_reserved() / 2**20) if torch.cuda.is_available() else 0
result = {"recipe": "rfdetr-seg", "size": a.size, "resolution": a.resolution or None, "classes": classes,
          "epochs": a.epochs, "batch": a.batch, "train_s": train_s, "peak_reserved_mib": peak,
          "checkpoint": best.name, "partial_labels": partial, "metrics": metrics}
(out / "result.json").write_text(json.dumps(result, indent=1))
print("=== GPUNODE RESULT", json.dumps(result), flush=True)
