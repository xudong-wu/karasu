"""Local hand-off shared by the Anki add-on and Karasu. Standard library only."""
from contextlib import contextmanager
import hashlib
import os
from pathlib import Path
import secrets
import sqlite3
import stat
import time

# These are millisecond times because Anki note IDs are creation times in ms.
ACTIVE = 120_000
GRACE = 12_000
RECOVERY = 300_000


def millis():
    return time.time_ns() // 1_000_000


def profile_key(name):
    return hashlib.sha256(name.encode('utf-8')).hexdigest()


def process_key(pid):
    # /proc start time distinguishes a restarted desktop reusing an old PID.
    try:
        info = Path(f'/proc/{pid}/stat').read_text().rsplit(')', 1)[1].split()
        return info[19] if info[0] != 'Z' else None
    except (OSError, IndexError):
        return None


def database_path():
    data = os.environ.get('KARASU_DATA') or os.environ.get('KOTOBA_HOME')
    default = Path.home() / '.local/share/karasu'
    legacy = default.with_name('kotoba')
    if (not data and not default.exists() and (legacy / 'runtime.json').is_file()
            and (legacy / 'bridge.sqlite3').is_file()):
        return legacy / 'bridge.sqlite3'
    return Path(data).expanduser() / 'bridge.sqlite3' if data else default / 'bridge.sqlite3'


@contextmanager
def connect(path, *, write=False):
    db = sqlite3.connect(path, timeout=3, isolation_level=None)
    db.row_factory = sqlite3.Row
    try:
        if write:
            db.execute('BEGIN IMMEDIATE')
        try:
            yield db
            if write:
                db.execute('COMMIT')
        except BaseException:
            if write and db.in_transaction:
                db.execute('ROLLBACK')
            raise
    finally:
        db.close()


def _check_regular_private(file_path):
    try:
        st = os.lstat(file_path)
    except FileNotFoundError:
        return
    if not stat.S_ISREG(st.st_mode) or (st.st_mode & 0o077):
        raise PermissionError('Karasu requires a private regular database file')


def initialize(path):
    path.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    parent_st = os.lstat(path.parent)
    if not stat.S_ISDIR(parent_st.st_mode) or (parent_st.st_mode & 0o077):
        raise PermissionError('Karasu requires a private data directory')
    for candidate in (path, Path(str(path) + '-wal'), Path(str(path) + '-shm')):
        _check_regular_private(candidate)
    try:
        fd = os.open(path, os.O_CREAT | os.O_EXCL | os.O_RDWR, 0o600)
        os.close(fd)
    except FileExistsError:
        _check_regular_private(path)
    with connect(path) as db:
        db.execute('PRAGMA journal_mode=WAL')
        db.executescript('''
        CREATE TABLE IF NOT EXISTS desktop (
            singleton INTEGER PRIMARY KEY CHECK (singleton=1),
            pid INTEGER, born TEXT, profile TEXT NOT NULL);
        CREATE TABLE IF NOT EXISTS presence (
            singleton INTEGER PRIMARY KEY CHECK (singleton=1),
            pid INTEGER NOT NULL, profile TEXT NOT NULL, seen INTEGER NOT NULL);
        CREATE TABLE IF NOT EXISTS lookups (
            token TEXT PRIMARY KEY, tab TEXT NOT NULL, profile TEXT NOT NULL,
            started INTEGER NOT NULL, until_ms INTEGER NOT NULL,
            surface TEXT NOT NULL, source TEXT NOT NULL,
            state TEXT NOT NULL DEFAULT 'open');
        CREATE INDEX IF NOT EXISTS lookup_tab ON lookups(tab, state);
        CREATE TABLE IF NOT EXISTS inbox (
            profile TEXT NOT NULL, nid INTEGER NOT NULL, nonce TEXT NOT NULL,
            due INTEGER NOT NULL, retries INTEGER NOT NULL DEFAULT 0,
            token TEXT, audio TEXT, outcome TEXT,
            PRIMARY KEY(profile, nid));
        CREATE TABLE IF NOT EXISTS receipts (
            seq INTEGER PRIMARY KEY AUTOINCREMENT, created INTEGER NOT NULL,
            tab TEXT NOT NULL, token TEXT NOT NULL, status TEXT NOT NULL,
            nid INTEGER NOT NULL, word TEXT NOT NULL);
        ''')


def desktop(path, profile):
    pid = os.getpid()
    with connect(path, write=True) as db:
        if profile:
            db.execute('INSERT OR REPLACE INTO desktop VALUES(1,?,?,?)',
                       (pid, process_key(pid), profile))
            db.execute('INSERT OR REPLACE INTO presence VALUES(1,?,?,?)',
                       (pid, profile, millis()))
        else:
            db.execute('DELETE FROM desktop WHERE pid=?', (pid,))
            db.execute('DELETE FROM presence WHERE pid=?', (pid,))


def refresh(path, profile):
    # Docker does not share /proc with the desktop. Renew only our own entry.
    with connect(path, write=True) as db:
        db.execute('UPDATE presence SET seen=? WHERE singleton=1 AND pid=? AND profile=?',
                   (millis(), os.getpid(), profile))


def enqueue(path, profile, nid):
    """Commit the ID first. The HTTP request is just a low-latency wake-up."""
    now = millis()
    if nid < now - RECOVERY or nid > now + 2000:
        return None
    with connect(path, write=True) as db:
        # Renew desktop presence during active mining so heartbeat cannot starve.
        db.execute('UPDATE presence SET seen=? WHERE singleton=1 AND pid=? AND profile=?',
                   (now, os.getpid(), profile))
        # Never journal unrelated browsing history or the contents of a note.
        if not db.execute("""SELECT 1 FROM lookups WHERE profile=? AND
                started<? AND until_ms>=? AND state='open' LIMIT 1""",
                (profile, nid, nid)).fetchone():
            return None
        nonce = secrets.token_urlsafe(32)
        created = db.execute('INSERT OR IGNORE INTO inbox(profile,nid,nonce,due) VALUES(?,?,?,?)',
                             (profile, nid, nonce, now))
        return nonce if created.rowcount else None
