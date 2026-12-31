"""Build the deterministic source ZIP and Anki add-on from a reviewed file list.

No Git checkout, local runtime, credentials, unlisted files or network needed.
Keep personal settings outside the repository even when using this helper.
"""
from argparse import ArgumentParser
from hashlib import sha256
from io import BytesIO
import gzip
import json
import os
from pathlib import Path, PurePosixPath
import re
import shutil
import subprocess
from tempfile import NamedTemporaryFile, TemporaryDirectory
from zipfile import ZipFile, ZipInfo, ZIP_DEFLATED

ROOT = Path(__file__).resolve().parents[1]
MANIFEST = ROOT / "scripts/release-files.txt"
EXCLUDED = {".git", ".env", "node_modules", "__pycache__", ".venv", "dist",
            "tutor.json", "runtime.json", "workers.json", "youtube-cookies.txt", "local"}
EXCLUDED_ROOTS = {"context", "data", "inbox", "processed", "library", "models"}
SUFFIXES = {".md", ".svg", ".css", ".js", ".cjs", ".html", ".json", ".go", ".mod",
            ".sum", ".py", ".yaml", ".txt", ".srt"}
NAMES = {".dockerignore", ".gitignore", "Dockerfile", "LICENSE", "Makefile"}
SENSITIVE = re.compile(
    rb"-----BEGIN (?:[A-Z0-9 ]+ )?PRIVATE KEY-----|"
    rb"(?<![\w-])sk-[a-zA-Z0-9_-]{22,}|"
    rb"(?<![\w-])(?:ghp_|github_pat_)[a-zA-Z0-9_]{24,}|"
    rb"(?<![\w-])AIza[0-9A-Za-z_-]{35}|"
    rb"(?<![\w-])hf_[A-Za-z0-9]{24,}|"
    rb"(?<![\w-])AKIA[0-9A-Z]{16}|"
    rb"(?i:https?://[^/\s]+:[^/\s]+@)|"
    rb"(?i:authorization\s*:\s*bearer\s+[A-Za-z0-9._-]{20,})|"
    rb"(?i:[\"'](?:key|api_key|apiKey|password|access_token|accessToken|secret)[\"']\s*:\s*[\"'][^\"'\s]{20,}[\"'])|"
    rb"(?:/home/[a-z_][a-z0-9_-]*/|/Users/[A-Za-z0-9._-]+/)"
)


def entries():
    if MANIFEST.is_symlink():
        raise ValueError("Manifest cannot be a symlink")
    names = MANIFEST.read_text("utf-8").splitlines()
    if not names or names != sorted(set(names)):
        raise ValueError("Manifest must be nonempty, sorted and unique")
    for name in names:
        rel = PurePosixPath(name)
        # Only plain project paths and explicitly supported source formats.
        if (rel.is_absolute() or str(rel) != name or ".." in rel.parts or
                not re.fullmatch(r"[A-Za-z0-9._/-]+", name) or
                EXCLUDED.intersection(rel.parts) or
                rel.parts[0] in EXCLUDED_ROOTS or
                any(part.startswith(".env") for part in rel.parts) or
                (rel.name not in NAMES and rel.suffix not in SUFFIXES) or
                (rel.suffix == ".srt" and name != "web/static/sample.srt") or
                (rel.suffix == ".json" and name not in
                 {"internal/ai/providers.json", "addon/bridge/manifest.json"})):
            raise ValueError("Unsupported release path: " + name)
        source = ROOT / rel
        if (source.resolve(strict=True) != source or not source.is_file() or
                source.stat().st_size > 1_000_000):
            raise ValueError("Expected a regular source file: " + name)
        content = source.read_bytes()
        content.decode("utf-8")
        if b"\x00" in content or SENSITIVE.search(content):
            raise ValueError("Check this file for sensitive or binary content: " + name)
        yield name, content


def archive(files):
    output = BytesIO()
    with ZipFile(output, "w") as bundle:
        for name, content in files.items():
            header = ZipInfo(name, date_time=(1980, 1, 1, 0, 0, 0))
            header.create_system = 3
            header.external_attr = 0o100644 << 16
            bundle.writestr(header, content, compress_type=ZIP_DEFLATED, compresslevel=9)
    with ZipFile(output) as check:
        if len(files) != len(check.infolist()) or check.testzip():
            raise ValueError("ZIP integrity check failed")
        for name, content in files.items():
            if check.read(name) != content:
                raise ValueError("ZIP entry mismatch: " + name)
    return output.getvalue()


def output(name, data, check):
    dest = ROOT / "dist" / name
    if not check:
        if dest.parent.is_symlink() or dest.is_symlink():
            raise ValueError("Refusing to write through a symlink")
        dest.parent.mkdir(mode=0o700, exist_ok=True)
        tmp = None
        try:
            with NamedTemporaryFile(dir=dest.parent, delete=False) as f:
                tmp = f.name
                f.write(data)
                f.flush()
                os.fsync(f.fileno())
            os.replace(tmp, dest)
            tmp = None
        finally:
            if tmp and os.path.exists(tmp):
                os.unlink(tmp)
        print(dest.relative_to(ROOT))
    print(sha256(data).hexdigest(), dest.name)


def image_name(files):
    """Use the versioned reader tag as the release version."""
    match = re.search(rb"^    image: (karasu:[0-9]+\.[0-9]+\.[0-9]+)$",
                      files["compose.yaml"], re.M)
    if not match or match[0] not in files["compose.desktop.yaml"]:
        raise ValueError("Expected matching versioned CPU Compose files")
    name = match[1].decode()
    version = name.split(":")[1]
    if not files["docs/distribution.md"].startswith(("# Karasu " + version + " ").encode()):
        raise ValueError("Update the version in docs/distribution.md")
    if f'const version = "{version}"'.encode() not in files["cmd/karasu/main.go"]:
        raise ValueError("Update the version in cmd/karasu/main.go")
    if f'VERSION = "{version}"'.encode() not in files["ml/service.py"]:
        raise ValueError("Update the version in ml/service.py")
    for path in ("compose.dockge.yaml", "docs/anki.md", "tests/browser/Dockerfile", "tests/fixtures/Dockerfile", "tests/providers.py"):
        if name.encode() not in files[path]:
            raise ValueError(f"Update the version in {path}")
    return name


def release_images(files):
    reader = image_name(files)
    version = reader.split(":")[1]
    images = {reader: "", "karasu-speech:" + version + "-whisper-cpp": "speech",
              "karasu-ocr:" + version: "ocr"}
    definitions = files["compose.inference.yaml"].splitlines()
    for tag in (
        "karasu:" + version,
        "karasu-speech:" + version + "-whisper-cpp",
        "karasu-speech:" + version + "-faster-whisper",
        "karasu-speech:" + version + "-cuda",
        "karasu-ocr:" + version,
        "karasu-ocr:" + version + "-cuda",
    ):
        if ("  image: " + tag).encode() not in definitions and ("    image: " + tag).encode() not in definitions:
            raise ValueError("Missing matching versioned image in compose.inference.yaml: " + tag)
    for file in ("compose.yaml", "compose.desktop.yaml"):
        if files[file].count(b"file: compose.inference.yaml") != 2:
            raise ValueError("Expected two inference service references")
    return images


def checked_image(tag, role):
    # Docker metadata can reveal local paths or operator secrets. Reject
    # credential-like strings and unexpected runtime environment overrides.
    raw = subprocess.check_output(["docker", "image", "inspect", tag])
    meta, = json.loads(raw)
    config = meta["Config"]
    common = {"PATH", "LANG", "GPG_KEY", "PYTHON_VERSION", "PYTHON_SHA256",
              "PYTHONDONTWRITEBYTECODE", "PIP_DISABLE_PIP_VERSION_CHECK", "HOME"}
    allowed = common | ({"TMPDIR", "KARASU_DATA", "KARASU_CONTAINER", "KARASU_INTEGRATED"} if not role else set())
    entrypoint = ["python", "-I", "/opt/karasu/service.py", role] if role else ["karasu"]
    if (meta["Os"] != "linux" or meta["Architecture"] != "amd64" or
            config["User"] != "10001:10001" or config.get("Entrypoint") != entrypoint or
            config.get("Cmd") or
            any(v.partition("=")[0] not in allowed for v in config["Env"]) or
            SENSITIVE.search(json.dumps(config).encode())):
        raise ValueError("Review the image platform, user, entrypoint and configuration")
    version = subprocess.check_output(["docker", "run", "--rm", "--network", "none",
               "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges",
               "--pull", "never", meta["Id"], "-version"], stderr=subprocess.STDOUT).decode().strip()
    if version != "Karasu " + (role + " " if role else "") + tag.split(":")[1].split("-")[0]:
        raise ValueError("Image version does not match Compose")
    return meta["Id"]


def checksum(path):
    digest = sha256()
    with path.open("rb") as src:
        for block in iter(lambda: src.read(1 << 20), b""):
            digest.update(block)
    return digest.hexdigest()


def bundle(dest, files, source, addon):
    if dest.exists() or dest.is_symlink():
        raise ValueError("Use a new destination directory")
    tags = release_images(files)
    images = {tag: checked_image(tag, role) for tag, role in tags.items()}
    with TemporaryDirectory(dir=dest.parent, prefix=".karasu-release-") as work:
        root = Path(work) / "Karasu"
        root.mkdir(mode=0o700)
        content = {"Karasu-source.zip": source, "Karasu-Bridge.ankiaddon": addon,
                   "START-HERE.md": files["docs/distribution.md"],
                   "LICENSE": files["LICENSE"],
                   "THIRD_PARTY_NOTICES.md": files["THIRD_PARTY_NOTICES.md"]}
        for item in ("compose.yaml", "compose.desktop.yaml", "compose.inference.yaml", "compose.folders.yaml", "compose.models.yaml"):
            content[item] = files[item]
        for name, data in content.items():
            (root / name).write_bytes(data)
        with (root / "Karasu-linux-amd64.tar.gz").open("xb") as out:
            with gzip.GzipFile(fileobj=out, filename="", mode="wb", compresslevel=6, mtime=0) as stream:
                with subprocess.Popen(["docker", "image", "save", "--platform", "linux/amd64", *tags],
                                      stdout=subprocess.PIPE) as proc:
                    shutil.copyfileobj(proc.stdout, stream, length=1 << 20)
                    if proc.wait():
                        raise RuntimeError("Docker export failed")
        if any(checked_image(tag, role) != images[tag] for tag, role in tags.items()):
            raise RuntimeError("An image changed during export")
        sums = "".join(f"{checksum(p)}  {p.name}\n" for p in sorted(root.iterdir()))
        (root / "SHA256SUMS").write_text(sums, encoding="ascii")
        root.rename(dest)
    print("Distribution", dest)


def main():
    cli = ArgumentParser(description=__doc__)
    modes = cli.add_mutually_exclusive_group()
    modes.add_argument("--check", action="store_true", help="verify the release in memory only")
    modes.add_argument("--bundle", type=Path, help="also export the three CPU images and guides to a new directory")
    args = cli.parse_args()
    if args.bundle and (args.bundle.exists() or args.bundle.is_symlink()):
        raise ValueError("Use a new destination directory")
    files = dict(entries())
    release_images(files)
    source = archive({"karasu/" + key: value for key, value in files.items()})
    addon = archive({
        "__init__.py": files["addon/bridge/addon.py"],
        "ledger.py": files["addon/bridge/ledger.py"],
        "manifest.json": files["addon/bridge/manifest.json"],
    })
    print("Verified", len(files), "source files")
    if args.bundle:
        bundle(args.bundle, files, source, addon)
    output("Karasu-source.zip", source, args.check)
    output("Karasu-Bridge.ankiaddon", addon, args.check)


if __name__ == "__main__":
    main()
