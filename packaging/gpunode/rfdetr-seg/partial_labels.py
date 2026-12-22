"""Partial labels for RF-DETR-Seg (rfdetr 1.13.2): do not teach as background what nobody labelled.

Two optional fields in _annotations.coco.json (gpunode validates them, see docs/GPUNODE.md):

* annotation "no_mask": true - box and class are known, the shape is not. Box and class losses as usual, no mask
  loss, and the matcher does not compare masks for it.
* image "not_exhaustive_category_ids": [ids] - objects of these categories may be in the image without a label. An
  unmatched prediction of such a class adds nothing to the classification loss. RF-DETR scores every class with its
  own sigmoid, so the other classes of the same query are not touched.

In validation mAP both are ignore regions (COCO iscrowd): a detection on them is neither right nor wrong. For no_mask
that holds for the box mAP too, because rfdetr has one flag for both.

install() puts subclasses in place of four rfdetr classes, before the datasets and the model are built. train.py calls
it only when a dataset uses the fields; any other dataset trains with stock rfdetr.

Inside a target dict no_mask travels as iscrowd=1: rfdetr drops real crowd annotations before that point, filters
iscrowd together with the boxes in every augmentation, and its mAP already ignores such rows. The classes of an image
travel as one int64 bit mask without dimensions, since rfdetr would take a list as long as the box list for
per-object data and filter it.
"""
import json
from pathlib import Path

import torch
from rfdetr.datasets import coco
from rfdetr.models import lwdetr, matcher
from rfdetr.models.criterion import SetCriterion
from rfdetr.models.matcher import HungarianMatcher

MAX_CLASSES = 63  # bits of an int64 without its sign
OFF = -1e4  # as a logit: probability 0, so loss and gradient are exactly 0 (and it fits float16)


def uses_partial_labels(root):
    for split in ("train", "valid", "test"):
        f = Path(root) / split / "_annotations.coco.json"
        if not f.exists():
            continue
        d = json.loads(f.read_text())
        if any(im.get("not_exhaustive_category_ids") for im in d["images"]) or any(a.get("no_mask") for a in d["annotations"]):
            return True
    return False


class PartialCocoDetection(coco.CocoDetection):
    """Adds one whole-image crowd region per not-exhaustive class. ConvertCoco keeps them out of the targets; the mAP
    callback reads them back from the COCO API and ignores detections of that class in that image."""

    def __init__(self, *args, **kwargs):
        super().__init__(*args, **kwargs)
        next_id = max(self.coco.anns, default=0) + 1
        for im in self.coco.imgs.values():
            w, h = im.get("width"), im.get("height")
            for cat in im.get("not_exhaustive_category_ids") or ():
                region = {"id": next_id, "image_id": im["id"], "category_id": cat, "iscrowd": 1, "not_exhaustive": True,
                          "bbox": [0, 0, w, h], "area": w * h, "segmentation": [[0, 0, w, 0, w, h, 0, h]]}
                self.coco.anns[next_id] = region
                self.coco.imgToAnns[im["id"]].append(region)
                next_id += 1


class PartialConvertCoco(coco.ConvertCoco):
    def __call__(self, image, target):
        bits, anns = 0, []
        for a in target["annotations"]:
            if a.get("not_exhaustive"):
                label = a["category_id"] if self.cat2label is None else self.cat2label.get(a["category_id"])
                if label is None:  # a grouping category without annotations has no output to ignore
                    continue
                if label >= MAX_CLASSES:
                    raise ValueError(f"not_exhaustive_category_ids: at most {MAX_CLASSES} classes are supported")
                bits |= 1 << label
            elif a.get("no_mask"):
                x, y, w, h = a["bbox"]
                # The box stands in for the shape: crops then clip it like any mask, and the mAP has a region to
                # ignore. A negative area marks the row through ConvertCoco's own filtering.
                anns.append({**a, "segmentation": [[x, y, x + w, y, x + w, y + h, x, y + h]], "area": -w * h})
            else:
                anns.append(a)
        image, out = super().__call__(image, {**target, "annotations": anns})
        out["iscrowd"] = (out["area"] < 0).to(out["iscrowd"].dtype)
        out["area"] = out["area"].abs()
        out["not_exhaustive"] = torch.tensor(bits, dtype=torch.int64)
        return image, out


class PartialMatcher(HungarianMatcher):
    def _compute_mask_costs(self, outputs, targets):
        # the same cost for every query leaves the choice to class and box
        no_mask = torch.cat([t["iscrowd"] for t in targets]).bool()
        return tuple(c.masked_fill(no_mask.to(c.device), 0) for c in super()._compute_mask_costs(outputs, targets))


class PartialSetCriterion(SetCriterion):
    def loss_labels(self, outputs, targets, indices, num_boxes, log=True, matched_targets=None):
        logits = outputs["pred_logits"]
        bits = torch.stack([t["not_exhaustive"] for t in targets]).to(logits.device)
        classes = torch.arange(min(logits.shape[-1], MAX_CLASSES), device=logits.device)
        off = torch.zeros_like(logits, dtype=torch.bool)
        off[..., : len(classes)] = ((bits[:, None] >> classes) & 1).bool()[:, None]
        # an object that is labelled still trains its class
        if matched_targets is None:
            matched_targets = self._get_matched_targets(targets, indices)
        off[(*matched_targets.source_indices, matched_targets.labels)] = False
        outputs = {**outputs, "pred_logits": logits.masked_fill(off, OFF)}
        return super().loss_labels(outputs, targets, indices, num_boxes, log=log, matched_targets=matched_targets)

    def loss_masks(self, outputs, targets, indices, num_boxes):
        kept = []
        for t, (src, tgt) in zip(targets, indices):
            has_mask = t["iscrowd"][tgt.to(t["iscrowd"].device)] == 0
            kept.append((src[has_mask.to(src.device)], tgt[has_mask.to(tgt.device)]))
        return super().loss_masks(outputs, targets, kept, num_boxes)


def install():
    """Make rfdetr build its datasets, matcher and criterion from the classes above."""
    coco.CocoDetection, coco.ConvertCoco = PartialCocoDetection, PartialConvertCoco
    lwdetr.SetCriterion, matcher.HungarianMatcher = PartialSetCriterion, PartialMatcher
