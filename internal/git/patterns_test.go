package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Each set of patterns matches the same files as git does.
func TestPatterns_MatchAsGitDoes(t *testing.T) {
	files := []string{
		"bay", "cmd/bay", "bay.go", "a.log", "x/a.log", "x/y/a.log",
		"vendor/labs/deno.json", "vendor/labs/src/a.ts", "vendor/config/x.json", "vendor/other/a",
		".python-runtime/bin/python", "p/.python-runtime/x",
		"node_modules/a/b", "p/q/node_modules/c", "node_modules.txt",
		"build/out", "src/build/out", "a/b/c/d", "a/x/b/c", "a/b/z",
		"docs/#notes", "!important", "sp ace", "trail ", "[x]", "ab", "a1", "aZ", "lib/a.o", "lib/keep.o",
	}
	for name, lines := range map[string][]string{
		"a file at the root":   {"/bay"},
		"a name at any depth":  {"bay"},
		"a folder":             {"vendor/labs/"},
		"a folder by name":     {"node_modules/", ".python-runtime/"},
		"a glob":               {"*.log"},
		"an anchored glob":     {"x/*.log"},
		"leading stars":        {"**/build"},
		"trailing stars":       {"a/**"},
		"middle stars":         {"a/**/c"},
		"negated":              {"*.o", "!keep.o"},
		"negated in a folder":  {"vendor/", "!vendor/config/"},
		"brackets":             {"a[0-9]", "a[!0-9b]"},
		"a literal bracket":    {`\[x]`},
		"escapes":              {`\#notes`, `\!important`, "docs/\\#notes"},
		"a comment":            {"# bay", "ab"},
		"trailing spaces":      {"ab   ", `trail\ `},
		"question mark":        {"a?"},
		"a folder's files":     {"vendor/labs/*"},
		"stars are one star":   {"a**.log"},
		"a whole tree":         {"**"},
		"lines in one string":  {"/bay\n*.log\n"},
		"a folder, not a file": {"bay/"},
		"named classes":        {"[[:alpha:]][[:digit:]]", "[![:lower:]]b"},
		"another case":         {"BAY.GO", "A.LOG"},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			run := func(args ...string) string {
				t.Helper()
				cmd := exec.Command("git", append([]string{"-C", root, "-c", "core.excludesFile=/dev/null"}, args...)...)
				out, err := cmd.Output()
				if err != nil {
					t.Fatalf("git %v: %v", args, err)
				}
				return string(out)
			}
			run("init", "-q")
			for _, f := range files {
				p := filepath.Join(root, f)
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			list := filepath.Join(t.TempDir(), "patterns")
			if err := os.WriteFile(list, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			var want []string
			for f := range strings.SplitSeq(run("ls-files", "-z", "--others", "--ignored", "--exclude-from="+list), "\x00") {
				if f != "" {
					want = append(want, f)
				}
			}
			ps, err := CompilePatterns(lines, run("config", "--type=bool", "--default=false", "core.ignorecase") == "true\n")
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, f := range files {
				if ps.Match(f, false) {
					got = append(got, f)
				}
			}
			slices.Sort(want)
			slices.Sort(got)
			if !slices.Equal(got, want) {
				t.Errorf("matched %q\ngit matches %q", got, want)
			}
		})
	}
}

func TestPatterns_NilMatchesNothing(t *testing.T) {
	var ps *Patterns
	if ps.Match("a", false) {
		t.Error("matched")
	}
}

func TestPatterns_MatchInside(t *testing.T) {
	ps, err := CompilePatterns([]string{"*.md", "target/", "vendor/labs/deno.json", "/vendor/labs/gen/", "vendor/lab?/x", "!vendor/labs/gen/keep"}, false)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{
		"README.md":      false, // a pattern for the whole worktree
		"target/a":       false,
		"deno.json":      true,
		"src/deno.json":  false,
		"gen/a":          true,
		"gen/keep":       true,  // its folder is matched
		"x":              false, // the pattern's folder is a glob
		"deno.json/more": true,
	} {
		if got := ps.MatchInside("vendor/labs", name); got != want {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
	}
}
