package cli

import (
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/commonfabric/bay/internal/docket"
)

// closingOption begins the name of a tmux option that names a bay that
// Option-W is closing. The rest of the name is the bay, as dock/bay, so that
// each close has an option of its own.
const closingOption = "@docket-closing-"

// listTakesOption is the tmux option, on the pane of the docket view's list,
// that says that the list takes F12 X as the sign of a close. It has the
// process ID of the pane's program and that of the list. A list that was
// killed leaves the option, but not both processes.
const listTakesOption = "@docket-list-takes-closing"

// closingFor is the longest that the docket view leaves out a tab because
// it is being closed.
const closingFor = 30 * time.Second

// tellViewClosing tells the docket view that the bay ref, named as dock/bay,
// is being closed, or that the close was given up. The view then shows the
// tab beside it at once, or the tab again. It tells nothing to a list that
// does not say that it takes the sign, as X alone is a key of the list.
var tellViewClosing = tellListClosing

func tellListClosing(ref string, closing bool) {
	list := "=" + docket.ViewSession + ":" + docket.ViewWindow + ".{left}"
	out, err := realTmux("display-message", "-p", "-t", list, "#{pane_pid} #{"+listTakesOption+"}")
	if err != nil {
		return
	}
	is := strings.Fields(out)
	if len(is) != 3 || is[0] != is[1] {
		return
	}
	if pid, err := strconv.Atoi(is[2]); err != nil || syscall.Kill(pid, 0) != nil {
		return
	}
	set := []string{"set-option", "-g", closingOption + ref, "1"}
	if !closing {
		set = []string{"set-option", "-gu", closingOption + ref}
	}
	_, _ = realTmux(append(set, ";", "send-keys", "-t", list, "F12", "X")...)
}

// takeClosing says in pane, the list's own, that this list takes the sign of
// a close, and forgets the closes that an earlier list was told of. The list
// calls the function it returns when it ends; that changes nothing once
// another list has taken over in the same pane. A list in another pane than the
// docket view's is not told of closes, and changes nothing here.
func takeClosing(tmux func(args ...string) (string, error), pane string) (end func()) {
	ofView, err := tmux("display-message", "-p", "-t", "="+docket.ViewSession+":"+docket.ViewWindow+".{left}", "#{pane_id}")
	if err != nil || pane == "" || strings.TrimSpace(ofView) != pane {
		return func() {}
	}
	forgetClosing(tmux, tabsClosing(tmux)...)
	pid := strconv.Itoa(os.Getpid())
	_, _ = tmux("set-option", "-pF", "-t", pane, listTakesOption, "#{pane_pid} "+pid)
	return func() {
		_, _ = tmux("if-shell", "-F", "-t", pane, "#{m:* "+pid+",#{"+listTakesOption+"}}",
			"set-option -pu -t "+pane+" "+listTakesOption)
	}
}

// tabsClosing are the bays that tellViewClosing named and did not take back.
func tabsClosing(tmux func(args ...string) (string, error)) []string {
	out, err := tmux("show-options", "-g")
	if err != nil {
		return nil
	}
	var refs []string
	for line := range strings.SplitSeq(out, "\n") {
		if rest, ok := strings.CutPrefix(line, closingOption); ok {
			ref, _, _ := strings.Cut(rest, " ")
			refs = append(refs, ref)
		}
	}
	return refs
}

// forgetClosing removes the options of closes that ended.
func forgetClosing(tmux func(args ...string) (string, error), refs ...string) {
	for _, ref := range refs {
		_, _ = tmux("set-option", "-gu", closingOption+ref)
	}
}
