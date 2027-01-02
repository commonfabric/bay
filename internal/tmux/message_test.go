package tmux

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestDrawsUnderMessages(t *testing.T) {
	for version, want := range map[string]bool{
		"3.6": true, "3.6a": true, "3.7b": true, "3.10": true, "4.0": true, "10.1": true,
		"tmux 3.7b\n": true, "tmux next-3.8": true, "3.6-rc": true, "tmux master": true,
		"3.5a": false, "3.4": false, "3.0": false, "2.9": false, "1.8": false,
		"tmux next-3.5": false, "": false, "tmux": false, "/dev/ttys9": false,
	} {
		if got := DrawsUnderMessages(version); got != want {
			t.Errorf("DrawsUnderMessages(%q) = %v, want %v", version, got, want)
		}
	}
}

func TestDrawnText(t *testing.T) {
	for stored, want := range map[string]string{
		"": "", "plain": "plain", "a#b a##b a###b a####b": "a#b a#b a##b a##b", "end##": "end#",
		"a#[fg=red]b": "ab", "a##[fg=red]b": "a#[fg=red]b", "a###[fg=red]b": "a#b", "a####[x": "a##[x",
		"a#[fg=red": "a", "##S ##{x} 50%": "#S #{x} 50%",
	} {
		if got := DrawnText(stored); got != want {
			t.Errorf("DrawnText(%q) = %q, want %q", stored, got, want)
		}
	}
	for _, name := range []string{"a#[fg=red]b", "#S ##S ###S", "##[x ###[y] #", "bay #42"} {
		if got := DrawnText(storedWindowName(FormatText(name))); got != name {
			t.Errorf("a window named %q reads as %q", name, got)
		}
	}
}

func TestTextIsWrittenSoThatTmuxShowsItAsItIs(t *testing.T) {
	for _, c := range []struct{ text, format, message string }{
		{"plain text, with 'quotes' and a \\", "plain text, with 'quotes' and a \\", "plain text, with 'quotes' and a \\"},
		{"bay#355 #{session_name} #[fg=red]", "bay####355 ####{session_name} ##[fg=red]", "bay####355 ####{session_name} ##[fg=red]"},
		{"a##b ###[x #", "a########b ######[x ####", "a########b ######[x ####"},
		{"100% done at %H:%M, 50%% off, x%", "100% done at %H:%M, 50%% off, x%", "100%% done at %%H:%%M, 50%%%% off, x%%"},
		{"a\x1b[31mb\tc\nd\x07e\x7ff\u0085g", `a\u{1b}[31mb\u{9}c\u{a}d\u{7}e\u{7f}f\u{85}g`, `a\u{1b}[31mb\u{9}c\u{a}d\u{7}e\u{7f}f\u{85}g`},
		{"x\u202ey\u200bz\ufeff", `x\u{202e}y\u{200b}z\u{feff}`, `x\u{202e}y\u{200b}z\u{feff}`},
		{"é — ✅ 👨\u200d👩 a\u200cb", "é — ✅ 👨\u200d👩 a\u200cb", "é — ✅ 👨\u200d👩 a\u200cb"},
		{"", "", ""},
	} {
		if got := FormatText(c.text); got != c.format {
			t.Errorf("FormatText(%q) = %q, want %q", c.text, got, c.format)
		}
		if got := MessageText(c.text); got != c.message {
			t.Errorf("MessageText(%q) = %q, want %q", c.text, got, c.message)
		}
	}
}

func TestFolderText(t *testing.T) {
	for path, want := range map[string]string{
		"":                  "",
		"/w/plain 100% %H":  "/w/plain 100% %H",
		"/w/a#S/b##{x}/c#":  "/w/a##S/b####{x}/c##",
		"/w/a#[x]/b###[y]#": "/w/a#[x]/b###[y]##",
	} {
		if got := folderText(path); got != want {
			t.Errorf("folderText(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestCommandLine(t *testing.T) {
	got := CommandLine([]string{"a", "b;", `c\;`, "d;;", ";", "e;f"}, []string{"g", ""})
	want := []string{"a", `b\;`, `c\\;`, `d;\;`, `\;`, "e;f", ";", "g", ""}
	if !slices.Equal(got, want) {
		t.Errorf("CommandLine = %q, want %q", got, want)
	}
}

func TestShowMessageRetriesWithoutTheFlag(t *testing.T) {
	for _, old := range []bool{false, true} {
		var calls []string
		err := ShowMessage(func(args ...string) (string, error) {
			calls = append(calls, strings.Join(args, " "))
			if old && slices.Contains(args, "-C") {
				return "", errors.New("unknown flag -C")
			}
			return "", nil
		}, "text", "-d", "5")
		want := []string{"display-message -C -d 5 " + PastList + "text"}
		if old {
			want = append(want, "display-message -d 5 text")
		}
		if err != nil || !slices.Equal(calls, want) {
			t.Errorf("old %v: %v %v", old, calls, err)
		}
	}
}

// The two messages of Real are given to a stand-in for tmux that records
// its arguments and refuses -C when told to.
func TestRealMessagesKeepThePanesDrawn(t *testing.T) {
	for _, old := range []bool{false, true} {
		dir := t.TempDir()
		log := filepath.Join(dir, "log")
		script := "#!/bin/sh\necho \"$*\" >> '" + log + "'\n"
		if old {
			script += "[ \"$2\" = -C ] && exit 1\n"
		}
		script += "exit 0\n"
		if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir+":/usr/bin:/bin")
		want := "display-message -C -d 7 " + PastList + "a 'b'\n"
		if old {
			want += "display-message -d 7 a 'b'\n"
		}
		for name, show := range map[string]func(string, int) error{
			"DisplayMessage": NewReal().DisplayMessage, "DisplayMessageAsync": NewReal().DisplayMessageAsync,
		} {
			_ = os.Remove(log)
			if err := show("a 'b'", 7); err != nil {
				t.Fatal(err)
			}
			got := ""
			for deadline := time.Now().Add(10 * time.Second); got != want && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
				out, _ := os.ReadFile(log)
				got = string(out)
			}
			if got != want {
				t.Errorf("%s, old %v: %q, want %q", name, old, got, want)
			}
		}
	}
}

// Every message bay shows a person is made in message.go. Elsewhere bay
// runs display-message only with -p, which prints and shows nothing.
func TestNoMessageIsMadeElsewhere(t *testing.T) {
	err := filepath.WalkDir("../..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && strings.HasPrefix(d.Name(), ".") && d.Name() != ".." {
			return filepath.SkipDir
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || d.Name() == "message.go" {
			return nil
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		var allowed []ast.Node
		// With -p, display-message prints and shows no message.
		allowPrinting := func(command []ast.Expr) {
			for _, a := range command {
				if lit, ok := a.(*ast.BasicLit); ok && lit.Value == `"-p"` {
					for _, a := range command {
						allowed = append(allowed, a)
					}
				}
			}
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.CallExpr:
				allowPrinting(n.Args)
			case *ast.CompositeLit:
				allowPrinting(n.Elts)
			case *ast.BinaryExpr:
				allowed = append(allowed, n.X, n.Y) // a comparison
			case *ast.CaseClause:
				for _, e := range n.List {
					allowed = append(allowed, e)
				}
			case *ast.BasicLit:
				text, _ := strconv.Unquote(n.Value)
				if (text == "display-message" || strings.Contains(text, "display-message -") || strings.Contains(text, "display-message '")) &&
					!slices.Contains(allowed, ast.Node(n)) {
					t.Errorf("%s: a message made outside message.go", fset.Position(n.Pos()))
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
