// Package web contains only public assets. Embed the explicit list to exclude
// local files, experiments, browser traces and editor backup files.
package web

import "embed"

//go:embed static/index.html static/style.css static/app.js static/tutor.css static/tutor.js static/mark.svg static/sample.srt
//go:embed static/shared.js static/settings.html static/settings.js static/settings.css static/logs.js static/recognition.js
//go:embed static/library.js static/library.css
var Assets embed.FS
