"""Tests for class_ap.py. They need rfdetr, so run them in the recipe image (CPU, no network):

    podman run --rm --network=none -v "$PWD/packaging/gpunode/rfdetr-seg:/src:ro" -w /src \
        --entrypoint python localhost/gpunode/rfdetr-seg:3 -m unittest -v test_class_ap
"""
import json
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace

import torch
from rfdetr.config import RFDETRSegNanoConfig, SegmentationTrainConfig
from rfdetr.training import trainer as rftrainer
from rfdetr.training.callbacks.best_model import BestModelCallback, RFDETREarlyStopping
from rfdetr.training.callbacks.coco_eval import COCOEvalCallback

import class_ap

NAMES = {0: "flame", 1: "smoke", 2: "flare_stack"}
SIZE = 40


def square(side):
    m = torch.zeros(SIZE, SIZE, dtype=torch.bool)
    m[2:2 + side, 2:2 + side] = True
    return m


def shape(label, side):
    """One object, or one detection of it: a square mask with its box."""
    return {"boxes": torch.tensor([[2.0, 2, 2 + side, 2 + side]]), "labels": torch.tensor([label]), "masks": square(side)[None]}


class Module:
    """Collects what the callback logs (metrics.csv in a real run)."""

    def __init__(self):
        self.logged = {}
        self.device = torch.device("cpu")
        self.model_config = RFDETRSegNanoConfig(num_classes=3, device="cpu")

    def log(self, key, value, **_):
        self.logged[key] = float(value)


class Selection(unittest.TestCase):
    def setUp(self):
        self.addCleanup(setattr, rftrainer, "COCOEvalCallback", rftrainer.COCOEvalCallback)

    def callbacks(self, select):
        kw = class_ap.install(select)
        with tempfile.TemporaryDirectory() as d:
            tc = SegmentationTrainConfig(dataset_dir=d, output_dir=d, tensorboard=False, early_stopping=True, **kw)
            cbs = rftrainer.build_trainer(tc, RFDETRSegNanoConfig(num_classes=3, device="cpu"), accelerator="cpu").callbacks
        return [next(c for c in cbs if isinstance(c, t)) for t in (COCOEvalCallback, BestModelCallback, RFDETREarlyStopping)]

    def epoch(self, ev, detected):
        """One validation epoch where class label is found as a square of side detected[label]; the truth is 20."""
        mod, tr = Module(), SimpleNamespace(callback_metrics={}, progress_bar_callback=None, callbacks=[], current_epoch=0)
        ev._cat_id_to_name = NAMES
        ev.setup(tr, mod, "fit")
        ev._prepare_ema_metric(SimpleNamespace(callbacks=[]))
        if ev.map_metric_ema is None:  # no EMA callback in this fake trainer
            ev.map_metric_ema = type(ev.map_metric)(iou_type=["bbox", "segm"], class_metrics=True, sync_on_compute=False,
                                                    max_detection_thresholds=[1, 10, 500], backend="vernier")
        ev._ema_has_updates = True
        for label, side in detected.items():
            p = {**shape(label, side), "scores": torch.tensor([0.9])}
            t = {**shape(label, 20), "iscrowd": torch.tensor([0]), "area": torch.tensor([400.0])}
            ev.map_metric_ema.update([p], [t])
        ev._compute_and_log(tr, mod, "val")
        return mod.logged, tr.callback_metrics

    # epoch 1 gains more on flare_stack than it loses on flame
    EPOCHS = ({0: 19, 1: 18, 2: 15}, {0: 17, 1: 18, 2: 20})

    def test_default_picks_by_all_classes(self):
        ev, best, stop = self.callbacks([])
        self.assertEqual(best._monitor_ema, "val/ema_segm_mAP_50_95")
        a, b = (self.epoch(ev, e)[1][best._monitor_ema].item() for e in self.EPOCHS)
        self.assertLess(a, b)

    def test_select_picks_by_the_named_classes(self):
        ev, best, stop = self.callbacks(["flame", "smoke"])
        self.assertEqual(best._monitor_ema, stop._monitor_ema)
        got = [self.epoch(ev, e) for e in self.EPOCHS]
        a, b = (cm[best._monitor_ema].item() for _, cm in got)
        self.assertGreater(a, b, "flare_stack must not pull the choice to epoch 1")
        log = got[0][0]
        self.assertAlmostEqual(a, (log["val/ema_segm_AP/flame"] + log["val/ema_segm_AP/smoke"]) / 2, places=5)
        self.assertNotAlmostEqual(a, got[0][1]["val/ema_segm_mAP_50_95"].item(), places=3,
                                  msg="the mAP over all classes is still reported as such")

    def test_logs_box_and_mask_ap_of_every_class(self):
        for select in ([], ["smoke"]):
            log, _ = self.epoch(self.callbacks(select)[0], self.EPOCHS[0])
            for name in NAMES.values():
                self.assertGreater(log[f"val/ema_AP/{name}"], 0)
                self.assertGreater(log[f"val/ema_segm_AP/{name}"], 0)


class Check(unittest.TestCase):
    def valid(self, anns):
        d = tempfile.TemporaryDirectory()
        self.addCleanup(d.cleanup)
        (Path(d.name) / "valid").mkdir()
        cats = [{"id": 5 + i, "name": n} for i, n in NAMES.items()]
        (Path(d.name) / "valid" / "_annotations.coco.json").write_text(
            json.dumps({"images": [], "categories": cats, "annotations": anns}))
        return d.name

    def test_a_selected_class_needs_a_mask_in_valid(self):
        d = self.valid([{"category_id": 5, "iscrowd": 0}, {"category_id": 6, "no_mask": True}, {"category_id": 7, "iscrowd": 1}])
        class_ap.check(d, [])
        class_ap.check(d, ["flame"])
        for name in ("smoke", "flare_stack"):
            with self.assertRaisesRegex(SystemExit, name):
                class_ap.check(d, ["flame", name])


class Summary(unittest.TestCase):
    CSV = """epoch,train/loss,val/ema_AP/flame,val/ema_AP/smoke,val/ema_segm_AP/flame,val/ema_segm_mAP_50_95
0,,0.31,-1,0.21,0.2
0,4.5,,,,
1,,0.11,nan,0.12,0.4
1,3.5,,,,
"""

    def test_reports_the_epoch_of_the_checkpoint(self):
        with tempfile.TemporaryDirectory() as d:
            f = Path(d) / "metrics.csv"
            f.write_text(self.CSV)
            metrics, per_class = class_ap.summary(f, 0, ["flame", "smoke"])
            self.assertEqual(metrics, {"val/ema_segm_mAP_50_95": 0.2})
            self.assertEqual(per_class, {"flame": {"box": 0.31, "mask": 0.21}})  # smoke: nothing to measure, so absent
            json.dumps([metrics, per_class], allow_nan=False)
            # no epoch ever scored above 0: rfdetr saves the final weights and counts one epoch further
            self.assertEqual(class_ap.summary(f, 2, ["flame"]), class_ap.summary(f, 1, ["flame"]))


if __name__ == "__main__":
    unittest.main()
