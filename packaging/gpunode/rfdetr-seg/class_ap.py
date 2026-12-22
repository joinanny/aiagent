"""Validation AP per class for RF-DETR-Seg (rfdetr 1.13.2), and picking the checkpoint by some classes only.

rfdetr picks the checkpoint (and stops early) by the EMA model's mask mAP over all classes. With classes to select,
that becomes the mean mask AP of those classes: rfdetr's own support-gated mAP does the averaging and the monitoring,
and ClassAPEval only decides which classes count. The mAP over all classes is still logged and reported.
"""
import csv
import json
import math
from pathlib import Path

from rfdetr.training import trainer
from rfdetr.training.callbacks.coco_eval import COCOEvalCallback


class ClassAPEval(COCOEvalCallback):
    select = ()

    def _class_support(self, merged):
        support, eligible = super()._class_support(merged)
        if eligible is None:
            return support, eligible
        return support, {cid for cid, name in self._cat_id_to_name.items() if name in self.select}

    def _compute_and_log_ema_metrics(self, trainer, pl_module, split, *args, **kwargs):
        done, m = super()._compute_and_log_ema_metrics(trainer, pl_module, split, *args, **kwargs)
        if m is not None:  # rfdetr logs the box AP per class itself, not the mask AP
            for cid, ap in zip(m["classes"].reshape(-1).tolist(), m["segm_map_per_class"].reshape(-1)):
                pl_module.log(f"{split}/ema_segm_AP/{self._cat_id_to_name.get(cid, cid)}", ap)
        return done, m


def install(select):
    """Make rfdetr evaluate with ClassAPEval; returns the arguments model.train() needs for it."""
    trainer.COCOEvalCallback = type("ClassAPEval", (ClassAPEval,), {"select": tuple(select)})
    return {"log_per_class_metrics": True, "min_class_support": 1 if select else 0}


def check(data, select):
    """Stop before training when a selected class has no mask in valid/: it would have no AP to pick by."""
    if not select:
        return
    d = json.loads((Path(data) / "valid" / "_annotations.coco.json").read_text())
    names = {c["id"]: c["name"] for c in d["categories"]}
    have = {names.get(a["category_id"]) for a in d["annotations"] if not a.get("iscrowd") and not a.get("no_mask")}
    missing = [c for c in select if c not in have]
    if missing:
        raise SystemExit(f"select_classes: valid/ has no mask of {', '.join(missing)}, so it cannot pick a checkpoint")


def summary(metrics_csv, epoch, classes):
    """(mAP metrics, {class: {"box": AP, "mask": AP}}) of one epoch in rfdetr's metrics.csv, of the EMA model."""
    with open(metrics_csv, newline="") as f:
        rows = list(csv.DictReader(f))
    epoch = min(epoch, max(int(r["epoch"]) for r in rows))  # final weights are saved as one epoch further
    row = {k: float(v) for r in rows if int(r["epoch"]) == epoch for k, v in r.items() if v}
    ok = {k: round(v, 4) for k, v in row.items() if math.isfinite(v) and v >= 0}  # -1: nothing to measure it on
    per_class = {c: {kind: ok[f"val/{key}/{c}"] for kind, key in (("box", "ema_AP"), ("mask", "ema_segm_AP"))
                     if f"val/{key}/{c}" in ok} for c in classes}
    return {k: v for k, v in ok.items() if "mAP" in k and "AP/" not in k}, {c: v for c, v in per_class.items() if v}
