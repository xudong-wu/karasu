# Security Policy

## Trust Boundary

Karasu is a **single-user personal study service**:

- By default it binds to `127.0.0.1` only. Anyone who can reach an unlocked instance can read and modify its library and invoke configured AI models.
- Never expose Karasu directly to the public internet without the authenticated HTTPS reverse-proxy configuration (`compose.https.yaml`, `KARASU_ORIGIN`, and `KARASU_PASSWORD_FILE`).
- Local `speech` and `ocr` inference containers run with `network_mode: none`, read-only root filesystems, dropped capabilities, and no mount of the lesson library.
- API keys stored in `tutor.json` or `<provider>.key` are plaintext files with mode `0600` in the private data directory. Keep data volumes, backups, and credentials out of source control and shared archives.

## Reporting a Vulnerability

Please **do not** open a public issue for security vulnerabilities. Report them privately to the repository maintainers via GitHub Security Advisories (or private maintainer contact) with:

- Affected version (`karasu -version`) and deployment mode (`compose.yaml`, `compose.desktop.yaml`, or `compose.https.yaml`)
- Minimal reproduction steps and expected vs. actual behavior
- Any suggested fix or mitigation
