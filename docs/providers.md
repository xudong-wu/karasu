# Models and privacy

## Connect an explanation model

Open **设置 → 模型与密钥 → 添加模型**. Pick an interface, give the profile a short display name, then enter the model and base address. Karasu appends the endpoint path shown below the field. Put a secret only in **API 密钥**. A name, model ID or URL is public to the reader.

The first saved profile becomes the default. Additional models are optional. **测试连接** sends one greeting to the selected model without including a lesson. It may consume a small amount of credit. Saving the form makes no provider request. To use a model on a new installation, supply an endpoint and any required credentials yourself.

| Interface | Base address or entry | Notes |
| --- | --- | --- |
| OpenAI 兼容 | `http://127.0.0.1:8080/v1` or your gateway's HTTPS base | Chat completions. Supply the exact ID served by the endpoint. |
| Ollama | `http://127.0.0.1:11434/api` | Enter an installed model tag. |
| DeepSeek | Fixed preset | Choose Flash or Pro and an available thinking setting. |
| OpenAI Responses | HTTPS base ending in `/v1` | Sends the Responses input format. |
| Anthropic Claude | HTTPS base ending in `/v1` | Sends Messages with a separate system prompt. |
| Google Gemini | HTTPS base ending in `/v1beta` | Enter the model ID without a `models/` prefix. |

These are the interfaces implemented by Karasu. Available model identifiers, options and billing depend on the endpoint. The built-in catalog lives in [providers.json](../internal/ai/providers.json). The normal Docker network isolates container loopback from host loopback. For a model running on the same Linux desktop, use [desktop Compose](anki.md#linux-desktop-container).

## Defaults and follow-ups

**设置 → AI 讲解** sets the default language, neighboring context, default model and optional comparison model for the service. A conversation can temporarily use another model or language. A changed selection starts a separate conversation or opens its saved one. **再讲** asks the comparison model for an independent explanation. The comparison receives the same source excerpt and context without previous answers.

Drag over the phrase you want, even across adjacent subtitle lines. Use **A** for an explanation. Karasu checks the selected offsets against the active transcript. It includes the surrounding sentence and, if enabled, the previous and next sentences. A local morphology helper can supply word-form hints. In a follow-up, the model receives the quote, the initial answer, a bounded number of recent exchanges and the new question. Stopped or failed replies do not become conversation history.

The browser keeps up to 20 discussions in its local storage, each with up to 24 completed turns. A transcript or model change may leave an earlier conversation available for reading only. Use **重新讲解** to start over. **设置 → 数据与隐私** clears conversations for this browser and origin. Clearing a browser cannot delete records held by a provider.

## AI subtitle proofreading

Open **··· → AI 校对当前字幕** in the reader to proofread the active transcript using any configured local or cloud model profile. By default, manually checked rows (`已校对`) are skipped. Karasu splits editable rows into bounded chunks with nearby context lines and, when `screens.json` exists for the lesson, overlapping raw OCR reference text so the model can resolve homophones and proper nouns. Only validated diff-only fixes are applied, saved automatically as a new `AI 校对` track while preserving the original track, timestamps, frames, bookmarks and checked flags. Cloud endpoints display the destination host before you start.

## Credentials

- Personal profiles live in `tutor.json` inside the private data directory. A key entered through the form is stored there in plaintext with mode 0600. Saving or editing a profile never sends the stored value back to the browser.
- An empty key field keeps an existing credential for the same provider and base address. Changing that destination requires a new key or explicit removal. Opening a stale editor in another tab cannot overwrite a newer revision.
- A fixed preset may use its own file. For example, put `deepseek.key` with only the key on one line inside the private data directory and set mode 0600. The corresponding checkbox appears when that file exists. Multiple profiles can use the same file. Deleting a profile leaves an independent file in place.
- Do not put secrets in model names, preset JSON, shell arguments, logs, screenshots, source code, Compose build arguments or images. Access to the web UI includes the ability to use saved models. Use only trusted operators and providers.
- Requests go from Karasu directly to the configured endpoint. Redirects are refused. HTTP is limited to loopback. An HTTPS endpoint should have a valid certificate.

## Adding a preset

Place an optional `providers.json` in the private directory, mode 0600. Restart Karasu after editing it. Use a new ID. A custom entry cannot replace a built-in or borrow another preset's key file. This example uses a placeholder domain.

```json
{
  "classroom": {
    "name": "Classroom gateway",
    "format": "chat",
    "base": "https://models.example.org/v1",
    "suffix": "/chat/completions",
    "auth": "bearer",
    "fixed": true,
    "keyRequired": true,
    "keyFile": "classroom.key",
    "params": {"max_tokens": 800},
    "models": {"reader": "Japanese tutor"},
    "defaultModel": "reader"
  }
}
```

The catalog supports `chat`, `responses`, `ollama`, `messages` and `generate`. Authentication can be `bearer`, `x-api-key`, `x-goog-api-key` or `none`. A file-backed custom preset must be fixed and use `<preset-id>.key`. The ID `anki` cannot name a model credential file. Omit `models` and `defaultModel` for a free-form model ID. Use `params` for shared request options, `local` for loopback or SSH overrides and `efforts` for named options. An entirely new message protocol needs an adapter and tests in `internal/ai`.

## Private inference

Use [Linux desktop mode](anki.md#linux-desktop-container) to reach an existing model service on the same computer, for example an Ollama endpoint at `http://127.0.0.1:11434/api`. With the default Docker network, loopback refers to the container. For a separate inference host use a trusted HTTPS endpoint and keep credentials in private settings. The packaged reader does not need your SSH configuration, Docker socket or home directory.
