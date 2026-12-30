// Package worker holds the optional video job. No Python web server, external
// listener or remote installation is needed. Only fixed source names are sent.
package worker

import _ "embed"

//go:embed bootstrap.py
var Bootstrap string

//go:embed job.py
var Job string

//go:embed worker.py
var Media string

//go:embed captions.py
var Captions string

//go:embed speech.py
var Speech string

//go:embed fusion.py
var Fusion string

//go:embed inference.py
var Inference string
