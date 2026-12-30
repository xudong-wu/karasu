# Contributing to Karasu

Thanks for helping improve Karasu! See [docs/development.md](docs/development.md) for architecture notes and the full Docker test workflow.

## Ground Rules

1. **Docker Compose first:** Target the container images and Compose configurations. Keep runtime dependencies inside the image and user data/credentials in volumes or explicit mounts.
2. **Zero frontend build & zero `innerHTML`:** Keep `web/static/` plain HTML, CSS, and vanilla JS using `textContent` / DOM builders only (strict CSP, no inline scripts).
3. **Privacy & release hygiene:**
   - Never commit personal paths, hostnames, credentials, real user media, or private notes.
   - Keep `scripts/release-files.txt` sorted and in sync with added/removed source files, and keep `.dockerignore` allowlisted for build inputs.
   - Verify with `python3 -I scripts/package.py --check` before opening a PR.

## Local Checks Before Submitting

```sh
python3 -I scripts/package.py --check
python3 -I tests/compose.py
for f in web/static/*.js; do node --check "$f" || exit 1; done
docker build --target builder -t karasu-dev:check .
docker run --rm --network none karasu-dev:check go vet -mod=readonly ./...
docker run --rm --network none karasu-dev:check go test -count=1 -mod=readonly ./...
```
