"""Tests for partial_labels.py. They need rfdetr, so run them in the recipe image (CPU, no network):

    podman run --rm --network=none -v "$PWD/packaging/gpunode/rfdetr-seg:/src:ro" -w /src \
        --entrypoint python localhost/gpunode/rfdetr-seg:2 -m unittest -v test_partial_labels
"""
import json
import tempfile
import unittest
from pathlib import Path

import torch
from PIL import Image
from rfdetr.config import RFDETRSegNanoConfig, SegmentationTrainConfig
from rfdetr.datasets import coco
from rfdetr.datasets.kornia_transforms import collate_boxes, collate_masks, unpack_boxes
from rfdetr.models import lwdetr, matcher
from rfdetr.training.callbacks.coco_eval import COCOEvalCallback
from rfdetr.training.coco_map import MeanAveragePrecision
from rfdetr.utilities import box_ops
from rfdetr.utilities.tensors import pack_targets

import partial_labels

FLAME, SMOKE, STACK = 0, 1, 2
SIZE = 24  # px of the test masks
Q = 6  # queries per image


def boxes(*xyxy):
    b = torch.tensor(xyxy, dtype=torch.float32).reshape(-1, 4) / SIZE
    return torch.stack([(b[:, 0] + b[:, 2]) / 2, (b[:, 1] + b[:, 3]) / 2, b[:, 2] - b[:, 0], b[:, 3] - b[:, 1]], 1)


def target(rects, labels, no_mask=(), not_exhaustive=()):
    masks = torch.zeros(len(rects), SIZE, SIZE, dtype=torch.bool)
    for m, (x0, y0, x1, y1) in zip(masks, rects):
        m[y0:y1, x0:x1] = True
    return {"boxes": boxes(*rects), "labels": torch.tensor(labels, dtype=torch.int64), "masks": masks,
            "iscrowd": torch.tensor([int(i in no_mask) for i in range(len(rects))], dtype=torch.int64),
            "not_exhaustive": torch.tensor(sum(1 << c for c in not_exhaustive), dtype=torch.int64)}


A, B, C = (0, 0, 8, 8), (12, 12, 22, 20), (2, 14, 8, 22)


def outputs(batch=2, layers=3, near=(A, B, C)):
    """Random predictions whose first queries sit on the rects in near, so the matching is unambiguous."""
    g = torch.Generator().manual_seed(7)
    outs, leaves = [], []
    for _ in range(layers):
        logits = torch.randn(batch, Q, 4, generator=g) - 1
        bx = torch.rand(batch, Q, 4, generator=g) * 0.02 + torch.tensor([0.9, 0.05, 0.05, 0.05])
        bx[:, : len(near)] = boxes(*near) + 0.01
        spatial = torch.randn(batch, 8, SIZE, SIZE, generator=g)
        query = torch.randn(batch, Q, 8, generator=g)
        leaf = [t.requires_grad_() for t in (logits, bx, spatial, query, torch.zeros(1))]
        leaves.append(leaf)
        outs.append({"pred_logits": leaf[0], "pred_boxes": leaf[1],
                     "pred_masks": {"spatial_features": leaf[2], "query_features": leaf[3], "bias": leaf[4]}})
    return {**outs[0], "aux_outputs": outs[1:-1], "enc_outputs": outs[-1]}, leaves


def criterion():
    """The criterion rfdetr itself builds for a segmentation run."""
    c, _ = lwdetr.build_criterion_from_config(
        RFDETRSegNanoConfig(num_classes=3, device="cpu"), SegmentationTrainConfig(dataset_dir=".", output_dir="."))
    c.group_detr = 1
    return c.train()


def step(crit, targets, num_boxes=None):
    """Weighted loss terms, and per layer the gradients of logits, boxes, spatial and query features."""
    out, leaves = outputs(len(targets))
    torch.manual_seed(3)
    losses = crit(out, targets, num_boxes=num_boxes)
    sum(losses[k] * w for k, w in crit.weight_dict.items() if k in losses).backward()
    return losses, [[torch.zeros_like(t) if t.grad is None else t.grad for t in leaf] for leaf in leaves]


class Patched(unittest.TestCase):
    def assertSame(self, x, y, msg=None):
        """Equal up to float noise: stock against stock already differs by 1e-8 on a CPU."""
        torch.testing.assert_close(x, y, rtol=1e-5, atol=1e-6, msg=msg and (lambda m: f"{msg}\n{m}"))

    def setUp(self):
        self.stock = criterion()
        saved = [(m, n, getattr(m, n)) for m, n in ((coco, "CocoDetection"), (coco, "ConvertCoco"),
                                                    (lwdetr, "SetCriterion"), (matcher, "HungarianMatcher"))]
        self.addCleanup(lambda: [setattr(*s) for s in saved])
        partial_labels.install()
        self.partial = criterion()


class Loss(Patched):
    def test_rfdetr_builds_the_patched_criterion_and_matcher(self):
        self.assertIsInstance(self.partial, partial_labels.PartialSetCriterion)
        self.assertIsInstance(self.partial.matcher, partial_labels.PartialMatcher)
        self.assertNotIsInstance(self.stock, partial_labels.PartialSetCriterion)

    def test_fully_labelled_batch_trains_as_stock(self):
        targets = [target([A, B], [FLAME, STACK]), target([C], [SMOKE])]
        ls, gs = step(self.stock, targets)
        lp, gp = step(self.partial, targets)
        self.assertEqual(ls.keys(), lp.keys())
        for k in ls:
            self.assertSame(ls[k], lp[k], k)
        for a, b in zip(gs, gp):
            for x, y in zip(a, b):
                self.assertSame(x, y)

    def test_class_not_annotated_gets_no_gradient_and_the_rest_is_unchanged(self):
        def targets(ign):
            return [target([A], [FLAME], not_exhaustive=ign), target([B], [STACK])]
        ls, gs = step(self.stock, targets(()))
        lp, gp = step(self.partial, targets((STACK,)))
        for layer, (s, p) in enumerate(zip(gs, gp)):
            self.assertGreater(s[0][0, :, STACK].abs().min().item(), 0, "stock does teach it as background")
            self.assertEqual(p[0][0, :, STACK].abs().max().item(), 0, f"layer {layer}")
            others = [FLAME, SMOKE, 3]
            self.assertSame(s[0][0][:, others], p[0][0][:, others])
            self.assertSame(s[0][1], p[0][1], "the other image is unchanged")
            for x, y in zip(s[1:], p[1:]):
                self.assertSame(x, y, "box and mask gradients are unchanged")
        self.assertLess(lp["loss_ce"].item(), ls["loss_ce"].item(), "the ignored part leaves the loss value too")

    def test_labelled_object_of_a_not_exhaustive_class_still_trains(self):
        _, gs = step(self.stock, [target([A], [STACK])])
        _, gp = step(self.partial, [target([A], [STACK], not_exhaustive=(STACK,))])
        for s, p in zip(gs, gp):
            self.assertSame(s[0][0, 0], p[0][0, 0], "query 0 is matched to it")
            self.assertGreater(p[0][0, 0, STACK].abs().item(), 0)
            self.assertEqual(p[0][0, 1:, STACK].abs().max().item(), 0)

    def test_no_mask_object_trains_box_and_class_but_not_the_mask(self):
        _, gs = step(self.stock, [target([A, B], [FLAME, SMOKE])])
        _, gp = step(self.partial, [target([A, B], [FLAME, SMOKE], no_mask=(1,))])
        # reference for the mask loss of A: stock on a batch without B, same denominator
        _, ref = step(self.stock, [target([A], [FLAME])], num_boxes=2.0)
        for s, p, r in zip(gs, gp, ref):
            self.assertSame(s[0], p[0], "class gradients are unchanged")
            self.assertSame(s[1], p[1], "box gradients are unchanged")
            self.assertGreater(p[1][0, 1].abs().sum().item(), 0)
            self.assertGreater(s[3][0, 1].abs().sum().item(), 0, "stock does teach the rectangle")
            self.assertEqual(p[3][0, 1].abs().max().item(), 0)
            self.assertSame(p[3][0, 0], r[3][0, 0])
            self.assertSame(p[2], r[2])

    def test_batch_with_only_no_mask_objects(self):
        losses, g = step(self.partial, [target([A], [FLAME], no_mask=(0,)), target([], [])])
        self.assertEqual(losses["loss_mask_ce"].item() + losses["loss_mask_dice"].item(), 0)
        for p in g:
            self.assertTrue(torch.isfinite(p[0]).all())
            self.assertEqual(p[3].abs().max().item(), 0)

    def test_half_precision_logits(self):
        out, leaves = outputs(1, 2)
        out["pred_logits"] = out["pred_logits"].half()
        t = [target([A], [FLAME], not_exhaustive=(STACK,))]
        idx = [(torch.tensor([0]), torch.tensor([0]))]
        loss = self.partial.loss_labels(out, t, idx, torch.tensor(1.0))["loss_ce"]
        loss.backward()
        self.assertTrue(torch.isfinite(loss))
        self.assertEqual(leaves[0][0].grad[0, :, STACK].abs().max().item(), 0)

    def test_matching_ignores_the_unknown_shape(self):
        def match(crit, no_mask):
            # both queries fit the box equally; only query 1 predicts the whole rectangle as mask
            bx = boxes(B, B)[None]
            pred = torch.full((1, 2, SIZE, SIZE), -9.0)
            pred[0, 1, B[1]:B[3], B[0]:B[2]] = 9.0
            logits = torch.zeros(1, 2, 4)
            logits[0, 0, SMOKE] = 0.5  # query 0 is slightly better on class
            out = {"pred_logits": logits, "pred_boxes": bx, "pred_masks": pred}
            return crit.matcher(out, [target([B], [SMOKE], no_mask=no_mask)])[0][0].tolist()
        self.assertEqual(match(self.stock, ()), [1])
        self.assertEqual(match(self.partial, ()), [1])
        self.assertEqual(match(self.partial, (0,)), [0])


def write_dataset(root, images, cats=(3, 5, 9)):
    """images: per image (annotations, not_exhaustive_category_ids); an annotation is (category, xywh, polygon | None)."""
    for split in ("train", "valid"):
        d = Path(root) / split
        d.mkdir(parents=True)
        doc = {"images": [], "annotations": [],
               "categories": [{"id": c, "name": f"c{c}", "supercategory": f"c{c}"} for c in cats]}
        for i, (anns, ne) in enumerate(images):
            Image.new("RGB", (64, 48)).save(d / f"{i}.jpg")
            im = {"id": i, "file_name": f"{i}.jpg", "width": 64, "height": 48}
            doc["images"].append({**im, "not_exhaustive_category_ids": ne} if ne else im)
            for cat, (x, y, w, h), poly in anns:
                a = {"id": len(doc["annotations"]), "image_id": i, "category_id": cat, "bbox": [x, y, w, h],
                     "area": w * h, "iscrowd": 0, "segmentation": [poly] if poly else []}
                doc["annotations"].append(a if poly else {**a, "no_mask": True})
        (d / "_annotations.coco.json").write_text(json.dumps(doc))


def tri(x, y, w, h):
    return [x, y, x + w, y, x, y + h]


R1, R2, R3 = (4, 4, 20, 16), (30, 20, 24, 20), (40, 2, 18, 14)
IMAGES = [([(3, R1, tri(*R1)), (5, R2, None), (9, R3, tri(*R3))], []),
          ([(5, R2, None)], [9]),
          ([], [3, 9]),
          ([(3, R1, tri(*R1)), (5, R2, None)], [9])]


class Data(Patched):
    def setUp(self):
        super().setUp()
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        write_dataset(self.root, IMAGES)

    def dataset(self, split, transforms=None):
        d = self.root / split
        return coco.CocoDetection(d, d / "_annotations.coco.json", transforms, include_masks=True, remap_category_ids=True)

    def test_detects_partial_labels(self):
        self.assertTrue(partial_labels.uses_partial_labels(self.root))
        with tempfile.TemporaryDirectory() as plain:
            write_dataset(plain, [([(3, R1, tri(*R1))], [])])
            self.assertFalse(partial_labels.uses_partial_labels(plain))

    def test_targets_carry_the_flags(self):
        ds = self.dataset("train")
        t = [ds[i][1] for i in range(len(IMAGES))]
        self.assertEqual([x["labels"].tolist() for x in t], [[0, 1, 2], [1], [], [0, 1]])
        self.assertEqual([x["iscrowd"].tolist() for x in t], [[0, 1, 0], [1], [], [0, 1]])
        self.assertEqual([x["not_exhaustive"].item() for x in t], [0, 4, 5, 4])
        self.assertEqual(t[0]["area"].tolist(), [320, 480, 252])
        x, y, w, h = R2  # the box stands in for the shape, so crops and the mAP ignore region work
        self.assertEqual(int(t[0]["masks"][1].sum()), w * h)
        self.assertTrue(t[0]["masks"][1, y:y + h, x:x + w].all())

    def test_flags_survive_augmentation_and_packing(self):
        pipe = coco.make_coco_transforms_square_div_64("train", 384, multi_scale=False)
        ds = self.dataset("train", pipe)
        torch.manual_seed(0)
        dropped = 0
        for _ in range(12):
            batch = [ds[i][1] for i in range(len(IMAGES))]
            packed = pack_targets(batch).to_list(torch.device("cpu"))
            for t in (*batch, *packed):
                self.assertEqual(t["iscrowd"].tolist(), [int(x == 1) for x in t["labels"].tolist()])
                self.assertEqual(t["not_exhaustive"].ndim, 0)
            self.assertEqual([t["not_exhaustive"].item() for t in packed], [0, 4, 5, 4])
            dropped += sum(len(a) for a, _ in IMAGES) - sum(len(t["labels"]) for t in batch)
        self.assertGreater(dropped, 0, "no crop dropped an object; the test did not exercise the filter")

    def test_flags_survive_the_gpu_augmentation_unpack(self):
        ds = self.dataset("train")
        batch = [ds[i][1] for i in range(len(IMAGES))]
        padded, valid = collate_boxes(batch, torch.device("cpu"))
        masks = collate_masks(batch, torch.device("cpu"), n_max=valid.shape[1], image_height=48, image_width=64)
        padded[:, 0] = 0  # the first object of every image leaves the canvas
        masks[:, 0] = 0
        out = unpack_boxes(padded, valid, batch, 48, 64, masks_aug=masks)
        self.assertEqual([t["labels"].tolist() for t in out], [[1, 2], [], [], [1]])
        self.assertEqual([t["iscrowd"].tolist() for t in out], [[1, 0], [], [], [1]])
        self.assertEqual([t["not_exhaustive"].item() for t in out], [0, 4, 5, 4])

    def test_validation_map_ignores_what_was_not_annotated(self):
        ds = self.dataset("valid")
        targets = []
        for i in range(len(IMAGES)):
            t = ds[i][1]
            t["boxes"] = box_ops.box_xyxy_to_cxcywh(t["boxes"]) / torch.tensor([64, 48, 64, 48])
            targets.append(t)
        cb = COCOEvalCallback.__new__(COCOEvalCallback)
        preds = []
        for t in targets:  # perfect on every shape, a triangle where only the box is known ...
            m = t["masks"].clone()
            for k in range(len(m)):
                if t["iscrowd"][k]:
                    m[k] = torch.triu(m[k])
            wh = torch.tensor([64, 48, 64, 48])
            bx = box_ops.box_cxcywh_to_xyxy(t["boxes"]) * wh if len(m) else torch.zeros(0, 4)
            preds.append({"boxes": bx, "labels": t["labels"], "masks": m, "scores": torch.full((len(m),), 0.5)})
        fp = torch.zeros(1, 48, 64, dtype=torch.bool)
        fp[0, 2:20, 30:36] = True  # ... plus a confident class 2 where class 2 was not annotated
        preds[1] = {"boxes": torch.cat([preds[1]["boxes"], torch.tensor([[30.0, 2, 36, 20]])]),
                    "labels": torch.cat([preds[1]["labels"], torch.tensor([2])]),
                    "masks": torch.cat([preds[1]["masks"], fp]), "scores": torch.tensor([0.5, 0.9])}

        def ap(regions, tgts):
            metric = MeanAveragePrecision(iou_type=("bbox", "segm"), class_metrics=True)
            metric.update(preds, cb._convert_targets(tgts, preds, crowd_regions=regions))
            r = metric.compute()
            per = dict(zip(r["classes"].tolist(), zip(r["bbox_map_per_class"].tolist(), r["segm_map_per_class"].tolist())))
            return per
        got = ap(coco.crowd_regions_from_coco(ds.coco), targets)
        for v in (*got[0], *got[2]):
            self.assertAlmostEqual(v, 1.0, places=4)
        plain = ap({}, [{**t, "iscrowd": torch.zeros_like(t["iscrowd"])} for t in targets])
        self.assertLess(plain[2][1], 0.9, "without the region the prediction counts as wrong")
        self.assertLess(plain[1][1], 0.9, "without the flag the rectangle counts as the true shape")
        self.assertEqual(got[1][1], -1.0, "class 1 has boxes only: no mask AP rather than a wrong one")


if __name__ == "__main__":
    unittest.main()
