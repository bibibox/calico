// Package web is Calico's browser UI: plain HTML, CSS and JS with no build
// step, embedded into the binary.
package web

import "embed"

// rawFS holds the embedded web sources before virtual /app.js and /app.css
// assembly. Modular sources in web/js/*.js and web/css/*.css are concatenated
// deterministically in memory by FS (see bundle.go) with zero build toolchain.
//
//go:embed *.html *.css *.js *.svg *.png *.webmanifest vendor avatars css js
var rawFS embed.FS

// FS holds the files served at /, including the assembled /app.js and /app.css
// bundles built in memory from web/js/*.js and web/css/*.css.
var FS = newBundleFS(rawFS)
