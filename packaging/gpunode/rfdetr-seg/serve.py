"""gpunode recipe rfdetr-seg: serve one model version on a unix socket (no network in the container).

    GET  /health            -> {"ok": true}
    POST /predict?threshold=0.5   body: one image (JPEG/PNG bytes) -> detections with mask polygons
"""
import argparse
import io
import json
import os
import socketserver
from http.server import BaseHTTPRequestHandler
from urllib.parse import parse_qs, urlparse

ap = argparse.ArgumentParser()
ap.add_argument("--model", required=True, help="dir with model.pth and result.json")
ap.add_argument("--socket", required=True)
a = ap.parse_args()

import numpy as np  # noqa: E402
import supervision as sv  # noqa: E402
from PIL import Image  # noqa: E402
from rfdetr import RFDETRSegNano, RFDETRSegSmall  # noqa: E402

info = json.load(open(os.path.join(a.model, "result.json")))
classes = info["classes"]
cls = RFDETRSegNano if info.get("size") == "nano" else RFDETRSegSmall
kw = {"pretrain_weights": os.path.join(a.model, "model.pth"), "num_classes": len(classes)}
if info.get("resolution"):
    kw["resolution"] = info["resolution"]
model = cls(**kw)
model.optimize_for_inference() if hasattr(model, "optimize_for_inference") else None
MAX_BODY = 20 << 20


class H(BaseHTTPRequestHandler):
    def address_string(self):
        return "unix"

    def _json(self, code, obj):
        b = json.dumps(obj).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(b)))
        self.end_headers()
        self.wfile.write(b)

    def do_GET(self):
        if urlparse(self.path).path == "/health":
            return self._json(200, {"ok": True, "classes": classes})
        self._json(404, {"error": "not found"})

    def do_POST(self):
        u = urlparse(self.path)
        if u.path != "/predict":
            return self._json(404, {"error": "not found"})
        n = int(self.headers.get("Content-Length") or 0)
        if n <= 0 or n > MAX_BODY:
            return self._json(413, {"error": "send one image up to 20 MB"})
        try:
            img = Image.open(io.BytesIO(self.rfile.read(n))).convert("RGB")
            th = float(parse_qs(u.query).get("threshold", ["0.5"])[0])
            th = min(max(th, 0.01), 0.99)
        except Exception as e:
            return self._json(400, {"error": f"bad image: {e}"})
        det = model.predict(img, threshold=th)
        out = []
        for i in range(len(det)):
            c = int(det.class_id[i])
            d = {"class_id": c, "class": classes[c] if 0 <= c < len(classes) else str(c),
                 "score": round(float(det.confidence[i]), 4), "box": [round(float(x), 1) for x in det.xyxy[i]]}
            if det.mask is not None:
                d["polygons"] = [p.astype(int).tolist() for p in sv.mask_to_polygons(np.asarray(det.mask[i]))]
            out.append(d)
        self._json(200, {"width": img.width, "height": img.height, "detections": out})

    def log_message(self, fmt, *args):
        print("[serve]", fmt % args, flush=True)


class S(socketserver.ThreadingMixIn, socketserver.UnixStreamServer):
    daemon_threads = True


if os.path.exists(a.socket):
    os.unlink(a.socket)
srv = S(a.socket, H)
os.chmod(a.socket, 0o600)
print(f"=== GPUNODE SERVING {len(classes)} classes on {a.socket}", flush=True)
srv.serve_forever()
