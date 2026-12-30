"""Typed inference calls over the job's private framed pipe.

Only a WAV or PNG, a known operation and a numeric threshold can leave here.
The reader owns the endpoint, authentication, model selection and deadlines.
"""
import io
import json

SPEECH_PAD_MS = 200
MIB = 1024 * 1024


class InferenceError(RuntimeError):
    """The reader reported a failed call or an exhausted request budget."""


def exchange(op, payload, threshold=0.):
    raise RuntimeError("Inference transport unavailable")


def _read_exact(source, n):
    chunks = []
    remaining = n
    while remaining > 0:
        part = source.read(remaining)
        if not part:
            raise EOFError("Truncated inference reply")
        chunks.append(part)
        remaining -= len(part)
    return b"".join(chunks)


class Channel:
    def __init__(self, source, dest, emit, lock=None):
        self.source, self.dest, self.emit, self.lock = source, dest, emit, lock

    def _send(self, op, payload, threshold, speech, size):
        if self.lock is None:
            self.emit(self.dest, infer=op, threshold=float(threshold), size=size)
            self._write_body(payload, speech, size)
            return
        header = json.dumps(dict(infer=op, threshold=float(threshold), size=size),
                            separators=(',', ':'), allow_nan=False).encode('ascii') + b'\n'
        with self.lock:
            self.dest.write(header)
            self._write_body(payload, speech, size)

    def _write_body(self, payload, speech, size):
        if speech:
            written = 0
            with payload.open("rb") as audio:
                while written < size:
                    chunk = audio.read(min(size - written, MIB))
                    if not chunk:
                        raise EOFError("Audio truncated while sending")
                    self.dest.write(chunk)
                    written += len(chunk)
        else:
            self.dest.write(payload)
        self.dest.flush()

    def __call__(self, op, payload, threshold=0.):
        speech = op == "transcribe"
        size = payload.stat().st_size if speech else memoryview(payload).nbytes
        if type(size) is not int or not 0 < size <= (64 if speech else 16) * MIB:
            raise ValueError("Inference input too large")
        self._send(op, payload, threshold, speech, size)
        raw_header = self.source.readline(8192)
        if not raw_header or not raw_header.endswith(b"\n"):
            raise ValueError("Invalid reply header")
        header = json.loads(raw_header)
        if header.get("error"):
            raise InferenceError("Inference failed")
        n = header.get("size")
        if type(n) is not int or not 0 < n <= (32 * MIB if speech else 512 * 1024):
            raise ValueError("Invalid reply size")
        return json.loads(_read_exact(self.source, n))


class Transcriber:
    def __init__(self, limits):
        self.threads = limits["threads"]

    def decode(self, wav, threshold):
        result = exchange("transcribe", wav, threshold)
        return result["segments"], result["windows"]


_pil_image = None


def _get_pil_image():
    global _pil_image
    if _pil_image is None:
        from PIL import Image
        _pil_image = Image
    return _pil_image


class OCR:
    def __init__(self, compress=1):
        self.compress = max(0, min(9, int(compress)))

    def request(self, op, image):
        Image = _get_pil_image()
        buf = io.BytesIO()
        mode = "L" if image.ndim == 2 else "RGB"
        Image.fromarray(image, mode=mode).save(buf, format="PNG", compress_level=self.compress)
        return exchange(op, buf.getbuffer())

    def locate(self, image):
        return self.request("locate", image)["lines"]

    def read(self, image, line=False):
        return self.request("line" if line else "read", image)["lines"]

    def present(self, image):
        return self.request("gate", image)["present"]
