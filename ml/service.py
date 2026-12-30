"""One task per container. Only the reader can mount its private Unix socket."""
import fcntl
import http.client
from http.server import BaseHTTPRequestHandler
import json
import os
from pathlib import Path
from queue import Empty, LifoQueue
import select
import signal
import socket
from socketserver import ThreadingUnixStreamServer
import sys
import threading
import time

VERSION = "0.6.0"
SOCKET = "/ipc/run/inference.sock"
# One bounded, streamed request per task. No paths, Python or URLs on the wire.
MIB = 1024 * 1024
TASKS = {
    "speech": ("/v1/transcribe",),
    "ocr": ("/v1/locate", "/v1/read", "/v1/line", "/v1/gate"),
}


def number(name, default, low, high):
    value = int(os.environ.get(name) or default)
    if not low <= value <= high:
        raise ValueError(name)
    return value


class Service(ThreadingUnixStreamServer):
    daemon_threads = True
    request_queue_size = 32

    def __init__(self, path, task, factory, count):
        self.task = task
        self.factory = factory
        self.slots = LifoQueue(count)
        # Check the actual backend before reporting this service as healthy.
        self.slots.put(factory())
        for _ in range(count - 1):
            self.slots.put(None)
        self.capacity = threading.BoundedSemaphore(40)
        super().__init__(path, Handler)

    def process_request(self, request, address):
        if not self.capacity.acquire(blocking=False):
            self.shutdown_request(request)
            return
        try:
            super().process_request(request, address)
        except BaseException:
            self.capacity.release()
            raise

    def process_request_thread(self, request, address):
        try:
            super().process_request_thread(request, address)
        finally:
            self.capacity.release()

    def handle_error(self, request, address):
        # Never log HTTP headers, inference output, temporary paths or inputs.
        print("ML request failed", file=sys.stderr, flush=True)


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    timeout = 75
    server_version = "KarasuML"
    sys_version = ""

    def log_message(self, *_):
        pass

    def send_error(self, code, *args):
        self.close_connection = True
        # Drain small pending POST bodies before closing so HTTP/1.1 clients
        # sending headers and body in separate writes do not hit EPIPE/RST.
        hdrs = getattr(self, "headers", None)
        if getattr(self, "command", "") == "POST" and hdrs and not hdrs.get("Transfer-Encoding"):
            cls = hdrs.get_all("Content-Length", [])
            if len(cls) == 1 and cls[0].isascii() and cls[0].isdigit():
                n = int(cls[0])
                if 0 < n <= 65536:
                    old_timeout = self.connection.gettimeout()
                    try:
                        self.connection.settimeout(1.0)
                        self.rfile.read(n)
                    except OSError:
                        pass
                    finally:
                        try:
                            self.connection.settimeout(old_timeout)
                        except OSError:
                            pass
        self.send_response(code)
        self.send_header("Content-Length", "0")
        self.send_header("Connection", "close")
        self.end_headers()
        self.wfile.flush()
        try:
            self.connection.shutdown(socket.SHUT_WR)
        except OSError:
            pass

    def do_GET(self):
        if self.path != "/healthz":
            return self.send_error(404)
        payload = json.dumps({"task": self.server.task, "version": VERSION}).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(payload)))
        self.end_headers()
        self.wfile.write(payload)
        self.wfile.flush()

    def check_connected(self):
        if self.poller.poll(0):
            raise ConnectionAbortedError

    @staticmethod
    def _encode_event(**fields):
        data = json.dumps(fields, separators=(",", ":"), allow_nan=False, ensure_ascii=False).encode()
        if len(data) > 32 * MIB:
            raise ValueError("Result too large")
        return data + b"\n"

    def _write_chunk(self, payload):
        self.wfile.write(f"{len(payload):x}\r\n".encode("ascii") + payload + b"\r\n")
        self.wfile.flush()

    def event(self, **fields):
        self._write_chunk(self._encode_event(**fields))

    def progress(self, ratio):
        self.check_connected()
        if ratio is not None and time.monotonic() - self.last >= .25:
            self.event(progress=min(1., max(0., float(ratio))))
            self.last = time.monotonic()

    def do_POST(self):
        if self.path not in TASKS[self.server.task]:
            return self.send_error(404)
        speech = self.server.task == "speech"
        mime = "audio/wav" if speech else "image/png"
        if (self.headers.get("Content-Type") != mime or self.headers.get("Transfer-Encoding")
                or len(self.headers.get_all("Content-Length", [])) != 1):
            return self.send_error(400)
        size = self.headers["Content-Length"]
        if not (size.isascii() and size.isdigit()) or len(size) > 9 or not 0 < int(size) <= (64 if speech else 16) * MIB:
            return self.send_error(413)
        nbytes = int(size)
        self.poller = select.poll()
        self.poller.register(self.connection, select.POLLHUP | select.POLLERR)
        self.last = 0.
        while True:
            try:
                self.check_connected()
                engine = self.server.slots.get(timeout=.25)
                break
            except ConnectionAbortedError:
                self.close_connection = True
                return
            except Empty:
                continue
        headers_sent = False
        try:
            if engine is None:
                engine = self.server.factory()
            if not speech:
                # OCR never streams intermediate progress; Content-Length avoids
                # chunked framing and keeps HTTP/1.1 Unix sockets warm.
                result = engine.infer(self.path[4:], self.headers, self.rfile, nbytes, self.check_connected_noop)
                payload = self._encode_event(result=result)
                self.send_response(200)
                self.send_header("Content-Type", "application/x-ndjson")
                self.send_header("Content-Length", str(len(payload)))
                self.end_headers()
                headers_sent = True
                self.wfile.write(payload)
                self.wfile.flush()
            else:
                if hasattr(engine, "validate"):
                    engine.validate(self.headers)
                self.send_response(200)
                self.send_header("Content-Type", "application/x-ndjson")
                self.send_header("Transfer-Encoding", "chunked")
                self.end_headers()
                headers_sent = True
                result = engine.infer(self.path[4:], self.headers, self.rfile, nbytes, self.progress)
                self.event(result=result)
                self.wfile.write(b"0\r\n\r\n")
                self.wfile.flush()
        except (TimeoutError, ConnectionError):
            self.close_connection = True
            return
        except Exception as exc:
            self.close_connection = True
            print(f"ML inference error ({type(exc).__name__})", file=sys.stderr, flush=True)
            if headers_sent:
                if speech:
                    self.event(error="inference")
                    self.wfile.write(b"0\r\n\r\n")
                    self.wfile.flush()
            else:
                payload = self._encode_event(error="inference")
                self.send_response(200)
                self.send_header("Content-Type", "application/x-ndjson")
                self.send_header("Content-Length", str(len(payload)))
                self.send_header("Connection", "close")
                self.end_headers()
                self.wfile.write(payload)
                self.wfile.flush()
        finally:
            self.server.slots.put(engine)

    def check_connected_noop(self, _ratio):
        self.check_connected()


def check(task):
    conn = http.client.HTTPConnection("localhost", timeout=3)
    conn.sock = socket.socket(socket.AF_UNIX)
    try:
        conn.sock.settimeout(3)
        conn.sock.connect(SOCKET)
        conn.request("GET", "/healthz")
        r = conn.getresponse()
        return r.status == 200 and json.loads(r.read(1024)) == {"task": task, "version": VERSION}
    except (ValueError, OSError, http.client.HTTPException):
        return False
    finally:
        conn.close()


def serve(task):
    sys.path.insert(0, str(Path(__file__).resolve().parent))
    if task == "speech":
        from recognizers import Engine
    else:
        from ocr import Engine
    count = number("KARASU_ML_CONCURRENCY", 1, 1, 16)
    threads = number("KARASU_ML_THREADS", 6, 1, 64)
    device = os.getenv("KARASU_ML_DEVICE", "cpu")
    if device not in ("cpu", "cuda"):
        raise ValueError("Invalid device")
    os.umask(0o077)
    with open(SOCKET + ".lock", "a") as lock:
        # A failed second instance must never unlink a running instance's socket.
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        staging = f"{SOCKET}.tmp.{os.getpid()}"
        Path(staging).unlink(missing_ok=True)
        Path(SOCKET).unlink(missing_ok=True)
        with Service(staging, task, lambda: Engine(device, threads), count) as service:
            # Dedicated volume, read-only on the reader. Desktop UID can differ.
            # Set permissions before exposing the final socket path atomically.
            os.chmod(staging, 0o666)
            os.replace(staging, SOCKET)

            def shutdown_handler(*_):
                threading.Thread(target=service.shutdown, daemon=True).start()

            signal.signal(signal.SIGTERM, shutdown_handler)
            signal.signal(signal.SIGINT, shutdown_handler)
            print(f"Karasu {VERSION} {task} ready ({device}, concurrency {count})", flush=True)
            try:
                service.serve_forever(poll_interval=0.25)
            finally:
                Path(SOCKET).unlink(missing_ok=True)
                Path(staging).unlink(missing_ok=True)


if __name__ == "__main__":
    if len(sys.argv) < 2 or sys.argv[1] not in TASKS:
        sys.exit(2)
    task = sys.argv[1]
    if sys.argv[2:] == ["--check"]:
        sys.exit(0 if check(task) else 1)
    if sys.argv[2:] == ["-version"]:
        print(f"Karasu {task} {VERSION}")
    elif len(sys.argv) == 2:
        try:
            serve(task)
        except Exception as exc:
            print(f"Karasu {task} startup error ({type(exc).__name__})", file=sys.stderr, flush=True)
            sys.exit(f"Karasu {task} failed to start. Check device access, libraries, model and socket permissions.")
    else:
        sys.exit(2)
