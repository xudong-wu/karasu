"""Install the Karasu companion add-on without modifying AnkiConnect."""
import json
import os
from pathlib import Path
import sys
from tempfile import NamedTemporaryFile


def install(base):
    source = Path(__file__).resolve().parent / 'bridge'
    # Preserve the package identity so upgrading cannot install a second hook.
    target = Path(base) / 'kotoba_bridge'
    if target.is_symlink() or (target.exists() and not target.is_dir()):
        raise RuntimeError('Refusing to install into a symlink or non-directory')
    if target.exists() and any(target.iterdir()):
        manifest = target / 'manifest.json'
        try:
            if manifest.is_symlink() or not manifest.is_file():
                raise RuntimeError('The add-on directory belongs to another application')
            info = json.loads(manifest.read_text(encoding='utf-8'))
        except (OSError, json.JSONDecodeError, UnicodeDecodeError) as exc:
            raise RuntimeError('The add-on directory belongs to another application') from exc
        if info.get('package') != target.name:
            raise RuntimeError('The add-on directory belongs to another application')
    target.mkdir(mode=0o700, parents=True, exist_ok=True)
    os.chmod(target, 0o700)
    for name, dest in (('manifest.json', 'manifest.json'), ('ledger.py', 'ledger.py'), ('addon.py', '__init__.py')):
        data = (source / name).read_bytes()
        dest_path = target / dest
        if dest_path.is_symlink():
            raise RuntimeError('Refusing to overwrite symlink in add-on directory')
        if dest_path.is_file() and dest_path.read_bytes() == data:
            continue
        tmp = None
        try:
            with NamedTemporaryFile(dir=target, delete=False) as f:
                tmp = f.name
                f.write(data)
                f.flush()
                os.fsync(f.fileno())
            os.chmod(tmp, 0o600)
            os.replace(tmp, dest_path)
            tmp = None
        finally:
            if tmp and os.path.exists(tmp):
                os.unlink(tmp)
    return target


if __name__ == '__main__':
    if len(sys.argv) > 1:
        base = Path(sys.argv[1]).expanduser()
    else:
        xdg = os.environ.get('XDG_DATA_HOME')
        data_home = Path(xdg).expanduser() if xdg else Path.home() / '.local/share'
        base = data_home / 'Anki2/addons21'
    if not (base / '2055492159').is_dir():
        raise SystemExit('AnkiConnect was not found at ' + str(base / '2055492159'))
    print('Installed', install(base))
