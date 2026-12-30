"""Single-job, length-framed stdio transport. No listener or persistent state."""
import importlib.util
import json
import os
from pathlib import Path
import select
import shutil
import signal
import sys
import tempfile
import threading

MiB = 1024 * 1024
LIMITS = {
    "worker.py": MiB, "captions.py": MiB, "speech.py": MiB, "inference.py": MiB, "fusion.py": MiB, "job.py": MiB, "video": 32768 * MiB,
    "manual.srt": 8 * MiB, "timings.json3": 32 * MiB, "peaks.json": 4 * MiB,
}
OUTPUTS = ("result.json", "screens.json", "peaks.json", "voice.mp3", "play.mp4")


_emit_lock = threading.Lock()


def emit(stream, **event):
    payload = json.dumps(event, separators=(',', ':'), allow_nan=False).encode('ascii') + b'\n'
    with _emit_lock:
        stream.write(payload)
        stream.flush()


def receive(source, linked=False):
    seen = {'video'} if linked else set()
    while True:
        raw = source.readline(8192)
        if not raw or not raw.endswith(b'\n'):
            raise ValueError('Invalid frame header')
        event = json.loads(raw)
        if event.get('run'):
            if not {'video', 'worker.py', 'job.py', 'captions.py', 'speech.py', 'fusion.py', 'inference.py'} <= seen:
                raise ValueError('Missing input')
            return event
        name, size = event.get('file'), event.get('size')
        if (name in seen or name not in LIMITS or type(size) is not int
                or not 0 < size <= LIMITS[name]):
            raise ValueError('Invalid frame')
        seen.add(name)
        with open(name, 'xb') as f:
            while size > 0:
                chunk = source.read(min(size, MiB))
                if not chunk:
                    raise EOFError
                f.write(chunk)
                size -= len(chunk)


def cancelled(*_):
    raise SystemExit(1)


def watch(source, done):
    # The Go owner keeps stdin open until completion. Disconnection also
    # terminates a long OCR task when its SSH client disappears.
    if os.name != 'posix':
        return
    poll = select.poll()
    # Replies contain ordinary data. Only a hangup cancels the owner.
    poll.register(source, select.POLLHUP | select.POLLERR)
    while not done.is_set():
        if poll.poll(1000) and not done.is_set():
            os.kill(os.getpid(), signal.SIGTERM)
            return


def main():
    os.umask(0o077)
    if os.name == 'posix':
        signal.signal(signal.SIGHUP, cancelled)
        signal.signal(signal.SIGTERM, cancelled)
        signal.signal(signal.SIGALRM, cancelled)
        signal.alarm(24 * 3600)
    channel = os.fdopen(os.dup(sys.stdout.fileno()), 'wb')
    try:
        with open(os.devnull, 'wb') as null:
            os.dup2(null.fileno(), sys.stdout.fileno())
        for name in ('av', 'numpy'):
            if not importlib.util.find_spec(name):
                emit(channel, error="dependency")
                return
        if not shutil.which('ffmpeg') and not importlib.util.find_spec('imageio_ffmpeg'):
            emit(channel, error="dependency")
            return
        ocr = bool(importlib.util.find_spec('PIL'))
        old = os.getcwd()
        with tempfile.TemporaryDirectory(prefix='karasu-video-') as work:
            os.chdir(work)
            done = threading.Event()
            try:
                # Integrated jobs share the filesystem and use the immutable
                # source in place. Other workers use the bounded transfer protocol.
                linked = False
                local = os.environ.pop('KARASU_VIDEO_INPUT', '')
                if local and os.path.isabs(local):
                    try:
                        os.link(local, 'video', follow_symlinks=False)
                        if Path('video').is_symlink() or not Path('video').is_file():
                            raise ValueError('Invalid local input')
                        linked = True
                    except OSError:
                        pass
                emit(channel, ready=True, ocr=ocr, linked=linked)
                args = receive(sys.stdin.buffer, linked)
                if os.name == 'posix':
                    signal.alarm(max(60, min(86400, int(args['limits']['timeoutMinutes']) * 60)))
                threading.Thread(target=watch, args=(sys.stdin.buffer, done), daemon=True).start()
                sys.path.insert(0, work)
                import inference
                inference.exchange = inference.Channel(sys.stdin.buffer, channel, emit, _emit_lock)
                import job
                names = job.run(args, lambda msg: emit(channel, progress=msg))
                for name in OUTPUTS:
                    if name not in names:
                        continue
                    size = Path(name).stat().st_size
                    header = json.dumps(dict(file=name, size=size), separators=(',', ':'), allow_nan=False).encode('ascii') + b'\n'
                    with open(name, 'rb') as f, _emit_lock:
                        channel.write(header)
                        shutil.copyfileobj(f, channel, length=MiB)
                        channel.flush()
            except Exception:
                emit(channel, error='processing')
                return
            finally:
                # Defer termination signals before signaling watch() so teardown
                # of multi-GB temp files cannot be interrupted mid-cleanup.
                if os.name == 'posix':
                    signal.signal(signal.SIGTERM, signal.SIG_IGN)
                    signal.signal(signal.SIGHUP, signal.SIG_IGN)
                done.set()
                os.chdir(old)
        emit(channel, done=True)
    finally:
        channel.close()


if __name__ == '__main__':
    main()
