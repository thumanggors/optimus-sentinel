package notify

import (
	"slices"
	"testing"
)

func TestNotifySendArguments(t *testing.T) {
	for name, tc := range map[string]struct {
		m    Message
		want []string
	}{
		"warning":  {Message{Title: "T", Body: "B"}, []string{"--app-name=Optimus Sentinel", "--urgency=normal", "--", "T", "B"}},
		"critical": {Message{Title: "T", Body: "B", Critical: true}, []string{"--app-name=Optimus Sentinel", "--urgency=critical", "--", "T", "B"}},
		"looks like options": {Message{Title: "--icon=x", Body: "-t 0; $(id)"},
			[]string{"--app-name=Optimus Sentinel", "--urgency=normal", "--", "--icon=x", "-t 0; $(id)"}},
		// Only the body may hold markup and backslash escapes.
		"markup": {Message{Title: "A&B <i>", Body: `A&B <a href="x">y</a> &amp; C:\new`},
			[]string{"--app-name=Optimus Sentinel", "--urgency=normal", "--", "A&B <i>", `A&amp;B &lt;a href="x"&gt;y&lt;/a&gt; &amp;amp; C:\\new`}},
		"control characters": {Message{Title: "A\x00B\n", Body: "C\x1bD\r\nE\u202eF"},
			[]string{"--app-name=Optimus Sentinel", "--urgency=normal", "--", "A B", "C D  E F"}},
	} {
		if got := notifySendArgs(tc.m); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}
