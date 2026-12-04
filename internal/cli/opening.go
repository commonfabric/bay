package cli

import (
	"os"
	"strings"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/tmux"
)

// openingResult is how editing the opening of a second session ended. file
// is "" when the default opening was kept.
type openingResult struct {
	req        docket.StartRequest
	file, note string
	ok         bool
}

// removeOpenings removes the opening files that are no longer needed.
func removeOpenings(files ...string) {
	for _, file := range files {
		if file != "" {
			os.Remove(file)
		}
	}
}

// releaseOpening removes the opening file that the list's prompt held before
// a key, when the prompt no longer holds one and no session is started with
// it.
func releaseOpening(held, now string, action docket.Action) {
	if now == "" && action != docket.StartSession {
		removeOpenings(held)
	}
}

// settle removes the files of an edit whose result the prompt did not use.
func (r openingResult) settle(used bool) {
	if !used {
		removeOpenings(r.file, r.req.Opening)
	}
}

// editOpening has the person edit the opening of a second session in an
// editor that edit runs on a file and waits for. An opening already edited
// is edited again. An unchanged default is kept as the default, and an empty
// file gives the session up.
func editOpening(req docket.StartRequest, defaultText string, edit func(file string) error) openingResult {
	r := openingResult{req: req}
	fail := func(text string) openingResult {
		r.note = "no session was started for " + req.Item + ": " + text
		return r
	}
	before := defaultText
	if req.Opening != "" {
		data, err := os.ReadFile(req.Opening)
		if err != nil {
			return fail(err.Error())
		}
		before = string(data)
	}
	f, err := os.CreateTemp("", "bay-opening-*.txt")
	if err != nil {
		return fail(err.Error())
	}
	file := f.Name()
	_, err = f.WriteString(strings.TrimSpace(before) + "\n")
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = edit(file)
	}
	var data []byte
	if err == nil {
		data, err = os.ReadFile(file)
	}
	text := strings.TrimSpace(string(data))
	switch {
	case err != nil:
		os.Remove(file)
		return fail(err.Error())
	}
	if err := checkOpening(text); err != nil {
		os.Remove(file)
		return fail(err.Error())
	}
	if req.Opening != "" {
		os.Remove(req.Opening)
	}
	r.ok = true
	if text == strings.TrimSpace(defaultText) {
		os.Remove(file)
	} else {
		r.file = file
	}
	return r
}

// openingInPopup edits the opening in a popup over the docket view.
func openingInPopup(req docket.StartRequest) openingResult {
	fail := func(err error) openingResult {
		return openingResult{req: req, note: "no session was started for " + req.Item + ": " + err.Error()}
	}
	s, err := newStarter(os.Stdout)
	if err != nil {
		return fail(err)
	}
	item, primary, _, err := s.second(req.Item, req.Role)
	if err != nil {
		return fail(err)
	}
	editor, err := popupEditor(s.eng.Config)
	if err != nil {
		return fail(err)
	}
	return editOpening(req, secondPrompt(item.Name, req.Role, primary), func(file string) error {
		title := " opening of the " + req.Role + " session on " + item.Name + " "
		_, err := realTmux("display-popup", "-E", "-T", tmux.FormatText(title), "-w", "80%", "-h", "60%", editor+" "+shellQuote(file))
		return err
	})
}

// popupEditor returns the editor to run in a popup. An editor with a window
// of its own returns before the text is edited, so vi takes its place.
func popupEditor(cfg *config.Config) (string, error) {
	editor, err := terminalEditor()
	if err != nil {
		return "", err
	}
	if isGUIEditor(cfg, editor) {
		return "vi", nil
	}
	return editor, nil
}
