// Package handler is the Vercel Function entrypoint for /api/og.
// Its tests are in hosted/entrypoints_test.go: a test file here would be
// globbed by the Vercel runtime as another function to build.
package handler

import (
	"net/http"

	"github.com/sondt99/gosint/hosted"
)

// Handler draws the picture a link to a stored scan unfurls into.
func Handler(w http.ResponseWriter, r *http.Request) { hosted.OGImage(w, r) }
