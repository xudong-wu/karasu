# Development

The service is a foreground Go program. It embeds its HTML, CSS and JavaScript and needs no frontend build. The reader packages media and text helpers. Speech and OCR use independent containers. The Anki companion runs in the Python environment supplied by Anki.

| Area | Responsibility |
| --- | --- |
| `cmd/karasu` | CLI, private data directory lock, network binding and shutdown |
| `internal/httpapi` | Host, origin, cookie and request checks, streaming, reader and settings routes |
| `internal/library` and `internal/caption` | Durable jobs, SQLite summary index, subtitle versions, edits, exports and frame-aligned MP3 clips |
| `internal/inbox` | Stable input groups, transfer to a staged lesson, receipt checks and watcher shutdown |
| `internal/media` and `worker` | Link import, process cancellation, media decoding, screen detection and caption matching |
| `internal/inference` | Task routing, endpoint validation, request budgets and protocol adapters |
| `ml` | Private socket server, local speech decoders and Japanese OCR |
| `internal/study` | Unicode selections, context digests, optional inflection hints, conversation budget and chunked AI proofreading |
| `internal/ai` | Profile store, provider catalog and model protocol adapters |
| `internal/transport` | Restricted video downloads, endpoint transport and SSH subprocess lifetime |
| `internal/anki` and `addon` | Scoped desktop lookups, durable notification inbox and conservative note updates |
| `internal/config` and `internal/private` | Operator configuration, private files and safe errors |
| `web/static` | Reader, conversation panel and independently addressable settings sections |

## Docker tests

Run these commands from a clean copy of the extracted source. Keep local media, credentials and models outside the build context. Building the application runs the Go tests and offline Python recognition tests. The builder also supports repeatable unit tests and a library microbenchmark.

```sh
python3 tests/compose.py
docker compose build
docker build --target builder -t karasu-dev:check .
docker run --rm --network none karasu-dev:check go vet -mod=readonly ./...
docker run --rm --network none karasu-dev:check go test -count=1 -mod=readonly ./...
docker run --rm --network none karasu-dev:check go test ./internal/library -run '^$' -bench Shelf -benchmem
```

For the race detector, use a disposable Go builder with a C compiler and `CGO_ENABLED=1`. Run `go test -race -count=1 ./...` there. The shelf benchmark times page reads with 10,000 pre-indexed synthetic lessons. It excludes startup, substring search, HTTP and browser rendering.

### Synthetic videos

The developer-only image uses Open JTalk, the NAIST dictionary, the Nitech voice and Noto CJK. It enables the additional Debian package components required by that voice. Keep this image and generated clips private. The product image and source bundle exclude the test voice and rendered files.

```sh
export CLIPS="$(mktemp -d)"
docker build -t karasu-test:clips - < tests/fixtures/Dockerfile
docker run --rm --network none --user "$(id -u):$(id -g)" \
  --mount "type=bind,src=$PWD,dst=/check,readonly" \
  --mount "type=bind,src=$CLIPS,dst=/clips" karasu-test:clips
```

### Reader and persistence

Use unique project names and free ports for all disposable tests. Never point a test at a personal volume. The host scripts use Python 3 with assertions enabled. These examples intentionally discard only their own synthetic volumes at the end.

```sh
export KARASU_PORT=18767 COMPOSE_PROJECT_NAME=karasu-smoke
docker compose up -d --no-build --pull never --wait
python3 tests/selfhost.py --port "$KARASU_PORT" --video "$CLIPS/sky.mkv"
docker compose down
docker compose up -d --no-build --pull never --wait
python3 tests/selfhost.py --port "$KARASU_PORT" --video "$CLIPS/sky.mkv" --verify
python3 tests/matrix.py --port "$KARASU_PORT" --fixtures "$CLIPS"
```

The smoke test checks browser-origin restrictions, edits, exports, waveform, range requests and MP3 clips. The matrix exercises speech-only, quiet voice, moving captions, paired lines, missing speech with visible captions, static logos, genuine silence and embedded text. It compares text inside reference intervals. Its similarity scores cover synthetic material only.

### Job recovery and isolation

Keep the smoke project running. This second disposable project intentionally kills its own test container with two workers active. It also checks cross-project cookies, stale operations, full queues, resubmission and cancellation of a rescan with existing audio.

```sh
export KARASU_PORT=18768 COMPOSE_PROJECT_NAME=karasu-queue-test
export KARASU_WORKERS=2 KARASU_QUEUE_SIZE=2 KARASU_THREADS=4
docker compose up -d --no-build --pull never --wait
python3 tests/operations.py --port 18768 --fixtures "$CLIPS" --state "$CLIPS/run.json" start
docker compose kill -s SIGKILL karasu
docker compose up -d --no-build --pull never --wait
python3 tests/operations.py --port 18768 --other 18767 --state "$CLIPS/run.json" isolation
python3 tests/operations.py --port 18768 --state "$CLIPS/run.json" resume
```

### Browser checks

The standalone browser image starts the packaged service and a simulated model inside a container with networking disabled. It uses temporary storage for the library, model editor, generated credentials and Chromium profile. It tests phrase selection, follow-ups, stale tabs, settings, privacy, the inbox and file management. Its browser dependencies stay out of the production image.

```sh
docker build -t karasu-test:browser - < tests/browser/Dockerfile
docker run --rm --init --network none --user "$(id -u):$(id -g)" --read-only --cap-drop ALL \
  --security-opt no-new-privileges --shm-size=256m \
  --tmpfs /tmp:rw,nosuid,nodev,size=384m,mode=1777 \
  --mount "type=bind,src=$PWD,dst=/check,readonly" karasu-test:browser
```

To preview the queue test in a separate fresh profile, install Playwright Core and Chromium on the preview machine. The host preview expects the 65 lessons seeded by the previous step. Check the project names before cleanup.

```sh
CHROMIUM=/usr/bin/chromium node tests/reader.cjs 18768
docker compose -p karasu-queue-test down --volumes
docker compose -p karasu-smoke down --volumes
```

### Test task isolation and compatible providers

After building the default CPU images and generating the fixtures, run `python3 tests/providers.py --fixtures "$CLIPS"`. This creates fresh, randomly named test projects with simulated providers and disposable keys. It checks speech-only and OCR-only uploads, two mixed configurations, authentication errors, malformed results, per-attempt caps, redaction and preservation of early results. Each test removes its own volumes on completion.

### Extending recognition

`internal/inference.Backend` is the provider boundary. The reader authorizes a task, validates request sizes and controls the endpoint. Each job has a session with independent request counts and failures for speech and OCR. For a new wire protocol, implement `Infer` and select it in the backend factory. Return the same normalized schema for the existing media pipeline. Keep URLs, keys, provider error bodies and raw input out of logs, browser settings and job metadata.

Local providers implement `Engine.infer` in the corresponding service image. `ml/service.py` serves only the routes assigned to its task. OCR handles PNGs for `locate`, `read`, `line` and `gate`. Register new OCR engines in `ml/ocr.py`. Return Unicode text, confidence and normalized bounding boxes for location. Keep ONNX and speech runtime dependencies out of the reader.

Add a decoder in `ml/recognizers.py`. It must accept a local mono 16 kHz WAV and return segments with text, token probabilities, token times in milliseconds and a clock map in seconds. Engines returning original word times use an identity map. The shared speech layer owns chunking, gap checks, sentence formation and time conversion. Register the engine and approved model formats in `internal/config/processing.go` and the adapter registry. Pin dependencies with hashes and add an opt-in build stage when necessary. The settings form reads the installed options and numeric ranges from the server.

## Release checklist

1. Review changes to server responses, settings, worker inputs and browser storage. Keep secrets out of fixtures. Never use a personal Anki collection in automated tests.
2. Keep `scripts/release-files.txt` sorted and explicit. Update `.dockerignore` and Go embed directives for new runtime assets. Additions to the source release and Docker context are separate decisions.
3. Run `python3 scripts/package.py --check` and then `python3 scripts/package.py`. Inspect the files in `dist/Karasu-source.zip`. The pattern check can catch common secret formats, but a human still needs to review any changed public files.
4. Extract into a clean directory. Verify the build and tests there. Build all three default images for the intended platform and check them with a blank volume.
5. From that same fresh copy, run `python3 scripts/package.py --bundle ../Karasu`. The destination must be new and its parent must exist. The helper verifies all three CPU image tags, architectures, runtime users, environment keys and executable versions. It requires a Docker engine supporting `docker image save --platform linux/amd64`. These checks cannot establish the contents of arbitrary layers. Build from clean source and inspect the image history.
6. In the distribution directory run `sha256sum --check SHA256SUMS`, `gzip -t Karasu-linux-amd64.tar.gz` and `docker load -i Karasu-linux-amd64.tar.gz` on a fresh test engine. Use the outer Compose files with `--no-build --pull never` to smoke-test the loaded images. Exclude all developer test images, work volumes and generated videos.

The Docker build runs `tests/recognition.py` and `tests/inference.py` offline with the packaged worker dependencies. These tests cover the VAD clock, repeated caption positions, fallback modes, sparse coverage and matching. When updating whisper.cpp, verify its full JSON token timestamps and VAD mapping with an actual speech sample. The voice and OCR models are fetched at image build time. The source ZIP omits weights, decks, dictionaries, videos and account credentials. Review upstream distribution terms and source obligations before a public release.
