package tmux

import (
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

const messageCommand = "display-message"

// drawsVersion matches the versions of tmux, such as 3.7b or next-3.8,
// whose display-message has -C: 3.6 and later.
var drawsVersion = regexp.MustCompile(`^(tmux )?(master|(next-|openbsd-)?([4-9]|[1-9][0-9]+|3\.([6-9]|[1-9][0-9]+))([^0-9].*)?)$`)

// DrawsUnderMessages reports whether a tmux of this version can go on
// drawing the panes while it shows a message. The version is written as
// `tmux -V` prints it, or as the format #{version} gives it.
func DrawsUnderMessages(version string) bool {
	return drawsVersion.MatchString(strings.TrimSpace(version))
}

// InstalledDrawsUnderMessages asks the installed tmux, which reads
// ~/.tmux.conf when its server next starts.
func InstalledDrawsUnderMessages() bool {
	out, err := exec.Command("tmux", "-V").Output()
	return err == nil && DrawsUnderMessages(string(out))
}

// ServerDrawsUnderMessages asks the running tmux server, which can be
// older than the installed tmux. run runs one tmux command.
func ServerDrawsUnderMessages(run func(args ...string) (string, error)) bool {
	out, err := run(messageCommand, "-p", "#{version}")
	return err == nil && DrawsUnderMessages(out)
}

// ViewSession is the session of the docket view, which has the list on
// the left and no status line.
const ViewSession = "_docket"

// PastList is a tmux format that gives, in the docket view, the spaces to
// put before a message so that it starts beneath the right pane. While
// tmux goes on drawing the panes, the list draws over what is beneath it.
// The format finds the list's width when the message is shown, whichever
// pane the message is shown from. It gives nothing where no list is in
// sight: outside the view, and while a pane fills the view's window.
const PastList = "#{?#{==:#{client_session}," + ViewSession + "}," +
	"#{S:#{?#{==:#{session_name}," + ViewSession + "}," +
	"#{W:#{P:#{?#{&&:#{pane_at_left},#{!=:#{window_zoomed_flag},1}},#{R: ,#{pane_width}} ,}}},}},}"

// FormatText returns text that tmux draws as it is where it reads a
// format, such as a popup's title, the name given to a window or the output
// of a status line's #() command. tmux reads # there as the start of a
// format. Where it draws the text, it halves a run of # twice, rounding
// up, except a run directly before [, which it halves once. A run of #
// is written four times as long, or twice as long before [. tmux shows
// nothing for a control character, and a format character such as U+202E
// changes how the text around it is shown; each is written \u{hex}. The
// zero-width joiner and non-joiner, which emoji and some scripts need, are
// left as they are.
func FormatText(text string) string {
	var b strings.Builder
	runes := []rune(text)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case r == '#':
			n := 1
			for i+n < len(runes) && runes[i+n] == '#' {
				n++
			}
			i += n - 1
			if i+1 < len(runes) && runes[i+1] == '[' {
				n *= 2
			} else {
				n *= 4
			}
			b.WriteString(strings.Repeat("#", n))
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r) && r != '\u200c' && r != '\u200d':
			fmt.Fprintf(&b, `\u{%x}`, r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// hashRun matches a run of #, with the [ directly after it.
var hashRun = regexp.MustCompile(`#+\[?`)

// folderText returns a folder's path so that tmux opens that folder when it
// is given with -c, which tmux reads as a format. tmux halves a run of #
// there, except a run directly before [, which it keeps. The path is used
// and not drawn, so it needs less than FormatText writes.
func folderText(path string) string {
	return hashRun.ReplaceAllStringFunc(path, func(run string) string {
		if strings.HasSuffix(run, "[") {
			return run
		}
		return run + run
	})
}

// DrawnText returns what tmux draws for a stored text, such as a window's
// name, that it reads for styles but not for formats. It halves each run of
// #, rounding up. A run directly before [ is halved rounding down, and when
// it is odd its last # starts a style, which is left out. For a window named
// with FormatText(name) it gives name.
func DrawnText(stored string) string {
	var b strings.Builder
	for stored != "" {
		start := strings.IndexByte(stored, '#')
		if start < 0 {
			b.WriteString(stored)
			break
		}
		b.WriteString(stored[:start])
		rest := strings.TrimLeft(stored[start:], "#")
		n := len(stored) - start - len(rest)
		if !strings.HasPrefix(rest, "[") {
			n++
		} else if n%2 == 1 {
			_, rest, _ = strings.Cut(rest, "]")
		}
		b.WriteString(strings.Repeat("#", n/2))
		stored = rest
	}
	return b.String()
}

// MessageText returns text that display-message draws as it is. A message
// is a format in which tmux also reads % as the start of a time, as
// strftime does. The text is as FormatText gives it, with a % doubled.
func MessageText(text string) string {
	return strings.ReplaceAll(FormatText(text), "%", "%%")
}

// MessageArgs returns the tmux command that shows a person a message,
// given its text, which tmux reads as a format, and display-message's
// other arguments. With draws, tmux goes on drawing the panes while the
// message shows.
func MessageArgs(draws bool, text string, opts ...string) []string {
	command := []string{messageCommand}
	if draws {
		command = append(command, "-C")
		text = PastList + text
	}
	return append(append(command, opts...), text)
}

// ShowMessage shows a person a message, as MessageArgs describes it, and
// keeps the panes drawn meanwhile. A tmux that refuses to do that is given
// the message without it. run is given a line as CommandLine writes it.
func ShowMessage(run func(args ...string) (string, error), text string, opts ...string) error {
	if _, err := run(CommandLine(MessageArgs(true, text, opts...))...); err == nil {
		return nil
	}
	_, err := run(CommandLine(MessageArgs(false, text, opts...))...)
	return err
}

// showMessageAsync is ShowMessage in a process of its own, which is not
// waited for. A shell makes the second attempt there.
func showMessageAsync(text string, opts ...string) error {
	devNull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("open %s: %w", os.DevNull, err)
	}
	defer devNull.Close()
	script := "tmux " + shellWords(CommandLine(MessageArgs(true, text, opts...))) + " || exec tmux " + shellWords(CommandLine(MessageArgs(false, text, opts...)))
	cmd := exec.Command("sh", "-c", script)
	cmd.Stdin = devNull
	cmd.Stdout = devNull
	cmd.Stderr = devNull
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("show a tmux message: %w", err)
	}
	return cmd.Process.Release()
}

func shellWords(words []string) string {
	quoted := make([]string, len(words))
	for i, w := range words {
		quoted[i] = "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
	}
	return strings.Join(quoted, " ")
}

// messageOpts returns display-message's arguments that show a message for
// so many milliseconds, or for tmux's display-time when 0.
func messageOpts(durationMs int) []string {
	if durationMs > 0 {
		return []string{"-d", strconv.Itoa(durationMs)}
	}
	return nil
}

// HintBinding is the tmux command, as a configuration file holds it, of a
// key that shows a hint and reads the next key in table.
func HintBinding(text string, durationMs int, table string) string {
	return fmt.Sprintf(`%s -d %d "%s" \; switch-client -T %s`, messageCommand, durationMs, text, table)
}

// DrawingBinding returns a HintBinding command that keeps the panes drawn
// while the hint shows. pad is put before the hint's text. Any other
// command is returned as it is.
func DrawingBinding(command, pad string) string {
	rest, ok := strings.CutPrefix(command, messageCommand+" ")
	if !ok {
		return command
	}
	return messageCommand + " -C " + strings.Replace(rest, `"`, `"`+pad, 1)
}
