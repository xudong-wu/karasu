"""Serve one SSH-transported HTTP request on a private Unix socket.

The binary and arguments are supplied by the local machine owner, separately
from the request. Nothing is installed, registered or left listening on TCP.
"""
import email.policy
import http.client
import json
import os
import select
import signal
import socket
import subprocess
import sys
import tempfile
from pathlib import Path


def stop(*_):
    raise SystemExit(1)


def read_line(stream, limit):
    line = stream.readline(limit)
    if not line or not line.endswith(b'\n'):
        return None
    return line


def write_all(stream, data):
    view = memoryview(data)
    while view:
        written = stream.write(view)
        if not written:
            raise OSError('short write')
        view = view[written:]
    stream.flush()


def safe_subpath(home, rel):
    if not isinstance(rel, str) or not rel or rel.startswith('/') or '..' in Path(rel).parts:
        return None
    target = (home / rel).resolve()
    try:
        target.relative_to(home.resolve())
    except ValueError:
        return None
    return str(target)


def main():
    os.umask(0o077)
    for sig in (signal.SIGTERM, signal.SIGHUP, signal.SIGALRM):
        signal.signal(sig, stop)
    signal.alarm(310)
    stream = sys.stdin.buffer
    raw_config = read_line(stream, 65536)
    head = read_line(stream, 8192)
    if not raw_config or not head or not head.startswith(b'POST /'):
        return
    try:
        config = json.loads(raw_config)
    except ValueError:
        return
    headers = http.client.parse_headers(stream)
    if headers.get('Transfer-Encoding') is not None:
        return
    lengths = headers.get_all('Content-Length') or []
    raw_len = lengths[0].strip() if len(lengths) == 1 else ''
    if not (raw_len.isascii() and raw_len.isdigit()):
        return
    length = int(raw_len)
    if not 0 < length <= 1024 * 1024:
        return
    body = stream.read(length)
    if len(body) != length:
        return
    packet = head + headers.as_bytes(policy=email.policy.HTTP) + body
    home = Path.home()
    raw_command = config.get('command')
    if not isinstance(raw_command, list) or not raw_command or not all(isinstance(a, str) for a in raw_command):
        return
    executable = safe_subpath(home, raw_command[0])
    if not executable:
        return
    command = [executable, *raw_command[1:]]
    env = dict(PATH=os.defpath, HOME=str(home), LANG='C.UTF-8')
    if config.get('libraryPath') is not None:
        if not isinstance(config['libraryPath'], list):
            return
        paths = []
        for s in config['libraryPath']:
            resolved = safe_subpath(home, s)
            if not resolved:
                return
            paths.append(resolved)
        env['LD_LIBRARY_PATH'] = os.pathsep.join(paths)
    with tempfile.TemporaryDirectory(prefix='karasu-', dir='/tmp') as root:
        path = root + '/model.sock'
        # Operator-selected llama-server compatible executable. The final
        # flags and unreachable socket path belong exclusively to this call.
        command += ['--host', path, '--no-webui', '--log-disable']
        with subprocess.Popen(command, cwd=home, env=env, stdin=subprocess.DEVNULL,
                              stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL) as child:
            try:
                delay = .01
                for _ in range(600):
                    if child.poll() is not None or select.select([stream], [], [], delay)[0]:
                        return
                    delay = min(.1, delay * 2)
                    if not os.path.exists(path):
                        continue
                    try:
                        with socket.socket(socket.AF_UNIX) as check:
                            check.settimeout(2)
                            check.connect(path)
                            check.sendall(b'GET /health HTTP/1.0\r\nHost: localhost\r\n\r\n')
                            if b' 200 ' in check.recv(100):
                                break
                    except OSError:
                        continue
                else:
                    return
                with socket.socket(socket.AF_UNIX) as sock:
                    sock.settimeout(180)
                    sock.connect(path)
                    sock.sendall(packet)
                    while True:
                        ready = select.select([sock, stream], [], [], 180)[0]
                        if not ready:
                            break
                        if sock in ready:
                            buf = sock.recv(65536)
                            if not buf:
                                break
                            write_all(sys.stdout.buffer, buf)
                            continue
                        if stream in ready:
                            break
            finally:
                for sig in (signal.SIGTERM, signal.SIGHUP, signal.SIGALRM):
                    signal.signal(sig, signal.SIG_IGN)
                if child.poll() is None:
                    child.terminate()
                    try:
                        child.wait(timeout=2)
                    except subprocess.TimeoutExpired:
                        child.kill()
                        child.wait()


if __name__ == '__main__':
    main()
