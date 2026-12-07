// Package web is the page: plain HTML, CSS and JavaScript, built into the binary so it needs no other files.
package web

import "embed"

//go:embed index.html app.js app.css icon.svg start.js pages
var Files embed.FS
