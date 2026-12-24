package api

import (
	"bytes"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"

	"optimus-sentinel/web"
)

const contentSecurityPolicy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; " +
	"font-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"

// Replaced in tests.
var dashboard fs.FS = web.Files

// The mime package is not used: on Windows it reads the types from the registry,
// where other programs change them.
var contentTypes = map[string]string{
	".css":   "text/css; charset=utf-8",
	".js":    "text/javascript; charset=utf-8",
	".png":   "image/png",
	".svg":   "image/svg+xml",
	".woff2": "font/woff2",
}

// static serves the dashboard, which holds no data and needs no credentials.
func static(w http.ResponseWriter, r *http.Request) {
	name, isAsset := strings.CutPrefix(r.URL.Path, "/assets/")
	read := r.Method == http.MethodGet || r.Method == http.MethodHead
	switch {
	case read && r.URL.Path == "/":
		index, err := fs.ReadFile(dashboard, "dist/index.html")
		if err != nil {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusServiceUnavailable)
			w.Write([]byte("Dashboard belum disertakan dalam build ini.\n"))
			return
		}
		serveFile(w, r, "text/html; charset=utf-8", index)
	case read && isAsset:
		// A name with ".." is not valid in an fs.FS.
		data, err := fs.ReadFile(dashboard, "dist/assets/"+name)
		if err != nil {
			fail(w, http.StatusNotFound, unknownAddress)
			return
		}
		contentType, ok := contentTypes[path.Ext(name)]
		if !ok {
			contentType = "application/octet-stream"
		}
		// The build puts a hash of the content into the name.
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
		serveFile(w, r, contentType, data)
	default:
		fail(w, http.StatusNotFound, unknownAddress)
	}
}

func serveFile(w http.ResponseWriter, r *http.Request, contentType string, data []byte) {
	w.Header().Set("Content-Type", contentType)
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}
