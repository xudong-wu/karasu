# Third-Party Notices

Karasu's Docker images bundle third-party open-source software and models.
Debian base package copyright notices are preserved under `/usr/share/doc/*/copyright` inside each image.

## Reader image (`karasu`)

- **Go standard library & modules** (`golang.org/x/sys`, `golang.org/x/text`, `modernc.org/sqlite`, `github.com/google/uuid`) — BSD-3-Clause
- **Python** — PSF License
- **Deno** — MIT License (https://github.com/denoland/deno)
- **yt-dlp** and **yt-dlp-ejs** — Unlicense (https://github.com/yt-dlp/yt-dlp)
- **Janome** — Apache License 2.0 (https://github.com/mocobeta/janome)
- **NumPy** — BSD-3-Clause (https://github.com/numpy/numpy)
- **Pillow** — MIT-CMU License (https://github.com/python-pillow/Pillow)
- **PyAV** (`av`) — BSD-3-Clause; bundles FFmpeg libraries (LGPL-2.1+ / GPL depending on wheel configuration; see upstream wheel metadata)
- **imageio-ffmpeg** — BSD-2-Clause; bundles a static FFmpeg binary built with GPL components including `libx264` (GPL-2.0+). If you redistribute prebuilt container archives containing `imageio-ffmpeg`, ensure you satisfy the corresponding FFmpeg/x264 GPL source-offer obligations (https://github.com/imageio/imageio-ffmpeg).
- **requests**, **urllib3**, **certifi**, **charset-normalizer**, **idna**, **brotli**, **mutagen**, **pycryptodomex**, **websockets** — Apache-2.0 / MIT / BSD / MPL-2.0 / GPL-2.0+ (see package metadata in site-packages)

## Speech image (`karasu-speech`)

- **whisper.cpp** — MIT License (see `/opt/karasu/licenses/whisper.cpp.txt`)
- **Whisper large-v3-turbo weights** — MIT License (see `/opt/karasu/licenses/speech-licenses.txt`)
- **Silero VAD** — MIT License (see `/opt/karasu/licenses/speech-licenses.txt`)
- **Optional Faster Whisper / CTranslate2 / ONNX Runtime** — MIT License

## OCR image (`karasu-ocr`)

- **RapidOCR** and **PaddleOCR PP-OCRv6 Japanese models** (`PP-OCRv6_det_small.onnx`, `PP-OCRv6_rec_small.onnx`, `ch_ppocr_mobile_v2.0_cls_mobile.onnx`) — Apache License 2.0 (https://github.com/RapidAI/RapidOCR, https://github.com/PaddlePaddle/PaddleOCR)
- **ONNX Runtime** — MIT License (https://github.com/microsoft/onnxruntime)
- **OpenCV (`opencv-python-headless`)** — Apache License 2.0 (https://github.com/opencv/opencv-python)
- **Shapely**, **pyclipper**, **OmegaConf**, **colorlog**, **six**, **Pillow** — BSD / MIT / Apache-2.0
