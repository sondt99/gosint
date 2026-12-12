// Package handler is the Vercel Function entrypoint for /{login}.
// Its tests are in hosted/entrypoints_test.go: a test file here would be
// globbed by the Vercel runtime as another function to build.
//
// The page is served by a function rather than by the static rewrite it used
// to be, for one reason: the meta tags that make a link unfurl have to be in
// the HTML the server returns, because the crawlers that read them do not run
// JavaScript. The HTML itself is the built page, embedded by the web package.
package handler

import (
	"net/http"

	"github.com/sondt99/gosint/hosted"
	"github.com/sondt99/gosint/web"
)

// Handler serves the page at /{login}, with that account's tags in its head.
func Handler(w http.ResponseWriter, r *http.Request) { hosted.Page(w, r, web.IndexHTML()) }
