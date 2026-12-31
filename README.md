# Karasu

A single-user Japanese study reader. Import a video or a subtitle file, click Japanese text to replay it, look up words with Yomitan, and ask follow-up questions about a phrase without losing the sentence.

[简体中文入门](docs/quickstart-zh.md) · [Self-hosting](docs/self-hosting.md) · [Recognition and capacity](docs/recognition.md) · [Models and privacy](docs/providers.md) · [Anki and Yomitan](docs/anki.md) · [Development](docs/development.md)

## Start with Docker

From the extracted `karasu` directory, choose one way to start the service. With a downloaded Linux AMD64 archive alongside that directory, run

```sh
docker load -i ../Karasu-linux-amd64.tar.gz
docker compose up -d --no-build --pull never --wait
```

For a source build, run

```sh
docker compose up -d --build --wait
```

To deploy with **Dockge** (or pull prebuilt CPU images from GHCR without building locally), paste [compose.dockge.yaml](compose.dockge.yaml) into Dockge's **+ Compose** editor.

Open [Karasu](http://127.0.0.1:8767/) and click **打开示例原稿**. The six-line sample works without SSH, a model, an API key or Anki. If another app already uses this port, set `export KARASU_PORT=8768` before running Compose and use the same port in your browser.

Compose starts three services. The `karasu` reader stores lessons, imports and converts videos, prepares sentence audio and serves the browser. `speech` transcribes audio with Whisper. `ocr` reads Japanese captions with RapidOCR. The two local recognition services work offline on CPU, each with a private socket, no network and no lesson mount. Keep `compose.inference.yaml` alongside your main Compose file.

Choose **只识别语音** for speech alone, **只识别画面中的日文** for OCR alone or **语音＋日文画面校对** to combine them. [Choose a device or external service for either task](docs/recognition.md#independent-services) without changing your tutor model. GPU use is opt-in. Yomitan, its dictionaries and Anki run on your desktop.

## Troubleshoot an import

Click **查看日志** next to a failed lesson or open [设置 → 调试日志](http://127.0.0.1:8767/settings#logs). Check the error code, duration, HTTP status or downloader exit code. Copying the filtered events omits URLs, filenames, lesson IDs, keys and study text.

If YouTube needs an HTTP proxy, set `KARASU_YOUTUBE_PROXY` to a proxy reachable **from the container**. A proxy listening only on the Linux host's loopback works with [desktop Compose](docs/anki.md#linux-desktop-container). If YouTube asks to sign in (`youtube.challenge`), upload a Netscape `cookies.txt` under **设置 → 模型与密钥 → YouTube 下载凭证** (or mount one via `KARASU_YOUTUBE_COOKIES_FILE`); Karasu strips all non-YouTube/Google domains before saving it privately in your data volume. See [download configuration](docs/self-hosting.md#download-diagnostics). The default is a direct connection.

## Drop files into the inbox

Open [课程库 → 收件箱](http://127.0.0.1:8767/#inbox). Karasu watches a dedicated folder while the server runs, including when the browser is closed. Drop in a video, a standalone SRT/VTT, or a pair such as `散歩.mp4` and `散歩.srt`. Keep partial downloads under a `.part` name until complete.

The base configuration stores the inbox and processed lessons under `/data/private` in its named volume. To work directly with host folders, use [the folders override](docs/self-hosting.md#watched-folders). In that override, set `KARASU_DATA`, `KARASU_INBOX` and `KARASU_PROCESSED` to three private directories. Originals move into the library after import. Invalid files remain in the inbox. Open the [library](http://127.0.0.1:8767/#library) to search, download originals, rename, trash, restore or permanently delete lessons.

## Tune recognition and queue size

[设置 → 字幕识别](http://127.0.0.1:8767/settings#recognition) lets you choose a local speech model and language, adjust detection and decide whether to reuse each video's caption areas. Additional local models, the optional Faster Whisper CPU and NVIDIA builds, and all resource limits are covered in [Recognition and capacity](docs/recognition.md).

One worker processes videos by default and up to 12 more can wait. You can cancel a job in the library. Interrupted jobs resume from their original inputs on restart. If the external destination changes, they wait for a manual retry. Start with the defaults and measure a representative lesson before raising parallelism. Keep one reader per library.

## Study a sentence

1. Click **导入** and choose a file, a link or an SRT/VTT transcript. Use material you have permission to save. A video with audio is required for clips.
2. Click a line or timestamp to play from there. Press **R** to hear that line and **L** to loop it. Use the bookmark on the right to keep a sentence for review.
3. Automatic import prefers supplied or embedded Japanese subtitles. If a usable track is missing, Karasu transcribes speech and looks for recurring on-screen captions. To recover lines in an existing video, choose **··· → 语音＋日文画面校对**. To proofread an existing transcript with any configured local or cloud model, choose **··· → AI 校对当前字幕** — validated fixes save automatically as a new `AI 校对` version while preserving the original track, timestamps, stars and manually checked rows. Switch versions above the transcript to compare results. If the timing or text needs work, open **校对**. The **···** menu also holds subtitle import, export and OCR cropping.
4. Select Japanese text across up to eight consecutive lines, or pick a single line. Press **A** to ask for an explanation. Press **Enter** to follow up. **Shift + Enter** inserts a line break. Use the history button to resume a discussion.
5. Hold your Yomitan scan key to look up a word. The **MP3** button saves the original audio. For automatic sentence audio on new notes, use [desktop mode](docs/anki.md).

The interface is in Simplified Chinese. [Settings](http://127.0.0.1:8767/settings) separates reader preferences, recognition, explanations, model credentials, Anki, diagnostics, privacy and help. Explanations default to Simplified Chinese and support 13 languages. Visiting settings from a lesson pauses playback. Returning restores the selection and conversation without submitting a new prompt.

## Choose a deployment

| Mode | Media processing | AI | Anki |
| --- | --- | --- | --- |
| `compose.yaml` | Separate Docker services | Configured endpoint reachable from the container | Browser lookup and MP3 downloads |
| `compose.desktop.yaml` on Linux | Separate Docker services | Can use host loopback | Desktop bridge and manual actions |
| HTTPS proxy override | Separate Docker services | Configured endpoint | Desktop APIs disabled |

Run one instance per private library. The default host port is loopback-only. Anyone who can access an unlocked instance can read and change its library and use its configured models. This is a personal service with a single trust boundary. For remote access, configure the [authenticated HTTPS override](docs/self-hosting.md#private-https-access) before allowing traffic.

## Keep your data private

- The default Docker setup stores the library, model settings and credentials in a named volume. `docker compose down` keeps this data. Volume removal destroys it.
- Tutor keys are stored in private plaintext files. The browser receives credential status after saving. Keep the data directory, backups and access credentials out of source archives.
- Reading preferences and up to 20 discussions live in browser storage for this origin. Clear conversations under **设置 → 数据与隐私**. A different host, port or browser has separate storage.
- Tutor requests include the selected text, its sentence, optional neighbors, relevant linguistic hints and a limited conversation history. Manual **AI 校对当前字幕** requests send subtitle chunks, adjacent context lines and, when available, overlapping on-screen OCR reference text (`screens.json`) to the selected model profile. Neither receives lesson video, audio or your Anki collection. Testing a model sends a short greeting.
- Explicitly configuring `KARASU_SPEECH_URL` or `KARASU_OCR_URL` allows audio chunks or frames to go to the corresponding endpoint, including during automatic inbox imports. Keep recognition keys and addresses in private operator configuration.
- Link imports contact the source site. Media processing and folder mounts are described in [Self-hosting](docs/self-hosting.md). OCR timing and text can be wrong. Check the original frame before relying on a caption.

## Share a clean copy

`python3 scripts/package.py` writes `dist/Karasu-source.zip` and `dist/Karasu-Bridge.ankiaddon` using an explicit file list. Inspect your changes and the archive contents before sharing. Build fresh images from the extracted source with `docker compose build`. Its Docker context is allowlisted separately. With a Docker engine supporting platform-specific export, run `python3 scripts/package.py --bundle ../Karasu` from that clean copy to create a new distribution directory with the three CPU images, source, companion, Compose files, guide and checksums. See the [release checklist](docs/development.md#release-checklist). Never distribute a data volume, an active browser profile or a private model configuration with the application.

## License

Karasu is released under the [MIT License](LICENSE). See [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md) for licenses of bundled runtimes and models, and [SECURITY.md](SECURITY.md) for deployment security guidance.
