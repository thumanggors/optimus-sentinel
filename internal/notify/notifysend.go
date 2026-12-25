package notify

import "strings"

// Many notification daemons read markup in the body, and notify-send itself
// expands backslash escapes there. The title is always plain text.
var bodyEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `\`, `\\`)

// notifySendArgs has no build tag, so that its test runs on every system.
func notifySendArgs(m Message) []string {
	urgency := "normal"
	if m.Critical {
		urgency = "critical"
	}
	return []string{"--app-name=Optimus Sentinel", "--urgency=" + urgency, "--", clean(m.Title), bodyEscaper.Replace(clean(m.Body))}
}
