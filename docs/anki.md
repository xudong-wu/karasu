# Yomitan and Anki

Keep your existing Yomitan dictionaries, templates and pronunciation sources. You can look up words in the Japanese transcript on any deployment. Automatic sentence audio additionally needs a video with audio and a desktop connection. For a browser connected to a remote server, download the sentence MP3 and attach it manually.

## Linux desktop container

Use this standalone Compose file on the same Linux machine as Anki. Desktop mode binds the reader to loopback, shares host networking and mounts a single private directory. It needs no collection mount, host PID namespace, Docker socket, SSH key or remote daemon.

Run these commands from the source directory with all three CPU images built or loaded and `compose.inference.yaml` beside `compose.desktop.yaml`. For a fresh installation, use

```sh
export KARASU_UID="$(id -u)"
export KARASU_GID="$(id -g)"
export KARASU_DESKTOP_DIR="$HOME/.local/share/karasu"
install -d -m 0700 "$KARASU_DESKTOP_DIR"
docker compose -f compose.desktop.yaml up -d --no-build --pull never --wait
```

Keep the same variables available for `docker compose -f compose.desktop.yaml down`. To build from source, use `--build` in place of `--no-build --pull never`. This file runs by itself. Do not run two services against one directory. Give this project a dedicated directory if you already have another installation. Desktop Compose uses the host user's UID. It has a different library from a default Docker named volume.

## Connect Anki

1. Ensure Yomitan can add a normal note through AnkiConnect and that you have a note type named `Lapis`.
2. In Anki's add-on manager, install `Karasu-Bridge.ankiaddon` from file. Alternatively, close Anki and run `python3 addon/install_bridge.py` from this project. The script expects the standard Linux Anki add-ons folder and checks for AnkiConnect. Both methods use `kotoba_bridge` to preserve compatibility with earlier installations. They leave AnkiConnect's code alone.
3. Restart Anki and open the intended profile. Check **设置 → Yomitan 与 Anki**. A green status means the companion is reporting its presence. AnkiConnect must also be available for note and media operations.
4. Set up your Yomitan term deck as below. In the reader, leave **自动附加整句原声** enabled in this browser. Adjust clip padding in **阅读与播放**.
5. Open a video lesson. Use **Shift** over a Japanese word in the transcript so the reader can associate Yomitan's selection with the active subtitle. Click Yomitan's **＋**. Open the note in Anki to check both audio fields.

If you have only the image, extract the optional desktop files into a new working directory with

```sh
cid="$(docker create karasu:0.6.0)"
docker cp "$cid:/opt/karasu/addon" ./addon
docker rm -v "$cid"
python3 addon/install_bridge.py
```

The installer copies only the companion add-on files. A nonstandard Anki directory can be supplied to the installer function `install(base)`, where `base` is the add-ons directory. The standard command is intended for Linux.

## Yomitan term notes

| Field or setting | What to use |
| --- | --- |
| Note type and tag | `Lapis` and the exact tag `yomitan` |
| `Expression` and `ExpressionReading` | Your usual expression and reading |
| `ExpressionAudio` | Your usual Yomitan pronunciation |
| `Sentence` | Yomitan's sentence marker, for example `{sentence}` |
| `SentenceFurigana` | Optional existing furigana template |
| `SentenceAudio` | Leave empty for the reader's original recording |

For lines split across timestamps, generate **整句精读** in the subtitle version menu. On a grouped track, a unique matching fragment can be expanded to the whole sentence while retaining existing ruby and emphasis. The normal track uses its selected subtitle interval. The word pronunciation stays separate.

## How matching works

The reader records a short-lived selection when the Shift scan and Japanese text selection agree. Yomitan adds the note in its usual way. The companion observes eligible insertions through Anki hooks and records the new note ID in a private local SQLite inbox. An authenticated notification wakes Karasu. It can also recover a pending event from the inbox after a restart.

Karasu checks the active profile, selected word, captured sentence and audio destination before writing. A lookup stays active for up to two minutes, with a short 12-second grace period after dismissal. A lookup alone does not create a note. Ambiguous matches or occupied audio fields are skipped. Retry handling checks the note again so a lost response does not append the same audio twice.

Automatic attachment uses AnkiConnect's session-aware `/api/v1` methods. The manual workflow uses the action API. If automatic attachment fails, check that your installation supports the session methods and the bridge is active. **手动制卡** can attach to a recent note or create a Basic sentence card. It asks before appending to an occupied field.

## Ports and credentials

By default the reader listens on `127.0.0.1:8767` and AnkiConnect on `127.0.0.1:8765`. The desktop bridge and the reader must agree on the private directory and reader port. With a custom directory or port, provide `KARASU_DATA` and `KARASU_PORT` to the Anki process as well. For a desktop container, the add-on uses the host path bound to `/data`.

If AnkiConnect requires a key, place it in `anki.key` in the private data directory as an owner-only regular file, mode 0600, and restart Karasu. Do not put this key in any model profile or share your data directory.
