// Package web holds slurparr's templates and static files (htmx, the CSS and
// fonts), embedded into the binary.
package web

import "embed"

//go:embed templates static
var Files embed.FS
