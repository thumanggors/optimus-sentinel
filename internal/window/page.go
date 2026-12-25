package window

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"html"
	"net/url"
	"strings"
	"time"

	"optimus-sentinel/internal/client"
)

// The pages of the program itself, for when there is no dashboard to show. The
// colours and fonts are those of web/src/theme.css.
const (
	pageStyle = `
:root { color-scheme: dark; }
* { box-sizing: border-box; }
body { margin: 0; min-height: 100vh; display: grid; place-content: center; padding: 1.5rem;
  background: #0f172a; color: #f8fafc; overflow-wrap: anywhere;
  font: 400 0.9375rem/1.45 "Segoe UI Variable Text", "Segoe UI", system-ui, sans-serif; }
main { max-width: 34rem; display: grid; gap: 1rem; justify-items: start; }
svg { width: 2.5rem; height: 2.5rem; fill: none; stroke: #06b6d4; stroke-width: 1.75; }
h1 { margin: 0; font: 600 1.75rem/1.2 Bahnschrift, "DIN Alternate", "Segoe UI", system-ui, sans-serif; }
p { margin: 0; }
.dim { color: #94a3b8; }
code { display: block; margin-top: 0.5rem; padding: 0.5rem 0.75rem; background: #131b2e;
  border: 1px solid #334155; border-radius: 4px; color: #f8fafc; font: 0.875rem/1.45 Consolas, monospace; }
button { min-height: 2.75rem; padding: 0.5rem 1rem; background: #1e293b; color: #f8fafc; border: 1px solid #64748b;
  border-radius: 4px; font: 600 0.9375rem/1.2 "Segoe UI Variable Text", "Segoe UI", system-ui, sans-serif; cursor: pointer; }
button:hover { border-color: #06b6d4; }
button:focus-visible { outline: 2px solid #06b6d4; outline-offset: 2px; }
button[aria-disabled="true"] { color: #94a3b8; cursor: default; }
`
	// Not disabled while it works, which would take the focus away.
	pageScript = `
const button = document.querySelector("button");
button.focus();
button.addEventListener("click", () => {
  if (button.getAttribute("aria-disabled") === "true") return;
  button.setAttribute("aria-disabled", "true");
  document.querySelector("[role=status]").textContent = "Menghubungi service.";
  window.chrome.webview.postMessage("retry");
});
`
	shield = `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 2 21 5v7c0 5-4 8.5-9 10-5-1.5-9-5-9-10V5ZM12 7v5l3.5 2"/></svg>`
)

type page struct {
	title, text, command string // command is one that the user can run, or empty
	status               string
	retry                bool
}

var connecting = page{title: "Optimus Sentinel", status: "Menghubungi service pemantau."}

// errStopped means that the process that draws the page has ended.
var errStopped = errors.New("halaman berhenti bekerja")

const queryService = "sc.exe query OptimusSentinel"

func failurePage(err error) page {
	p := page{title: "Service pemantau tidak menjawab", retry: true, command: queryService,
		text: "Drive mungkin sedang tidak dipantau. Periksa apakah service berjalan dengan perintah ini:"}
	switch {
	case errors.Is(err, client.ErrNoToken):
		p = page{title: "Data tidak bisa dibuka", retry: true,
			text: "Akun ini tidak punya izin membuka data pemantauan."}
	case errors.Is(err, client.ErrImpostor):
		p.title = "Yang menjawab bukan service pemantau"
		p.text = "Program lain memakai port service, jadi dashboard tidak dibuka. Periksa service dengan perintah ini:"
	case errors.Is(err, errStopped):
		p = page{title: "Dashboard berhenti bekerja", retry: true, text: "Buka lagi dengan tombol di bawah."}
	case !errors.Is(err, client.ErrUnreachable):
		p.title = "Dashboard tidak bisa dibuka"
		p.text = "Sebabnya: " + err.Error() + ". Periksa service dengan perintah ini:"
	}
	return p
}

// failedAgain is what a page says after a retry that failed too.
func failedAgain(at time.Time) string {
	return "Masih gagal, dicoba pukul " + at.Format("15.04.05") + "."
}

func (p page) html() string {
	hash := func(s string) string {
		sum := sha256.Sum256([]byte(s))
		return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	}
	var b strings.Builder
	b.WriteString(`<!doctype html><html lang="id"><head><meta charset="utf-8">` +
		`<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src ` + hash(pageStyle) +
		`; script-src ` + hash(pageScript) + `; base-uri 'none'; form-action 'none'">` +
		`<meta name="viewport" content="width=device-width"><title>Optimus Sentinel</title><style>` + pageStyle +
		`</style></head><body><main>` + shield + `<h1>` + html.EscapeString(p.title) + `</h1>`)
	if p.text != "" {
		b.WriteString(`<div><p>` + html.EscapeString(p.text) + `</p>`)
		if p.command != "" {
			b.WriteString(`<code>` + html.EscapeString(p.command) + `</code>`)
		}
		b.WriteString(`</div>`)
	}
	b.WriteString(`<p class="dim" role="status">` + html.EscapeString(p.status) + `</p>`)
	if p.retry {
		b.WriteString(`<button type="button">Coba lagi</button><script>` + pageScript + `</script>`)
	}
	b.WriteString(`</main></body></html>`)
	return b.String()
}

// origin returns the scheme, host and port of address in the form that the browser
// uses, or "" if it is not a page of the API.
func origin(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.User != nil {
		return ""
	}
	return "http://" + strings.TrimSuffix(u.Host, ":80")
}

// codeIn returns the code in an address from client.DashboardURL.
func codeIn(address string) string {
	_, code, _ := strings.Cut(address, "#code=")
	return code
}

// sameAddress compares what was asked for with what the browser made of it.
func sameAddress(a, b string) bool {
	x, errX := url.Parse(a)
	y, errY := url.Parse(b)
	return errX == nil && errY == nil && origin(a) != "" && origin(a) == origin(b) &&
		x.Path == y.Path && x.RawQuery == y.RawQuery && x.Fragment == y.Fragment
}
