"""Karasu Bridge. Never do disk or network work on Anki's hook threads."""
from collections import deque
import http.client
import json
import os
from queue import Empty, SimpleQueue
from threading import Event, Lock, Thread
import time

from anki import hooks
from aqt import gui_hooks
import aqt

from . import ledger


def _parse_port():
    raw = os.environ.get('KARASU_PORT') or os.environ.get('KOTOBA_PORT') or '8767'
    try:
        port = int(raw)
        if 1 <= port <= 65535:
            return port
    except ValueError:
        pass
    print('Karasu Bridge ignoring invalid KARASU_PORT; using 8767')
    return 8767


_path = ledger.database_path()
_port = _parse_port()
_guard = Lock()
_profile = None
_pending = deque(maxlen=256)
_messages = SimpleQueue()
_notifications = SimpleQueue()


def opened():
    global _profile
    with _guard:
        _pending.clear()
        _profile = ledger.profile_key(aqt.mw.pm.name)
        _messages.put((_profile, None, None))


def closed(*_args):
    global _profile
    flushed = Event()
    with _guard:
        # A profile can close immediately after the insert, before its GUI
        # completion callback. Flush assigned IDs while the profile is known.
        for start, note in _pending:
            if _profile and note.id and time.monotonic() - start <= 30:
                _messages.put((_profile, int(note.id), None))
        _profile = None
        _pending.clear()
        _messages.put((None, None, flushed))
    flushed.wait(timeout=1.5)


def remember(col, note, deck_id):
    try:
        has_yomitan = any(t.lower() == 'yomitan' for t in note.tags)
        if note.id or not has_yomitan or note.note_type()['name'] != 'Lapis':
            return
        with _guard:
            if _profile:
                _pending.append((time.monotonic(), note))
    except Exception as exc:
        # A hook must never interrupt a save or be removed by Anki's dispatcher.
        print('Karasu Bridge could not inspect a new note:', type(exc).__name__)


def finished(changes, initiator):
    # Both single and bulk additions populate ID on the same object. The
    # completion hook can also be called for unrelated operations and edits.
    now = time.monotonic()
    with _guard:
        for _ in range(len(_pending)):
            start, note = _pending.popleft()
            if now - start > 30:
                continue
            if note.id:
                _messages.put((_profile, int(note.id), None))
            else:
                _pending.append((start, note))


def notify(nid, nonce):
    conn = http.client.HTTPConnection('127.0.0.1', _port, timeout=.7)
    try:
        conn.request('POST', '/api/bridge/added', json.dumps({'noteId': nid}),
                     {'Content-Type': 'application/json', 'X-Karasu': '1',
                      'Authorization': 'Bearer ' + nonce})
        conn.getresponse().read(512)
    except (OSError, http.client.HTTPException):
        # Karasu also consumes the durable inbox on startup and during recovery.
        pass
    finally:
        conn.close()


def notifier():
    while True:
        nid, nonce = _notifications.get()
        notify(nid, nonce)


def worker():
    initialized = False
    registered = None
    last_refresh = 0.0
    while True:
        now = time.monotonic()
        wait = max(0.5, 15.0 - (now - last_refresh)) if last_refresh else 15.0
        try:
            profile, nid, done = _messages.get(timeout=wait)
        except Empty:
            with _guard:
                active = _profile
            if active:
                try:
                    if not initialized:
                        ledger.initialize(_path)
                        initialized = True
                    if registered != active:
                        ledger.desktop(_path, active)
                        registered = active
                    else:
                        ledger.refresh(_path, active)
                    last_refresh = time.monotonic()
                except Exception:
                    pass
            continue
        try:
            for delay in (0, .1, .5, 2):
                try:
                    if delay:
                        time.sleep(delay)
                    if not initialized:
                        ledger.initialize(_path)
                        initialized = True
                    if nid is None:
                        ledger.desktop(_path, profile)
                        registered = profile
                        last_refresh = time.monotonic() if profile else 0.0
                    else:
                        if registered != profile:
                            ledger.desktop(_path, profile)
                            registered = profile
                        nonce = ledger.enqueue(_path, profile, nid)
                        last_refresh = time.monotonic()
                        if nonce:
                            _notifications.put((nid, nonce))
                    break
                except Exception as exc:
                    if delay == 2:
                        print('Karasu Bridge could not record an event:', type(exc).__name__)
        finally:
            if done is not None:
                done.set()
        if registered and time.monotonic() - last_refresh >= 15.0:
            try:
                ledger.refresh(_path, registered)
                last_refresh = time.monotonic()
            except Exception:
                pass


Thread(target=worker, name='Karasu Bridge', daemon=True).start()
Thread(target=notifier, name='Karasu notifications', daemon=True).start()
hooks.note_will_be_added.append(remember)
gui_hooks.operation_did_execute.append(finished)
gui_hooks.profile_did_open.append(opened)
gui_hooks.profile_will_close.append(closed)
