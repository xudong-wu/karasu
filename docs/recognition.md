# Recognition and capacity

The default Docker Compose stack starts the reader, a speech recognizer and Japanese OCR. Both recognition services use CPU by default. Local transcription does not need an explanation model or API key. The model in **设置 → 模型与密钥** answers study questions. Select the speech model separately in [设置 → 字幕识别](http://127.0.0.1:8767/settings#recognition).

## Independent services

Choose a route separately for speech and OCR. A nonempty URL takes precedence over a local device setting for that task. Its local service is excluded from normal Compose startup and builds. GPU detection never selects a network destination. A failed endpoint cannot switch to another provider or borrow the tutor’s credentials.

| Desired result | Speech | OCR |
| --- | --- | --- |
| Offline on any supported CPU host | Leave unset | Leave unset |
| Only OCR on the GPU | Leave unset | `KARASU_OCR_DEVICE=cuda` |
| Only speech on the GPU | `KARASU_SPEECH_DEVICE=cuda`, mount a CTranslate2 model | Leave unset |
| Offload speech only | `KARASU_SPEECH_URL` and `KARASU_SPEECH_MODEL` | Leave unset |
| Offload OCR only | Leave unset | `KARASU_OCR_URL` and `KARASU_OCR_MODEL` |
| Offload both | Configure speech URL, model and its own key if needed | Configure OCR URL, model and its own key if needed |

Put the chosen variables in a private `.env` next to the main Compose file. Keep `compose.inference.yaml` there too. Use a recent Docker Compose with support for `extends`, nested interpolation and optional dependencies. Run `docker compose config --services` to see active services without printing their environment. `docker compose ps` shows their health. Only the reader accepts requests from your browser.

Before changing which services run, let any imports finish and use `docker compose down` with the existing configuration so old local models release their resources. Keep the project name, storage, port and any overrides. Never add `--volumes` when you want to retain lessons. After editing `.env`, use `docker compose up -d --no-build --pull never --wait` with preloaded images. For an optional GPU or Faster Whisper build, use the extracted source and `--build`. Run the same `-f` options on both commands if using overrides. A queued video whose external inference destination changed will wait for manual retry.

## External model APIs

Both routes are optional. The following example sends only speech to a compatible transcription server. Replace the reserved example hostname and model name. Supply a key only if your endpoint requires it.

```dotenv
KARASU_SPEECH_URL=https://speech.example.invalid/v1
KARASU_SPEECH_MODEL=my-timestamped-model
KARASU_SPEECH_MAX_REQUESTS=32
```

For a vision endpoint, configure its own variables. Either example works alone.

```dotenv
KARASU_OCR_URL=https://vision.example.invalid/v1
KARASU_OCR_MODEL=my-vision-model
KARASU_OCR_MAX_REQUESTS=120
```

- **Speech** uses the [timestamped transcription API format](https://developers.openai.com/api/docs/guides/speech-to-text/). The reader posts a mono 16 kHz WAV as `audio.wav` to `/v1/audio/transcriptions`, requesting `verbose_json`, word and segment timestamps, and the selected language unless set to `auto`. Return a `words` array with `word`, `start` and `end` or a `segments` array with `text`, `start` and `end` in seconds relative to the chunk. Untimed text alone cannot support sentence replay. External chunks are capped at 600 seconds plus short overlaps. Local beam and voice threshold controls and the second gap pass do not apply.
- **OCR** uses the [multimodal chat format](https://developers.openai.com/api/docs/guides/images-vision/) at `/v1/chat/completions`. Each request carries a PNG data URL. Region discovery can send a full downscaled frame, including visible surroundings. Recognition sends cropped subtitle images. The model must return a JSON string in `choices[0].message.content` with e.g. `{"lines":[{"text":"今日は晴れです。","score":0.98,"box":[0.1,0.76,0.9,0.84]}]}`. Scores are in [0,1]. For region discovery the box is left, top, right and bottom as fractions of the frame. Missing boxes cannot establish a region. Empty images return `{"lines":[]}`. The local text screening pass is skipped. A vision model’s confidence is an estimate.
- Use the root origin, a base path ending in `/v1` or the complete endpoint. An origin alone gets the default `/v1` prefix. Other base paths keep their prefix. The adapter appends the task path when needed. It does not follow redirects. Avoid URL credentials, query strings and fragments. Leave the corresponding `_PROVIDER` empty for automatic selection or use `openai` for the compatible protocol. Clear local-only provider overrides before switching.
- Use HTTPS. HTTP on loopback is allowed. For an isolated test network, `KARASU_SPEECH_ALLOW_HTTP=1` or `KARASU_OCR_ALLOW_HTTP=1` permits cleartext HTTP for that task. This exposes the media and any key to that network. With standard Compose, reader loopback belongs to the reader container. The desktop configuration can reach services on the Linux host’s loopback.
- **Costs and privacy** apply to automatic inbox imports too. Use `只识别语音` to keep frames away from the OCR provider or `只识别画面中的日文` to skip transcription. `只使用字幕文件或字幕轨` bypasses both. The reader still prepares playback audio for video lessons. No API call is made just to view settings. Treat external endpoints as trusted processors. A request limit counts calls for one task in one processing attempt. Retrying or restarting can repeat requests. After a provider error or cap, Karasu keeps usable completed sections and can finish the other task. Inspect **设置 → 调试日志** before retrying.

### Credentials

A service requiring Bearer authentication accepts `KARASU_SPEECH_API_KEY` or `KARASU_OCR_API_KEY` in the reader environment. Environment values are visible to users with Docker access. Keep them out of shared Compose files, shell history and screenshots. A mounted key file avoids embedding the key in the container environment. Use one source per task. The example below is a private override, with `SPEECH_KEY_PATH` set to a host file readable by the reader UID.

```yaml
services:
  karasu:
    environment:
      KARASU_SPEECH_API_KEY_FILE: /run/secrets/speech_key
    secrets: [speech_key]
secrets:
  speech_key:
    file: "${SPEECH_KEY_PATH:?Select a private key file}"
```

Use `KARASU_OCR_API_KEY_FILE` with a separate secret for OCR. The `_FILE` value is an absolute path inside the reader. Use a regular file of at most 4096 bytes. Recreate the reader after rotation. The UI displays the route type and limits. The URL, keys, key paths and external model ID stay out of the browser and lesson files.

## Recover a missing line

1. Open a video with sound and choose **··· → 只识别语音** to transcribe speech alone, or **··· → 语音＋日文画面校对** to include Japanese captions. This creates a new version. Switch back to an earlier version for its edits and bookmarks.
2. Compare **语音识别** with **语音＋画面**, when available. A dotted timestamp marks an unchecked line from the second speech pass. Click to listen and press **E** to verify its timing and text. Silence, music and indistinct conversations can leave gaps. A longer transcript is not proof of better accuracy.
3. If visible Japanese captions are missed, pause on a complete caption and choose **··· → 框选画面字幕，重新识别**. A manual crop applies to that OCR pass. Previously saved tracks keep their proof areas.
4. For especially quiet speech, try a lower voice threshold. For frequent false positives, raise it. Adjust one setting at a time and compare the same section. Save the new settings before submitting another job.

## What automatic import does

A supplied subtitle file or a usable embedded track in the chosen language has priority. For a link, importer-provided subtitles can also be used. Sparse automatic captions trigger speech recognition. Choose a speech pass explicitly if the supplied text itself has omissions. **只使用字幕文件或字幕轨** bypasses recognition.

In Japanese mode the reader searches across the introduction, body, ending and speech cues for recurring regions with changing text. It reads the selected strips together in one video decode. The comparison requires agreement in time, wording and confidence. Unmatched speech stays available. An additional on-screen line in a speech gap needs strong evidence, such as neighboring matching captions or several distinct changes at the same position. Machine results always need human review.

The local speech detector can adjust for background sound and volume separately in each chunk. With **复查长时间的语音空白** enabled, a nonempty speech transcript gets at most one additional pass over uncovered intervals at least as long as **空白时长**. This restarts voice detection in each interval and accepts only higher-confidence results. It cannot overwrite an existing speech cue. The longest remaining gap above that duration is reported.

## Reader preferences

Changes apply to new jobs, including manual retries. Jobs already submitted keep a snapshot of recognition settings through a restart. **恢复默认** loads the deployment defaults into the form. Click **保存设置** to make them active. Data is stored in the private volume in `recognition.json`. Refresh a stale tab before saving.

| Setting | Default | When to change it |
| --- | --- | --- |
| Audio language | Japanese (`ja`) | Choose the known language for best control. Auto-detection skips language-specific downloads, embedded-language selection and automatic Japanese OCR. Supplied files and explicit Japanese OCR still work. |
| Voice threshold | Automatic around 0.40 | Range 0.10–0.90. Fixed mode uses the selected value without automatic gain or threshold adjustments. |
| Beam width | 4 | Range 1–8. More candidates use extra processing time. |
| Chunk duration | 900 seconds | Range 30–1800. Shorter chunks use less working memory and may split more sentences. |
| Reuse recognized areas | On | Reuses only this video's detected areas with matching sample and region settings. Turn off to force a fresh search. |
| Recheck long gaps | On, 60 seconds | Range 10–600. Disable the second pass to save time. Gap warnings still work. |
| Fast text screening | On | Skips some full OCR work in speech gaps. Disable it if small on-screen captions are missing there. |
| Frame sampling | 5 fps | Range 1–12. Higher rates help with short captions and cost more CPU. |
| Distinct samples and regions | 3 and 3 | Require 2–8 changing samples per area. Track up to 1–4 areas. A static logo alone is insufficient. |
| Fallback vertical area | 71–98% | Measured down from the top of the frame. The lower boundary must be at least five percentage points below the upper one. |
| OCR confidence, text similarity, time tolerance | 0.88, 0.72, 1.05 s | Ranges 0.60–1, 0.50–1 and 0.10–3 s. Lower scores or a wider window can match unrelated text. Additional guards apply to recovered lines. |

The supported speech-language settings are `ja`, `auto`, `en`, `zh`, `ko`, `de`, `fr`, `es`, `it`, `pt`, `ru`, `vi`, `id` and `th`. Pick a multilingual model when needed. The reader, linguistic hints, line grouping and image recognition specialize in Japanese.

## Capacity

Set variables in the shell or in a private Compose `.env` file and recreate the affected services with your usual project name, files and mounts. Values outside the supported range fail startup. Resource limits are visible in **字幕识别 → 处理资源**. The browser cannot change them.

| Variable | Default | Range or values | Meaning |
| --- | ---: | --- | --- |
| `KARASU_WORKERS` | 1 | 1–16 | Concurrent video jobs, including downloads |
| `KARASU_QUEUE_SIZE` | 12 | 1–10000 | Extra jobs admitted beyond the worker count, including delayed retries |
| `KARASU_UPLOADS` | 2 | 1–16 | Simultaneous browser import requests |
| `KARASU_THREADS` | 6 | 1–64 | Video decoding thread target and default for both local services |
| `KARASU_RETRIES` | 2 | 0–6 | Extra attempts after eligible transient errors |
| `KARASU_RETRY_SECONDS` | 10 | 1–3600 | Initial delay. Subsequent delays double up to one hour. |
| `KARASU_MAX_VIDEO_MIB` | 4096 | 1–32768 | Size limit for each input and converted video, in MiB |
| `KARASU_MAX_VIDEO_MINUTES` | 240 | 1–720 | Maximum source duration |
| `KARASU_TRANSFER_MINUTES` | 120 | 1–1440 | Deadline for a browser upload or main video download |
| `KARASU_TIMEOUT_MINUTES` | 240 | 1–1440 | Total processing time per attempt, including link download |
| `KARASU_SPEECH_DEVICE`, `KARASU_OCR_DEVICE` | `cpu` | `cpu` or `cuda` | Separate local devices. Legacy `KARASU_DEVICE` sets only the speech default. |
| `KARASU_SPEECH_GPU_ID`, `KARASU_OCR_GPU_ID` | `0` | One NVIDIA device per service | Docker exposes that device to its service, which uses internal index 0. |
| `KARASU_SPEECH_THREADS`, `KARASU_OCR_THREADS` | `KARASU_THREADS` | 1–64 | Threads per local inference slot |
| `KARASU_SPEECH_CONCURRENCY`, `KARASU_OCR_CONCURRENCY` | 1 each | 1–16 | Concurrent calls per local service. Each extra slot can load another copy of a model. |
| `KARASU_SPEECH_PROVIDER` | `whisper-cpp` on CPU, `faster-whisper` on CUDA | Local decoder or `openai` with a URL | Selects the speech image and supported model format |
| `KARASU_OCR_PROVIDER` | `rapidocr` locally | `rapidocr` or `openai` with a URL | Local OCR or compatible vision adapter |
| `KARASU_SPEECH_COMPUTE_TYPE` | `int8` on CPU, `float16` on CUDA | Supported CTranslate2 precision | Faster Whisper only. Leave unset for whisper.cpp. |
| `KARASU_SPEECH_MODEL` | `builtin` on whisper.cpp | Mounted name or external model ID | Required for Faster Whisper and external speech |
| `KARASU_OCR_MODEL` | Empty | External vision model ID | Required with an OCR URL. Local Japanese models are bundled. |
| `KARASU_SPEECH_TIMEOUT_SECONDS`, `KARASU_OCR_TIMEOUT_SECONDS` | 1800, 90 | 1–86400 | Deadline per request, including waiting for a local slot |
| `KARASU_SPEECH_MAX_REQUESTS`, `KARASU_OCR_MAX_REQUESTS` | 64, 256 | 1–10000, 1–100000 | Independent external request limits per attempt |
| `KARASU_SPEECH_LANGUAGE` | `ja` | Codes above | Initial audio language |

Example for a host with enough memory for two simultaneous jobs and a preloaded image

```sh
export KARASU_WORKERS=2 KARASU_THREADS=4 KARASU_QUEUE_SIZE=8
docker compose up -d --no-build --pull never --wait
```

Start with one worker. Monitor `docker stats`, free space on all media mounts and processing time with your own materials. Each video job has a decoder and scratch files. The local services share their inference slots across jobs. Thread settings are targets. Use Docker CPU and memory limits for hard quotas. The queue counts jobs. Monitor disk space separately. Allow room for originals, browser conversions, extracted audio, previous versions and trash. Network handshakes and subtitle requests have shorter timeouts.

A full queue refuses new video work. Standalone subtitle imports can continue. Pending inbox files remain in place. Cancel waiting or running work from **课程库**. Saved originals and previous tracks remain available. A manual retry creates a new job. Temporary network and worker startup failures can retry with backoff. Invalid files, cancellation and overall deadline expiry require an explicit retry. Interrupting a job restarts that attempt from saved inputs on the next startup. It does not checkpoint neural network state.

## Optional local models

Use a dedicated read-only mount containing only trusted model files. Names must begin with an ASCII letter or digit and be at most 96 characters. Remaining characters may also include `_`, `-` or `.`. Paths, `..`, symlinks and the reserved name `builtin` are excluded. Scan occurs on startup. Restart after changing model files. Model weights and data belong outside the source tree.

### Standard CPU image

The bundled [whisper.cpp](https://github.com/ggml-org/whisper.cpp/blob/v1.9.6/README.md) engine uses Whisper large-v3-turbo Q5. Put extra compatible GGML files directly in the host folder, for example `small.bin`. The built-in weights remain available.

```sh
export KARASU_MODELS_DIR="$HOME/karasu-models"
docker compose -f compose.yaml -f compose.models.yaml up -d --no-build --pull never --wait
```

The host directory must already exist and be readable by the reader and the speech UID 10001. Only those two containers get the read-only mount. Select a detected model in settings. To make one the default, set `KARASU_SPEECH_MODEL=small.bin` before starting.

### Optional Faster Whisper CPU or NVIDIA speech

Use the extracted source and a complete local [Faster Whisper](https://github.com/SYSTRAN/faster-whisper) CTranslate2 model. Put its directory under the models mount, for example `$HOME/karasu-models/lesson-model/`. Include `model.bin`, `config.json`, `tokenizer.json`, `vocabulary.json` or `vocabulary.txt`, and the remaining original model files. Karasu checks layout on startup. The service loads the selected local weights and does not fetch model names supplied by the browser.

```sh
export KARASU_MODELS_DIR="$HOME/karasu-models"
export KARASU_SPEECH_PROVIDER=faster-whisper KARASU_SPEECH_MODEL=lesson-model
export KARASU_SPEECH_DEVICE=cuda KARASU_SPEECH_GPU_ID=0
docker compose -f compose.yaml -f compose.models.yaml up -d --build --wait
```

Set `KARASU_SPEECH_DEVICE=cpu` for CPU int8. Choose an appropriate compute type only when supported by your hardware. Existing `compose.faster.yaml` and `compose.cuda.yaml` speech overrides are retained for compatibility. Use either an override or the device settings above.

### Optional NVIDIA OCR

To run only OCR on GPU, start from the extracted source in a fresh shell with no speech overrides. The Japanese models are bundled.

```sh
export KARASU_OCR_DEVICE=cuda KARASU_OCR_GPU_ID=0
docker compose up -d --build --wait
```

To use both on GPU, set the OCR variables before running the speech command with the models override. They can share a GPU or use different IDs. The reader itself does not request a GPU. These CUDA builds target Linux AMD64 and require a host with [Compose GPU support](https://docs.docker.com/compose/how-tos/gpu-support/). The OCR image uses [ONNX Runtime’s CUDA provider](https://onnxruntime.ai/docs/execution-providers/CUDA-ExecutionProvider.html). The service verifies its selected provider before serving requests. GPU startup errors require correcting the configuration or deliberately selecting CPU. Start with one slot per service and measure VRAM before raising concurrency.
