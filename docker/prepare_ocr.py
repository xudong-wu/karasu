"""Verify the pinned Japanese recognition models while building the image."""
import hashlib
from pathlib import Path
import sys
import numpy as np
import rapidocr
from rapidocr import LangRec, RapidOCR

PARAMS = {
    "Global.log_level": "error",
    "Global.use_cls": False,
    "Rec.lang_type": LangRec.JAPAN,
    "EngineConfig.onnxruntime.intra_op_num_threads": 2,
    "EngineConfig.onnxruntime.inter_op_num_threads": 1,
}
EXPECTED = {
    "PP-OCRv6_det_small.onnx": "090f04abcd9d9a7498bc4ebf677e4cb9bdce1fe4197ddb7e529f1ef44e1ff94f",
    "PP-OCRv6_rec_small.onnx": "6f327246b50388f3c176ae304bd95767ea6dc0c9ae92153ef8cbe210b3c14884",
    "ch_ppocr_mobile_v2.0_cls_mobile.onnx": "e47acedf663230f8863ff1ab0e64dd2d82b838fceb5957146dab185a89d6215c",
}


def verify_models():
    models_dir = Path(rapidocr.__file__).parent / "models"
    onnx_files = {p.name for p in models_dir.glob("*.onnx")}
    if onnx_files != set(EXPECTED):
        raise RuntimeError(f"Unexpected ONNX model set: {sorted(onnx_files)}")
    for name, digest in EXPECTED.items():
        path = models_dir / name
        if path.is_symlink() or not path.is_file():
            raise RuntimeError("Invalid OCR model file: " + name)
        with path.open("rb") as f:
            if hashlib.file_digest(f, "sha256").hexdigest() != digest:
                raise RuntimeError("Unexpected OCR model digest: " + name)


def main():
    verify_only = "--verify" in sys.argv[1:]
    if verify_only:
        verify_models()
    reader = RapidOCR(params=PARAMS)
    verify_models()
    if verify_only:
        probe = np.zeros((60, 300, 3), np.uint8)
        reader(probe, use_det=False, use_cls=False)
        reader(probe, use_det=True, use_cls=False)


if __name__ == "__main__":
    main()
