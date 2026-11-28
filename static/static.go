// Package static exposes the embedded browser assets for the route builder UI.
package static

import _ "embed"

//go:embed statusManager.js
var StatusManagerJS string

//go:embed build.html
var BuildHTML string

//go:embed build.js
var BuildJS string
