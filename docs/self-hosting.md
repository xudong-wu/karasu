# Self-hosting Karasu

## Choose the host

Docker Compose starts the reader, a speech service and an OCR service. Only the reader can access your lessons. No SSH configuration, systemd unit, remote processing server or cloud subscription is needed to read local media. A language model is an optional separate service.

The supplied archive targets **Linux AMD64**. It was exercised on that platform with Docker Compose. Other architectures need an appropriate build and matching Python wheels.

Start from the [quick start](../README.md#start-with-docker) in the extracted source directory. Keep the same Compose project name and directory for future runs so that you reuse the same volume.

| Task | Command |
| --- | --- |
| Inspect readiness and published port | `docker compose ps` |
| Check from inside the container | `docker compose exec karasu karasu -healthcheck` |
| View startup errors | `docker compose logs --tail 40 karasu speech ocr` |
| Stop, retaining the volume | `docker compose down` |
| Start after loading an updated image | `docker compose up -d --no-build --pull never --force-recreate --wait` |
| Rebuild after changing source | `docker compose up -d --build --wait` |

### Offline installation

Keep `compose.yaml` and `compose.inference.yaml` together. For Linux desktop access to Anki, use `compose.desktop.yaml` with that same inference file. Load all three default images in one command.

```sh
docker load -i Karasu-linux-amd64.tar.gz
docker compose up -d --no-build --pull never --wait
docker compose ps
```

The reader serves HTTP on loopback. The local recognition services communicate over separate Unix sockets and publish no ports. Each runs with Docker networking disabled and accesses only its socket volume, temporary files and model files. Local recognition starts on CPU by default. To run one task on a GPU or use an external API, follow [independent services](recognition.md#independent-services). If you only need an external endpoint, no GPU is required on the reader machine.

### Storage

- The default reader runs as UID/GID 10001 with a read-only root filesystem. Its writable volume is `/data`. Personal state lives at `/data/private` and processing scratch files go in `/data/jobs`.
- Allow space for the source, temporary processing copy, audio, a browser-compatible conversion when required and old transcript versions. Videos default to a 4 GiB size cap and a four-hour duration cap. See [capacity controls](recognition.md#capacity) to change these. Sidecar text is capped at 8 MiB. When possible, the local processor shares the original using a temporary hard link. Clips include 0.08–90 seconds of source audio including padding.
- Keep one server per library. Before backing up, let imports finish, close the desktop bridge if present and cleanly stop Karasu. Back up the entire private directory or named volume, including any SQLite sidecar files, with permissions intact. Treat the backup as a secret. Restore into an empty volume or private directory under the same UID. Browser history and reading preferences need separate handling.
- **Avoid `docker compose down -v`** if the volume contains lessons. Replacing the image leaves the volume alone. Never use `docker commit` on a personalized container to make a release.
- A browser at `127.0.0.1` has different storage from one at `localhost`. Pick one origin and keep using it.

## Upgrade a library

Let the active jobs finish. Keep a private backup of the stopped library, local configuration and existing Compose files. Load the updated archive and replace the public Compose files with their matching versions. Upgrading from 0.5 also requires the new `compose.inference.yaml` in the same directory. Preserve the project name, host folders, private overrides, UID and port. Start with the same file stack using `up -d --no-build --pull never --wait`. The first start scans existing lesson metadata and rebuilds the in-memory index. Refresh the page and verify an edited lesson and its audio. Existing transcripts are left in place until you request a new version. For a rollback, keep the previous image tag, Compose files and backup together.

## Japanese speech and on-screen subtitles

Automatic import first checks sidecar and embedded text. It keeps usable automatic captions when available. Missing or sparse automatic captions trigger Japanese speech recognition when the video has audio. To force another pass on an existing lesson, use **··· → 语音＋日文画面校对**. Explicit OCR and track-only imports bypass speech recognition.

The offline speech image includes [whisper.cpp](https://github.com/ggml-org/whisper.cpp), [Whisper large-v3-turbo Q5_0](https://huggingface.co/ggerganov/whisper.cpp) and [Silero VAD](https://huggingface.co/ggml-org/whisper-vad). The build verifies the source and both model files by SHA-256. Use `--build-arg MODEL_HOST=https://your-mirror.example` for a compatible mirror. No download, API key or GPU is required at runtime for local recognition. On Linux AMD64 use a CPU with AVX2 and allow several GiB of available memory for media jobs.

See [recognition settings](recognition.md) for language selection, additional weights, CPU and CUDA options, queue sizing and recovery. The worker maps tokens back to the video timeline after silence removal. It samples the opening and later frames to find repeated subtitle positions, then compares complete lines by timing, text and OCR confidence. The combined version keeps speech without matching screen text. The separate speech version remains selectable. The manual crop tool always uses the selected region. All machine-recognized lines start unchecked. Background music, quiet speech and names can still produce errors or omissions.

## Download diagnostics

Open **设置 → 调试日志** to view the 200 most recent events from the running process. Use **查看日志** on a failed lesson to filter by that lesson. The panel refreshes every three seconds while visible. Pause it by clicking **自动刷新**. Copying includes the version, proxy mode, timestamps in UTC, diagnostic codes and available durations, exit codes and HTTP status codes.

Restarting clears the in-memory list. Docker retains its own event stream according to its logging settings. Use `docker compose logs --tail 60 karasu` for startup failures or when the page cannot open. The event stream excludes raw downloader output, provider responses, file paths, link parameters and lesson IDs. The private panel uses a lesson ID for filtering and excludes it from copies. Old failures have no event history. Retry the affected lesson to record a new attempt.

| Code | What to check |
| --- | --- |
| `network.reset`, `network.timeout`, `network.dns` | Container connectivity and DNS. A browser and the container may use different networks or proxies. |
| `network.proxy`, `network.refused` | Proxy address, port, and availability from the container. HTTP 407 indicates a request for proxy authentication. |
| `download.denied`, `youtube.challenge` | Check source permissions. Use a local copy you have permission to import. |
| `download.rate_limit` | Allow time before retrying. |
| `direct.invalid` | Use a public, direct video link. Web pages and private network destinations are rejected. |
| `storage.failed` | Check mounted directory ownership and available space. |
| `speech.ready`, `ocr.region` | Speech recognition completed or a recurring caption region was found. |
| `speech.service`, `ocr.service` | Check the indicated service with `docker compose ps`. For an external endpoint check its URL, model, credentials and status code. |
| `ml.format` | Check the endpoint response against [the required API formats](recognition.md#external-model-apis). |
| `ml.limit` | The external request budget ran out. Review completed lines before increasing the limit. |
| `ml.changed` | An earlier job was held after the external destination changed. Confirm the new destination before retrying. |
| `speech.empty`, `speech.failed` | No speech was detected or the recognizer could not finish. Check the sound, image version and available memory. OCR can still provide a transcript. |
| `video.sparse` | Text covers a small part of the lesson or speech recognition left a gap above the chosen threshold. Check the indicated section or supply subtitles. |
| `import.backoff`, `video.timeout` | Temporary failure awaiting retry or the configured processing time budget ran out. |
| `speech.recovered` | The second speech pass added unchecked lines within a previously empty interval. Listen to the dotted timestamps. |
| `speech.adaptive`, `ocr.regions` | Automatic sensitivity changed or multiple caption areas were detected. |

### Optional YouTube proxy

By default yt-dlp connects directly. To route YouTube video and subtitle requests through a trusted HTTP proxy, set `KARASU_YOUTUBE_PROXY=http://proxy:8080` in the Compose environment and recreate the container using the same project, mounts and Compose files. Replace the example with a reachable address. Only an HTTP proxy URL with an explicit port is supported. Leave out credentials, paths and query strings. Keep proxy settings outside the image and distributed files. An empty value restores direct connections.

On a standard Docker bridge, loopback refers to the container. For a proxy bound only to your Linux desktop's loopback, use the [Linux desktop setup](anki.md#linux-desktop-container) and export the variable before starting the service. For example, if your existing `https_proxy` is an HTTP proxy without credentials, run

```sh
export KARASU_UID="$(id -u)" KARASU_GID="$(id -g)"
export KARASU_YOUTUBE_PROXY="${https_proxy:?Set the local HTTP proxy address first}"
docker compose -f compose.desktop.yaml up -d --no-build --pull never --wait
```

The desktop setup shares the host network and binds the web application to loopback. Keep distinct data directories if you run a second instance. The YouTube setting has no effect on direct video URL checks, model requests, Anki or local OCR. A configured proxy receives YouTube traffic. There is no automatic direct fallback when that proxy fails.

### Optional YouTube cookies

If YouTube rejects downloads with a login or bot challenge (`youtube.challenge`), export a Netscape `cookies.txt` from a private/incognito browser window signed into YouTube (then close that incognito window so the browser does not rotate the session), and upload it under **设置 → 模型与密钥 → YouTube 下载凭证**. Karasu strips all non-YouTube/Google domains before storing `youtube-cookies.txt` (`0600`) inside your private data volume, never returns the file to the browser, and hands each `yt-dlp` job an isolated temporary copy. Operators can also mount a read-only cookie file and point `KARASU_YOUTUBE_COOKIES_FILE` to its container path.

## Watched folders

Use a private, dedicated drop folder. Karasu scans its top level on startup and approximately every two seconds while running. No browser tab or separate file service is required. Keep the directory names stable while the service runs. A second Karasu instance cannot use the same inbox or processed directory on Linux.

Use private directories with ownership matching the container UID. Keep the inbox, library and private state separate when using host mounts. In the base Compose file, set `KARASU_INBOX=off` to disable polling.

### Docker with host folders

The base file uses `/data/private/inbox` and `/data/private/library` inside its named volume. Variables in that file specify **container paths**. To use directories on a Linux host, add the included `compose.folders.yaml` override. It reads all three variables as **host paths**, runs as your UID and GID and mounts them as `/data`, `/inbox` and `/processed`. Choose three dedicated, non-overlapping directories outside the source tree.

This example starts a **fresh** installation with a loaded image. The override replaces the named volume mount. Stop an existing instance and migrate its files first if you want to keep using that library.

```sh
export KARASU_UID="$(id -u)" KARASU_GID="$(id -g)"
export KARASU_DATA="$HOME/.local/share/karasu-container"
export KARASU_INBOX="$HOME/Videos/Karasu/Inbox"
export KARASU_PROCESSED="$HOME/Videos/Karasu/Processed"
install -d -m 0700 "$KARASU_DATA" "$KARASU_INBOX" "$KARASU_PROCESSED"
docker compose -f compose.yaml -f compose.folders.yaml up -d --no-build --pull never --wait
```

Use `--build` in place of `--no-build --pull never` for a source build. Repeat these exports for subsequent Compose commands or save the resolved values in a private local environment file. Stop with `docker compose -f compose.yaml -f compose.folders.yaml down`. To enable local Anki integration on a Linux desktop, use `compose.desktop.yaml` as the first file and follow [the desktop guide](anki.md). The add-on needs the host path to the private state.

### What happens to a file

1. Drop a video, an SRT/VTT, or both with the same case-sensitive stem, such as `lesson.mkv` and `lesson.srt`. Use one video and one subtitle at most per stem. Extensions are case-insensitive. Supported video extensions are MP4, MKV, WebM, MOV, M4V, AVI, TS, MPEG, MPG, OGV and FLV.
2. Keep both files together during the six-second settling period. For long downloads use `lesson.mkv.part` and rename when complete. A paused transfer can look complete on filesystems without Linux read leases. Hidden files, subdirectories and symbolic links are ignored. Linux also skips hard links. Late subtitles can be added through the reader's subtitle tools.
3. Karasu stages a copy in the processed folder, verifies the same inputs are still present, and syncs the original bytes and metadata before removing those inputs from the inbox. Allow room for both copies. Filesystems can differ.
4. Invalid input, an ambiguous pair or a missing video processor leaves files in the inbox. Check **课程库 → 收件箱**. Fix or move the affected files and use **重新检查** after correcting a permission or storage problem. If an interrupted transfer left an already imported file, verify the lesson, then move the redundant input out of the inbox.
5. Once admitted, video processing runs in the normal queue. A failed job keeps its original inside the lesson. Open the lesson and choose **重试**. Interrupted video jobs and pending retries resume on startup. A full queue leaves unaccepted inbox items in place.

Open [课程库](http://127.0.0.1:8767/#library) to search, download the original video or standalone subtitle, rename a lesson, or move it to the trash. Displayed sizes count regular lesson files, including processed media. The original download uses the current title. For edited text use the reader's TXT or SRT export. Renaming changes the title while the folder ID and URLs stay stable. Operations are unavailable while a video is being processed.

The [trash](http://127.0.0.1:8767/#trash) lives in `.trash` under the processed directory. Restoring brings back all versions and the original ID. There is no automatic expiry. Permanent deletion requires a second confirmation in the trash, removes the lesson and clears related discussions in the current browser. Anki notes and other browsers keep their own copies.

### Moving an existing library

Changing a variable selects a directory. It does not copy or merge files. Stop Karasu, keep a backup, and copy the **contents** of the old library, including `.trash` and all ID folders, into the new empty processed directory. For a default Compose volume the old library is `/data/private/library`. When changing the state mount too, preserve the rest of `/data/private` separately, including settings and queue sidecars. Preserve private permissions, set ownership for the new service UID, then start and verify playback and bookmarks before retiring the old copy. Back up all three folders when using separate paths.

## Private HTTPS access

A plain deployment is for a trusted single-user machine. The port is published on host loopback. Avoid publishing it to the LAN or joining the container to an untrusted network. Anyone able to access the service can use its models, read its library and edit its settings.

For personal access from another device, place an HTTPS reverse proxy **on the same host** in front of the loopback port. Use the separate override to require a single username and password. Set the exact external HTTPS origin including a nonstandard port if needed, with no path or trailing slash. Replace `reader.example.org` below with the actual host name.

```sh
export KARASU_ORIGIN=https://reader.example.org
install -d -m 0700 "$HOME/.config/karasu"
export KARASU_PASSWORD_FILE="$HOME/.config/karasu/web-password"
python3 - <<'PY'
from pathlib import Path
import os, secrets
p = Path(os.environ["KARASU_PASSWORD_FILE"])
with p.open("x") as f:
    f.write(secrets.token_urlsafe(36) + "\n")
p.chmod(0o444)
PY
docker compose -f compose.yaml -f compose.https.yaml up -d --no-build --pull never --wait
```

Use the already loaded image or replace `--no-build --pull never` with `--build` for a source build. The generated file is readable by the container UID inside a private directory. The example refuses to replace an existing password. An administrator can also provision a protected file that is readable by UID 10001. Use a dedicated random password of 24–512 printable ASCII characters without spaces. Keep it outside the repository. Log in as `karasu` with the password from that file. Use the same override files and environment on subsequent starts.

Terminate TLS at the proxy, preserve the original Host header including any nonstandard port, preserve Authorization and Origin, and proxy the entire site at `/`. Disable response buffering for streaming replies and allow HTTP byte ranges, adequate request sizes and long uploads. Do not log bodies, authentication headers or cookies. A minimal Caddy example for an existing proxy is

```text
reader.example.org {
    reverse_proxy 127.0.0.1:8767 {
        flush_interval -1
    }
}
```

Origin and password file must be set together. Through this mode browser cookies are marked Secure and the desktop APIs are unavailable. The loopback health probe returns a readiness flag. This is one shared account. Give independent learners separate instances, data volumes and credentials.

## Troubleshooting

- **No video options**. Check the image version and startup logs. The standard image enables its integrated processor. A custom `runtime.json` can override it.
- **A link fails**. Site rules and network access can differ by host. Import a permitted local video or subtitle file. Direct links must use public HTTP or HTTPS at ports 80 or 443. Private network links are blocked.
- **No visible captions**. Run **··· → 语音＋日文画面校对** if the video contains Japanese speech. Use the crop tool for visible text or attach a subtitle file.
- **A local model is unreachable from Docker**. Loopback in a normal container refers to that container. Use a trusted HTTPS endpoint or Linux [desktop mode](anki.md#linux-desktop-container) for a host-loopback model.
- **Changes seem missing**. Confirm the Compose project, mounted volume, origin and browser profile. After a server restart, refresh the page to obtain a new session cookie.
