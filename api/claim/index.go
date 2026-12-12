// Package handler is the Vercel Function entrypoint for /api/claim.
// Its tests are in hosted/entrypoints_test.go: a test file here would be
// globbed by the Vercel runtime as another function to build.
package handler

import (
	"net/http"

	"github.com/sondt99/gosint/hosted"
)

// Handler lets an account prove it holds a login, and act on that proof.
func Handler(w http.ResponseWriter, r *http.Request) { hosted.Claim(w, r) }
