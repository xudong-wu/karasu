# Karasu 0.6.0 · 日语精读

This folder is a clean, single-user distribution for Linux AMD64. It contains no lessons, personal dictionaries or account credentials. Docker with Compose is required for the prebuilt images. Give each learner a separate installation.

## Quick start

Open a terminal in this folder. Keep this folder name and location stable so Compose uses the same project volume on later starts. If port 8767 is already occupied, first run `export KARASU_PORT=8768` and use that port in your browser.

```sh
sha256sum --check SHA256SUMS
docker load -i Karasu-linux-amd64.tar.gz
docker compose up -d --no-build --pull never --wait
```

Open [Karasu](http://127.0.0.1:8767/) or [the alternate port](http://127.0.0.1:8768/). Click **打开示例原稿**. Use the top-right gear for reading preferences, models, API keys and Anki. An explanation model is optional. SSH is unnecessary for this setup. To stop, use `docker compose down` in this directory. Keep the volume to preserve lessons and settings.

## 中文说明

在本目录执行上面的三条命令。打开 [精读页](http://127.0.0.1:8767/)，点 **打开示例原稿**。导入有权保存的视频后，点时间码定位，按 **R** 回听，点 **MP3** 下载整句原声。

右上角的齿轮可以设置字号、行距、句首句尾留白、讲解语言、默认模型和密钥。拖选日文按 **A** 讲解，按 **Enter** 追问。默认部署无需 SSH，也无需模型密钥就能使用原稿、查词和回听。

## Speech and OCR

The default stack has three containers. Keep `compose.inference.yaml` beside the reader Compose file. The two local recognizers have no network connection or access to your library. They run on CPU by default. Choose **只识别语音** for audio alone or **只识别画面中的日文** for frames alone.

Configure only the tasks you want to send to an external model. Set `KARASU_SPEECH_URL`, `KARASU_SPEECH_MODEL` and optional `KARASU_SPEECH_API_KEY` for timestamped speech. The equivalent `KARASU_OCR_` variables configure a vision model. Each URL disables that task’s local container. External calls can incur charges, including on inbox imports. See `karasu/docs/recognition.md` in the source ZIP for API contracts, key files and optional GPU builds.

默认启动精读、语音识别和画面识别三个容器，请保留同目录的 `compose.inference.yaml`。可分别选择 **只识别语音** 或 **只识别画面中的日文**。只有配置了对应的外部接口，音频片段或画面才会发送到该接口。收件箱自动导入也受此设置影响。

Automatic import prefers the supplied or embedded captions. Without a usable track, Karasu transcribes Japanese locally with Whisper and checks for recurring captions on the video. No API key is required. Use a Linux AMD64 CPU with AVX2 for this image. On an existing video, choose **··· → 语音＋日文画面校对**. Compare versions above the transcript. Check names, quiet speech and noisy scenes against the audio.

已有视频漏句时，点 **日文原稿 → ··· → 语音＋日文画面校对**。原有版本会保留。识别需要几分钟，结果可以切换比较。语音识别在容器内运行，无需密钥。

## Recognition preferences and capacity

Open [字幕识别](http://127.0.0.1:8767/settings#recognition) to select an installed speech model or language, control voice detection, tune the caption search or disable the extra pass over long speech gaps. Dotted timestamps indicate unchecked speech found on that extra pass. Listen to the original before saving it to Anki. Earlier tracks remain available. New jobs use the settings saved at submission time.

One job runs at a time by default, with room for 12 more. Cancel or retry from **课程库**. Waiting jobs and incomplete work resume from their saved inputs on restart. Set `KARASU_WORKERS`, `KARASU_THREADS`, `KARASU_QUEUE_SIZE` and video limits in the Compose environment. See `karasu/docs/recognition.md` in the source ZIP for all settings, local weights and optional Faster Whisper CPU and NVIDIA builds. The archive includes the standard CPU builds.

**设置 → 字幕识别** 可以选择音频语言、离线模型、语音检测和画面识别参数。系统会在同一个视频中寻找多处字幕区域，复查长时间的语音空白。点线时间码表示复查补充的行，请对照原声校对。可在 **课程库** 取消或重试任务。默认处理一个视频，另有 12 个排队位置。

## Upgrade

Keep the same Compose project name, directory, private settings and mounts. Let active jobs finish. Back up the stopped library, keep the previous release and load the new archive before starting with the updated Compose files. Refresh the browser after an upgrade. A changed port has separate browser preferences and conversation history. Avoid deleting volumes.

## Debug logs and optional YouTube proxy

Click **查看日志** next to a failed lesson or open [调试日志](http://127.0.0.1:8767/settings#logs) or [the alternate port](http://127.0.0.1:8768/settings#logs). Copy the filtered events to report a failure. The panel retains up to 200 events in memory. Restarting clears them. Docker stores its own sanitized events. URLs, proxy addresses, filenames, credentials and study text are excluded.

YouTube connects directly by default. Set `KARASU_YOUTUBE_PROXY` to an HTTP proxy address with a port and no credentials. Docker bridge networking needs a proxy reachable from the container. Linux desktop mode shares host networking, so a proxy on the host loopback works there. Choose a fresh directory or your existing desktop data directory. The command below assumes your shell already sets `https_proxy` to the required HTTP proxy.

```sh
export KARASU_UID="$(id -u)" KARASU_GID="$(id -g)" KARASU_PORT=8768
export KARASU_DESKTOP_DIR="$HOME/.local/share/karasu-reader"
export KARASU_YOUTUBE_PROXY="${https_proxy:?Set the HTTP proxy first}"
install -d -m 0700 "$KARASU_DESKTOP_DIR"
docker compose -f compose.desktop.yaml up -d --no-build --pull never --wait
```

Use the same environment and files for later starts and stops. Keep the data and inbox directories separate from other instances. See the source ZIP's `docs/self-hosting.md` and `docs/anki.md` for details.

点课程上的 **查看日志**，或打开 **设置 → 调试日志**。在容器中访问 YouTube 时，如果代理只监听 Linux 主机本地端口，可用以上桌面模式。只给 YouTube 下载器设置代理，其他功能不受影响。

## Optional Linux host folders

The default Compose setup uses a named volume. You can instead give a new installation dedicated host folders. Load the image as above, then use the following commands in place of the default start command. Keep these paths separate from this distribution.

```sh
export KARASU_UID="$(id -u)" KARASU_GID="$(id -g)"
export KARASU_DATA="$HOME/.local/share/karasu-container"
export KARASU_INBOX="$HOME/Videos/Karasu/Inbox"
export KARASU_PROCESSED="$HOME/Videos/Karasu/Processed"
install -d -m 0700 "$KARASU_DATA" "$KARASU_INBOX" "$KARASU_PROCESSED"
docker compose -f compose.yaml -f compose.folders.yaml up -d --no-build --pull never --wait
```

The override replaces the default volume mount. If you have existing data, follow the migration notes in `karasu/docs/self-hosting.md` inside the source ZIP first. Use the same environment and Compose files on later starts. To stop, run `docker compose -f compose.yaml -f compose.folders.yaml down`.

Open [the inbox](http://127.0.0.1:8767/#inbox) or [use the alternate port](http://127.0.0.1:8768/#inbox). Drop a video and its same-stem SRT or VTT into the inbox. Standalone subtitles work too. The service watches while running. Use a temporary `.part` suffix for unfinished transfers. Originals move into the processed library when admitted. Use **课程库** to search, download originals, rename a lesson or move it to the trash. You can restore it until permanently deleted.

在 Linux 上可使用以上命令挂载三个独立的主机目录。默认启动方式使用数据卷，切换目录前请先阅读迁移说明。收件箱中的视频和同名字幕会在稳定六秒后自动入库，原件随课程保存。点 **课程库** 可下载原件、改名或移到回收站。在回收站可以恢复课程，永久删除后才会释放空间。

## Included files

- `Karasu-linux-amd64.tar.gz` contains all three default images for `docker load`. It includes the reader, importer, FFmpeg, Japanese Whisper, voice detection and OCR.
- `compose.yaml` runs the reader on loopback. It stores lessons and private settings in a Docker volume. For a source build, extract the ZIP and use the Compose file inside the extracted project.
- `compose.inference.yaml` defines the separate speech and OCR services. It is required for both deployment modes.
- `compose.desktop.yaml` provides Linux host networking for loopback services such as Anki or a desktop proxy.
- `compose.folders.yaml` maps dedicated host folders for a Linux installation.
- `compose.models.yaml` adds a read-only mount for local speech models.
- `Karasu-source.zip` contains source code, tests and guides in `karasu/docs`. Start with `quickstart-zh.md` or the English `README.md`.
- `Karasu-Bridge.ankiaddon` is optional. Automatic sentence audio requires the Linux desktop configuration on the Anki machine. Read `karasu/docs/anki.md` first. The default container supports browser lookup and MP3 downloads.
- `SHA256SUMS` contains integrity checks for the nine other files, including this guide.

Protect the data volume and backups. Tutor credentials are stored in private plaintext files. Keep deployment settings, endpoint credentials and key files private. Never share your personalized volume. Review third-party redistribution requirements before publishing an image.
