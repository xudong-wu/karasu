"""Exercise the inference boundary without weights or network access."""
import http.client
import io
import json
import os
from pathlib import Path
import socket
import sys
import tempfile
import threading
import unittest
from unittest.mock import patch
import wave

root = Path(__file__).resolve().parents[1]
sys.path[:0] = [str(root / "ml"), str(root / "worker")]
import inference
import ocr
import recognizers
import service


class Stub:
    def infer(self, op, headers, source, size, progress):
        if source.read(size) != b"test":
            raise ValueError("private input")
        progress(.5)
        return {"operation": op}


class Socket(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.path = str(Path(tmp.name) / "ml.sock")
        self.server = service.Service(self.path, "speech", Stub, 1)
        t = threading.Thread(target=self.server.serve_forever, args=(.01,), daemon=True)
        t.start()
        self.addCleanup(self.server.server_close)
        self.addCleanup(t.join, 1)
        self.addCleanup(self.server.shutdown)

    def post(self, path="/v1/transcribe", data=b"test", mime="audio/wav", headers=None):
        conn = http.client.HTTPConnection("localhost")
        conn.sock = socket.socket(socket.AF_UNIX)
        try:
            conn.sock.settimeout(2)
            conn.sock.connect(self.path)
            conn.request("POST", path, data, {"Content-Type": mime, **(headers or {})})
            response = conn.getresponse()
            return response.status, response.read()
        finally:
            conn.close()

    def test_routing_and_health(self):
        with patch.object(service, "SOCKET", self.path):
            self.assertTrue(service.check("speech"))
            self.assertFalse(service.check("ocr"))
        status, body = self.post()
        self.assertEqual(200, status)
        self.assertEqual([{"progress": .5}, {"result": {"operation": "transcribe"}}],
                         [json.loads(x) for x in body.splitlines()])
        self.assertEqual(404, self.post("/v1/read", mime="image/png")[0])
        self.assertEqual(400, self.post(mime="image/png")[0])
        self.assertEqual(413, self.post(headers={"Content-Length": str(65 << 20)})[0])
        self.assertEqual(413, self.post(data=b"")[0])

    def test_failure_does_not_leak_or_lose_slot(self):
        self.assertEqual({"error": "inference"}, json.loads(self.post(data=b"secret")[1]))
        self.assertIn(b"result", self.post()[1])


class Protocol(unittest.TestCase):
    def test_channel(self):
        emitted = []
        data = io.BytesIO()
        channel = inference.Channel(io.BytesIO(b'{"size":2}\n{}{"error":"bad"}\n'), data,
                                    lambda dest, **kw: emitted.append(kw))
        self.assertEqual({}, channel("line", b"pixels"))
        self.assertEqual(b"pixels", data.getvalue())
        self.assertEqual([dict(infer="line", threshold=0, size=6)], emitted)
        with self.assertRaises(RuntimeError):
            channel("read", b"pixels")
        with self.assertRaises(ValueError):
            channel("read", b"")

    def test_oversized_png_rejected_before_decode(self):
        engine = ocr.Engine.__new__(ocr.Engine)
        data = b"\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR" + b"\xff" * 8
        with patch.object(ocr, "_decode_png") as decode, self.assertRaises(ValueError):
            engine.infer("read", {}, io.BytesIO(data), len(data), lambda _: None)
        decode.assert_not_called()

    def test_whisper_options_and_format(self):
        engine = recognizers.Engine.__new__(recognizers.Engine)
        engine.provider = "whisper-cpp"
        engine.limits = {"device": "cpu", "threads": 1}
        engine.decoder = engine.loaded = None
        decoder = engine.select("builtin", "ja", 4)
        self.assertIs(decoder, engine.select("builtin", "auto", 2))
        self.assertEqual(2, decoder.beam)
        headers = {"X-Karasu-Model": "builtin", "X-Karasu-Language": "ja", "X-Karasu-Beam": "3",
                   "X-Karasu-Threshold": ".4", "X-Karasu-Provider": "whisper-cpp"}
        for hz in (8000, 16000):
            audio = io.BytesIO()
            with wave.open(audio, "wb") as wav:
                wav.setparams((1, 2, hz, 0, "NONE", ""))
                wav.writeframes(bytes(hz * 2))
            payload = audio.getvalue()
            with patch.object(decoder, "decode", return_value=([], [])) as decode:
                if hz == 8000:
                    with self.assertRaises(ValueError):
                        engine.infer("transcribe", headers, io.BytesIO(payload), len(payload), None)
                    decode.assert_not_called()
                else:
                    self.assertEqual({"segments": [], "windows": []},
                                     engine.infer("transcribe", headers, io.BytesIO(payload), len(payload), None))
                    self.assertFalse(decode.call_args.args[0].exists())
        for opts in (("../bad", "ja", 1), ("builtin", "-h", 4), ("builtin", "ja", 9)):
            with self.assertRaises(ValueError):
                engine.select(*opts)

    def test_precision_is_task_specific(self):
        with patch.dict(os.environ, {}, clear=True):
            self.assertEqual("float16", recognizers.compute_type("cuda"))
            self.assertEqual("int8", recognizers.compute_type("cpu"))
            os.environ["KARASU_SPEECH_COMPUTE_TYPE"] = "float32"
            self.assertEqual("float32", recognizers.compute_type("cuda"))


if __name__ == "__main__":
    unittest.main()
