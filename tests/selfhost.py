"""Black-box checks for a disposable, empty Karasu server on loopback.

Only Python's standard library is needed. No provider or Anki is contacted.
For the optional video pass, use a short synthetic clip with 今日は良い天気です。
burned into its lower quarter and a silent audio track.
"""
import argparse
import http.client
from http.cookies import SimpleCookie
import json
from pathlib import Path
import secrets
import time

SAMPLE = Path(__file__).resolve().parents[1] / "web/static/sample.srt"


class Reader:
    def __init__(self, port):
        self.port = port
        self.cookie = ""
        self.request("/api/library", code=403)
        self.request("/api/debug/logs", code=403)
        headers, _ = self.request("/")
        cookie = SimpleCookie(headers["Set-Cookie"])
        morsel, = cookie.values()
        assert morsel["httponly"] and morsel["samesite"] == "Strict"
        self.cookie = morsel.OutputString(attrs=[])

    def request(self, path, body=None, code=200, method=None, **extra):
        headers = {"Cookie": self.cookie, "X-Karasu": "1"}
        if isinstance(body, dict):
            body = json.dumps(body).encode()
            headers["Content-Type"] = "application/json"
        headers.update(extra)
        conn = http.client.HTTPConnection("127.0.0.1", self.port, timeout=15)
        try:
            conn.request(method or ("POST" if body is not None else "GET"), path,
                         body, headers)
            response = conn.getresponse()
            payload = response.read()
            assert response.status == code, (path, response.status, code)
            expected_cc = "private, max-age=0, must-revalidate" if path.startswith("/static/") and code == 200 else "no-store"
            assert response.getheader("Cache-Control") == expected_cc, (path, response.getheader("Cache-Control"))
            return response.headers, payload
        finally:
            conn.close()

    def json(self, *args, **kwargs):
        return json.loads(self.request(*args, **kwargs)[1])

    def upload(self, mode, field, name, data, expected=None):
        boundary = secrets.token_hex(16)
        body = (
            f'--{boundary}\r\nContent-Disposition: form-data; name="mode"\r\n\r\n'
            f'{mode}\r\n--{boundary}\r\nContent-Disposition: form-data; name="{field}"; '
            f'filename="{name}"\r\nContent-Type: application/octet-stream\r\n\r\n'
        ).encode() + data + f"\r\n--{boundary}--\r\n".encode()
        result = self.json("/api/library", body, expected or (201 if mode == "subtitles" else 202),
                           **{"Content-Type": "multipart/form-data; boundary=" + boundary})
        if expected and expected >= 400:
            return result
        return "/api/" + result["id"]

    def sample(self):
        assert self.json("/api/library") == [], "Use a new disposable volume"
        self.request("/api/debug/logs", Origin="https://other.invalid", code=403)
        assert b"logPanel" in self.request("/static/logs.js")[1]
        logs = self.json("/api/debug/logs")
        assert logs["integrated"] and logs["events"][0]["code"] == "service.ready"
        assert b'providerKey' not in self.request("/")[1]
        assert b'providerKey' in self.request("/settings")[1]
        assert self.request("/static/settings.js")[0]["Content-Type"].startswith(("text/javascript", "application/javascript"))
        if not self.json("/api/bridge/status")["enabled"]:
            self.request("/api/anki/notes", code=404)
            self.request("/api/bridge/added", dict(noteId=1), code=404)
        self.request("/api/library", Origin="https://other.invalid", code=403)
        self.request("/api/library", Host="other.invalid", code=403)
        self.request("/api/tutor/settings", {}, 403, **{"X-Karasu": ""})
        prefs = self.json("/api/tutor/settings")
        assert prefs["language"] == "zh-CN" and prefs["profiles"] == []
        assert self.json("/api/import/settings")["ocr"]
        path = self.upload("subtitles", "sub", "walk.srt", SAMPLE.read_bytes())
        logs = self.json("/api/debug/logs")
        assert logs["events"][0]["code"] == "import.subtitles"
        assert "walk" not in str(logs) and "休んで" not in str(logs)
        item = self.json(path)
        assert item["count"] == 6 and not item["playable"]
        line = item["rows"][1]["text"]
        start = line.index("休んで")
        sel = dict(first=1, last=1, start=start, end=start+3, lines=[line], track=item["track"])
        c = self.json(path + "/context", sel)
        assert c["focus"] == "休んで" and not c["previous"] and not c["next"]
        assert any(x["base"] == "休む" for x in c["forms"])
        edit = dict(star=True, checked=True, track=item["track"], start=4, end=7.6,
                    text="少し休んでから帰ろうか。")
        row = self.json(path + "/row/1", edit, method="PATCH")
        assert row["star"] and row["checked"]
        header, original = self.request(path + "/original")
        assert original == SAMPLE.read_bytes() and 'walk.srt' in header["Content-Disposition"]
        self.request(path + "/context", sel, code=400)
        export = self.request(path + "/export/srt?track=" + item["track"])[1]
        assert edit["text"].encode() in export and line.encode() not in export
        print("PASS  origin, cookies, empty settings, subtitle import, morphology, edits, export")

    def video(self, video):
        assert 0 < video.stat().st_size < 16 << 20
        path = self.upload("ocr", "file", "sky.mkv", video.read_bytes())
        deadline = time.monotonic() + 120
        while time.monotonic() < deadline:
            item = self.json(path)
            if item["state"] != "working":
                break
            time.sleep(.25)
        assert item["state"] == "ready", item["message"]
        events = self.json("/api/debug/logs")["events"]
        assert any(e["code"] == "video.ready" and e["ms"] > 0 for e in events)
        assert "sky" not in str(events) and "天気" not in str(events)
        assert item["playable"] and item["audio"] and item["peaks"]
        assert item["source"] == "画面识别" and "天気" in item["rows"][0]["text"], item["rows"]
        header, original = self.request(path + "/original")
        assert original == video.read_bytes() and 'sky.mkv' in header["Content-Disposition"]
        header, buf = self.request(path + "/video", code=206, Range="bytes=0-31")
        assert header["Content-Type"] == "video/mp4" and len(buf) == 32 and b"ftyp" in buf
        header, clip = self.request(path + "/clip?i=0&track=" + item["track"])
        assert header["Content-Type"] == "audio/mpeg" and len(clip) % 288 == 0
        assert len(clip) > 10000 and clip.startswith(b"\xff")
        print("PASS  OCR, conversion, playback, seek, waveform and MP3 clip", item["rows"][0]["text"])

    def verify(self, has_video):
        items = {i["title"]: i["id"] for i in self.json("/api/library")}
        assert len(items) == (2 if has_video else 1)
        row = self.json("/api/" + items["walk"])["rows"][1]
        assert row["star"] and row["checked"] and row["text"] == "少し休んでから帰ろうか。"
        if has_video:
            video = self.json("/api/" + items["sky"])
            assert video["audio"] and "天気" in video["rows"][0]["text"]
        print("PASS  persisted lessons and edits")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--port", type=int, required=True)
    parser.add_argument("--video", type=Path)
    parser.add_argument("--verify", action="store_true", help="only read back previously imported data")
    args = parser.parse_args()
    if not __debug__:
        parser.error("Run without -O to enable assertions")
    reader = Reader(args.port)
    if not args.verify:
        reader.sample()
        if args.video:
            reader.video(args.video)
    reader.verify(bool(args.video))
