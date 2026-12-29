package export

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/sondt99/gosint/internal/model"
	"github.com/sondt99/gosint/internal/reqbody"
)

// The two caps a posted report passes. They are separate because they bound
// different things: how much is read off the wire, and how much that may
// inflate to once gunzipped. One number used to serve as both, which made
// the inflated cap the dangerous one. Gzipped JSON runs well past ten to one
// on a report, so 64 MB on the wire meant hundreds of megabytes inflated,
// and decoding that into Go structs costs several times again.
//
// A report built at every ceiling the hosted preset allows, with long
// strings in every field, measures 3.01 MB of JSON. A local scan has no such
// ceilings, which is why the local server is given the generous pair and the
// hosted function a tight one.
const (
	// maxRenderWire bounds the request body as it arrives.
	maxRenderWire = 64 << 20
	// maxRenderBody bounds what that may inflate to.
	maxRenderBody = 64 << 20
	// hostedRenderWire and hostedRenderBody are the pair for a function
	// with 512 MB to its name, sized against the 3.01 MB measurement
	// above: eight times it on the wire, sixteen times inflated.
	hostedRenderWire = 24 << 20
	hostedRenderBody = 48 << 20
)

// ServeRendered renders a report the caller already holds.
//
// The web front end keeps the report in the page and posts it here to get a
// Markdown or CSV file back. That keeps one renderer for every surface: the
// CLI, the local server and a hosted function all run this same code, so a
// file downloaded from the page can never disagree with one the CLI wrote.
// The handler is stateless, which is also what lets it run as a serverless
// function with no memory of the scan that produced the report.
func ServeRendered(w http.ResponseWriter, r *http.Request) {
	serveRendered(w, r, maxRenderWire, maxRenderBody)
}

// ServeRenderedHosted is ServeRendered with the caps a serverless function
// can afford. Separate entry point rather than a flag on the handler,
// because the mux wants an http.HandlerFunc either way.
func ServeRenderedHosted(w http.ResponseWriter, r *http.Request) {
	serveRendered(w, r, hostedRenderWire, hostedRenderBody)
}

func serveRendered(w http.ResponseWriter, r *http.Request, wire, inflated int64) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")

	if r.Method != http.MethodPost {
		renderFail(w, http.StatusMethodNotAllowed, "post a report to render it")
		return
	}
	// The page gzips the report it posts, so what arrives and what it
	// becomes are bounded apart.
	posted, err := reqbody.Open(w, r, wire, inflated)
	if err != nil {
		renderFail(w, http.StatusBadRequest, "the posted report could not be read: "+err.Error())
		return
	}
	defer posted.Close()
	var report model.Report
	if err := json.NewDecoder(posted).Decode(&report); err != nil {
		code := http.StatusBadRequest
		if reqbody.TooLarge(err) {
			code = http.StatusRequestEntityTooLarge
		}
		renderFail(w, code, "the posted report could not be read: "+err.Error())
		return
	}
	// The page may be holding a report from before a deploy, or one a user
	// loaded from an old file.
	report.Upgrade()

	// The target ends up inside a response header, and it arrives from the
	// client, so it is reduced to the characters a GitHub login can contain.
	name := "gosint-" + fileSafe(report.Target)

	switch strings.ToLower(r.URL.Query().Get("format")) {
	case "csv":
		section := CSVSection(r.URL.Query().Get("section"))
		if !KnownSection(section) {
			renderFail(w, http.StatusBadRequest, "unknown table: "+string(section))
			return
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`-`+string(section)+`.csv"`)
		_ = CSV(w, &report, section)
	case "md", "markdown", "":
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`.md"`)
		_ = Markdown(w, &report)
	default:
		renderFail(w, http.StatusBadRequest, "format must be md or csv")
	}
}

// KnownSection reports whether s names a table CSV can write. A caller that
// takes the name from a request checks it here first: the name goes into a
// file name, and CSV on an unknown name writes nothing.
func KnownSection(s CSVSection) bool {
	for _, known := range Sections() {
		if known == s {
			return true
		}
	}
	return false
}

// FileSafe is fileSafe for callers outside this package. A value that ends
// up in a response header, and that arrived from a client, is reduced to the
// characters a GitHub login can contain.
func FileSafe(s string) string { return fileSafe(s) }

func fileSafe(s string) string {
	var b strings.Builder
	for _, c := range s {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' {
			b.WriteRune(c)
		}
		if b.Len() >= 39 {
			break
		}
	}
	if b.Len() == 0 {
		return "report"
	}
	return b.String()
}

func renderFail(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
