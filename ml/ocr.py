"""Japanese OCR provider. Convert model output to text, confidence and unit boxes."""
import math
import os
import struct

import numpy as np


def _decode_png(data):
    import cv2
    return cv2.imdecode(np.frombuffer(data, np.uint8), cv2.IMREAD_COLOR)


class Rapid:
    def __init__(self, device, threads):
        from rapidocr import LangRec, RapidOCR
        self.device = device
        self.params = {
            "Global.log_level": "error", "Global.use_cls": False,
            "Rec.lang_type": LangRec.JAPAN,
            "EngineConfig.onnxruntime.intra_op_num_threads": threads,
            "EngineConfig.onnxruntime.inter_op_num_threads": 1,
            "EngineConfig.onnxruntime.use_cuda": device == "cuda",
        }
        self.reader = RapidOCR(params=self.params)
        # RapidOCR lazily creates both sessions. Test the actual providers,
        # because ONNX Runtime can continue on CPU when CUDA fails to load.
        probe = np.zeros((60, 300, 3), np.uint8)
        self.reader(probe, use_det=False, use_cls=False)
        self.reader(probe, use_det=True, use_cls=False)
        self.check(self.reader.text_det)
        self.check(self.reader.text_rec)

    def check(self, model):
        expected = "CUDAExecutionProvider" if self.device == "cuda" else "CPUExecutionProvider"
        if model.session.session.get_providers()[0] != expected:
            raise RuntimeError("Requested provider unavailable")

    def read(self, op, image):
        if op == "gate":
            # Reuse the warm text_det session instead of allocating a second ONNX
            # session/CUDA arena: cap the long side at 1024 px before detection.
            h, w = image.shape[:2]
            longest = max(h, w)
            if longest > 1024:
                import cv2
                scale = 1024.0 / longest
                image = cv2.resize(image, (max(1, int(w * scale)), max(1, int(h * scale))),
                                   interpolation=cv2.INTER_AREA)
            result = self.reader(image, use_det=True, use_rec=False, use_cls=False)
            return {"present": result.boxes is not None and len(result.boxes) > 0}
        result = self.reader(image, use_det=op != "line", use_cls=False)
        h, w = image.shape[:2]
        lines = []
        for index, (text, score) in enumerate(zip(result.txts or (), result.scores or ())):
            if len(lines) >= 64:
                break
            cleaned = str(text).strip()[:1000]
            if not cleaned:
                continue
            try:
                val = float(score)
            except (TypeError, ValueError):
                continue
            if not math.isfinite(val):
                continue
            item = {"text": cleaned, "score": max(0.0, min(1.0, val))}
            if op == "locate":
                if result.boxes is None or index >= len(result.boxes):
                    continue
                box = result.boxes[index]
                xy = np.concatenate((box.min(0), box.max(0))) / [w, h, w, h]
                if not np.all(np.isfinite(xy)):
                    continue
                item["box"] = np.clip(xy, 0, 1).tolist()
            lines.append(item)
        return {"lines": lines}


PROVIDERS = {"rapidocr": Rapid}


class Engine:
    def __init__(self, device, threads):
        import cv2
        cv2.setNumThreads(1)
        self.provider = PROVIDERS[os.getenv("KARASU_OCR_PROVIDER", "rapidocr")](device, threads)

    def infer(self, op, headers, source, size, progress):
        data = source.read(size)
        if len(data) != size or len(data) < 24 or data[:16] != b"\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR":
            raise ValueError("Expected PNG")
        width, height = struct.unpack_from(">II", data, 16)
        if not (0 < width <= 2048 and 0 < height <= 4096 and width * height <= 5_000_000):
            raise ValueError("Invalid dimensions")
        img = _decode_png(data)
        if img is None or img.shape[:2] != (height, width):
            raise ValueError("Invalid image")
        progress(None)
        return self.provider.read(op, img)
