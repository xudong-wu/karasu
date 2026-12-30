"""Docker acceptance test for independent inference routes, using only synthetic data.

Run from the source tree after building the default CPU images. The provider
is a disposable local stub. Only the random test project's volumes are removed.
"""
import argparse
import base64
import http.client
from http.server import BaseHTTPRequestHandler, HTTPServer
import json
import os
from pathlib import Path
import secrets
import socket
import subprocess
import sys
from tempfile import TemporaryDirectory
import time

ROOT = Path(__file__).resolve().parents[1]
FAKE = {"speech": "only-audio", "ocr": "only-frames"}
calls = dict(speech=0, ocr=0, invalid=0)
behavior = {}


class Stub(BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def reply(self, obj, code=200):
        payload = json.dumps(obj).encode()
        self.send_response(code)
        self.send_header("Content-Length", str(len(payload)))
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(payload)

    def do_GET(self):
        if self.path != "/stats":
            return self.reply({}, 404)
        self.reply(calls)

    def do_POST(self):
        raw_len = self.headers.get("Content-Length")
        if not raw_len or not raw_len.isdigit():
            return self.reply({"error": "missing content-length"}, 400)
        body = self.rfile.read(int(raw_len))
        if self.path == "/control":
            behavior.clear()
            behavior.update(json.loads(body))
            return self.reply({})
        try:
            task = {"/v1/audio/transcriptions": "speech", "/v1/chat/completions": "ocr"}[self.path]
            assert self.headers.get("Authorization") == "Bearer " + FAKE[task]
            assert b"fixture-title" not in body
            if task == "speech":
                assert self.headers.get_content_type() == "multipart/form-data"
                assert b'filename="audio.wav"' in body and b'RIFF' in body and b'WAVE' in body
                assert b"verbose_json" in body and b"stub-speech" in body
                assert b"stub-ocr" not in body and len(body) < 21 << 20
            else:
                data = json.loads(body)
                assert data["model"] == "stub-ocr" and data["stream"] is False
                text, image = data["messages"][0]["content"]
                url = image["image_url"]["url"]
                assert url.startswith("data:image/png;base64,")
                assert base64.b64decode(url.split(",")[1], validate=True).startswith(b"\x89PNG")
        except Exception:
            calls["invalid"] += 1
            return self.reply({"error": "private-sentinel"}, 400)
        calls[task] += 1
        if behavior.get(task) == "deny":
            return self.reply({"error": "private-sentinel"}, 401)
        if task == "speech":
            if behavior.get(task) == "untimed":
                return self.reply({"text": "private-sentinel"})
            return self.reply({"segments": [{"text": "今日はいい天気ですね。", "start": .5, "end": 2.4}]})
        line = {"text": ("明日は晴れます。", "今日はいい天気ですね。")[calls["ocr"] % 2], "score": .98}
        if '"box"' in text["text"]:
            line.update(text=f"今日は晴れます{calls[task]}。", box=[.22, .79, .78, .89])
        content = json.dumps({"lines": [line]})
        self.reply({"choices": [{"message": {"content": content}}]})


def port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def exercise(reader, stub, video, tasks, limited):
    def stats(new=None):
        conn = http.client.HTTPConnection("127.0.0.1", stub, timeout=3)
        try:
            if new is None:
                conn.request("GET", "/stats")
            else:
                conn.request("POST", "/control", json.dumps(new))
            reply = conn.getresponse()
            assert reply.status == 200
            return json.loads(reply.read())
        finally:
            conn.close()

    deadline = time.monotonic() + 10
    while True:
        try:
            assert not any(stats().values())
            break
        except (OSError, http.client.HTTPException):
            if time.monotonic() >= deadline:
                raise
            time.sleep(.2)
    assert not reader.json("/api/library")
    prefs = "/api/recognition/settings"
    state = reader.json(prefs)
    for task, field in [("speech", "device"), ("ocr", "ocrDevice")]:
        assert state["limits"][field] == ("remote" if task in tasks else "cpu")
    if limited:
        reader.request(prefs, dict(revision=state["revision"], current=dict(state["current"], chunkSeconds=30)))

    def wait(path):
        deadline = time.monotonic() + 240
        while reader.json(path+"/status")["state"] == "working":
            if time.monotonic() > deadline:
                raise TimeoutError("video job stalled")
            time.sleep(.2)
        return reader.json(path)

    def process(mode, changes=None, ok=True):
        stats(changes or {})
        before = stats()
        path = reader.upload(mode, "file", "fixture-title.mp4", video)
        item = wait(path)
        after = stats()
        assert (item["state"] == "ready") == ok, (mode, item["state"], item["message"])
        assert after["invalid"] == 0
        for task in FAKE:
            sent = task in tasks and mode in ("combined", task)
            assert (after[task] > before[task]) == sent, (mode, task, before, after)
        return path, item

    path, speech = process("speech")
    assert speech["source"] == "语音识别" and speech["rows"]
    if limited:
        assert stats()["speech"] == 1 and "中断" in speech["message"]
        reader.request(path+"/process", dict(box=[0, .71, 1, .98], bright=True), 202)
        ocr = wait(path)
        assert ocr["source"] == "画面识别" and "中断" in ocr["message"], ocr["message"]
        assert stats()["ocr"] == 1 and stats()["speech"] == 1
        assert "ml.limit" in str(reader.json("/api/debug/logs"))
    else:
        _, ocr = process("ocr")
        assert ocr["source"] == "画面识别" and ocr["rows"]
        if len(tasks) == 2:
            _, result = process("combined", {"speech": "deny"})
            assert result["source"] == "画面识别" and "语音识别未完成" in result["message"]
            _, result = process("combined", {"ocr": "deny"})
            assert result["source"] == "语音识别" and "画面识别未完成" in result["message"]
            process("speech", {"speech": "untimed"}, False)
            logs = str(reader.json("/api/debug/logs"))
            for code in ["speech.service", "ocr.service", "ml.format", "401"]:
                assert code in logs, code
            process("track", ok=False)
    for route in ["/api/debug/logs", "/api/import/settings", "/api/library", "/api/inbox", prefs, path]:
        snapshot = reader.request(route)[1].decode()
        assert all(v not in snapshot for v in [*FAKE.values(), "private-sentinel", "http://stub", "stub-speech", "stub-ocr"])
    print("PASS external", ", ".join(tasks), "limited" if limited else "normal", stats(), flush=True)


def project(args, tasks, limited=False):
    sys.path.insert(0, str(ROOT/"tests"))
    from selfhost import Reader
    env = {k: v for k, v in os.environ.items() if not k.startswith(("KARASU_", "COMPOSE_"))}
    port1, port2 = port(), port()
    while port1 == port2:
        port2 = port()
    env.update(KARASU_PORT=str(port1), KARASU_THREADS="3")
    for task in tasks:
        prefix = "KARASU_" + task.upper() + "_"
        env.update({prefix + "URL": "http://stub:8090/v1",
                    prefix + "DEVICE": "cuda", prefix + "ALLOW_HTTP": "1",
                    prefix + "MODEL": "stub-" + task, prefix + "API_KEY": FAKE[task],
                    prefix + "MAX_REQUESTS": "1" if limited else "80"})
    images = {"karasu": args.reader, "ocr": args.ocr, "speech": args.speech}
    services = {k: {"image": v} for k, v in images.items() if v}
    services["stub"] = {
        "image": args.reader or "karasu:0.6.0",
        "user": f"{os.getuid()}:{os.getgid()}", "working_dir": "/tmp", "init": True,
        "entrypoint": ["python", "-I", "-B", "/opt/karasu/check.py", "--serve"],
        "ports": [f"127.0.0.1:{port2}:8090"], "read_only": True,
        "volumes": [str(Path(__file__).resolve()) + ":/opt/karasu/check.py:ro"],
        "healthcheck": {"disable": True}, "cap_drop": ["ALL"],
        "security_opt": ["no-new-privileges:true"],
    }
    with TemporaryDirectory() as tmp:
        override = Path(tmp)/"test.json"
        override.write_text(json.dumps({"services": services}))
        command = ["docker", "compose", "--env-file", "/dev/null", "-p", "karasu-test-"+secrets.token_hex(6),
                   "-f", str(ROOT/"compose.yaml"), "-f", str(override)]
        def compose(*params):
            return subprocess.check_output(command + list(params), cwd=ROOT, env=env, text=True)
        try:
            compose("up", "-d", "--no-build", "--pull", "never", "--wait", "--wait-timeout", "90")
            assert set(compose("ps", "--services", "--status", "running").split()) == {"stub", *images} - set(tasks)
            exercise(Reader(port1), port2, (args.fixtures/"studio.mp4").read_bytes(), tasks, limited)
            logs = compose("logs", "--no-color")
            assert all(v not in logs for v in [*FAKE.values(), "private-sentinel", "fixture-title"])
        except Exception:
            try:
                print(compose("logs", "--no-color", "--tail", "12"), file=sys.stderr)
            except Exception:
                pass
            raise
        finally:
            compose("down", "--volumes")


if __name__ == "__main__":
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument("--serve", action="store_true", help=argparse.SUPPRESS)
    cli.add_argument("--fixtures", type=Path)
    for name in ("reader", "speech", "ocr"):
        cli.add_argument("--"+name, help="override the test image tag")
    args = cli.parse_args()
    if not __debug__:
        cli.error("Run with assertions enabled")
    if args.serve:
        HTTPServer(("0.0.0.0", 8090), Stub).serve_forever()
    elif not args.fixtures:
        cli.error("Select the directory of synthetic fixtures")
    else:
        project(args, ["speech", "ocr"])
        project(args, ["speech", "ocr"], limited=True)
        project(args, ["speech"])
        project(args, ["ocr"])
