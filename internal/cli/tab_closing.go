package cli

import (
	"strings"
	"time"

	"github.com/commonfabric/bay/internal/docket"
)

// closingOption is the tmux option that names the bay that Option-W is
// closing, as dock/bay.
const closingOption = "@docket-closing"

// closingFor is the longest that the docket view leaves out a tab because
// it is being closed.
const closingFor = 30 * time.Second

// tellViewClosing tells the docket view, when it runs, that the bay is being
// closed, or with "" that the close was given up. The view then shows the
// tab beside it at once, or the tab again.
var tellViewClosing = func(ref string) {
	list := "=" + docket.ViewSession + ":" + docket.ViewWindow + ".{left}"
	if _, err := realTmux("has-session", "-t", "="+docket.ViewSession); err != nil {
		return
	}
	_, _ = realTmux("set-option", "-g", closingOption, ref, ";", "send-keys", "-t", list, "F12", "X")
}

// tabClosing is the bay that tellViewClosing named last, or "".
func tabClosing() string {
	out, err := realTmux("show-options", "-gqv", closingOption)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}
