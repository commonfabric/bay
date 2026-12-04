package git

import (
	"fmt"
	"regexp"
	"strings"
)

// Patterns are lines in gitignore's syntax, matched against paths relative
// to a worktree's root, as git matches the lines of a .gitignore there.
type Patterns struct {
	list []pattern
}

type pattern struct {
	re       *regexp.Regexp
	negate   bool
	dirOnly  bool
	anchored bool   // names a path from the root
	body     string // the line without !, the leading slash and the trailing slashes
}

// CompilePatterns reads lines in gitignore's syntax. Blank lines and lines
// that begin with # are skipped. With fold, letters match either case, as
// git matches them when core.ignorecase is set.
func CompilePatterns(lines []string, fold bool) (*Patterns, error) {
	ps := &Patterns{}
	for _, line := range lines {
		for l := range strings.SplitSeq(line, "\n") {
			p, ok, err := compileLine(l, fold)
			if err != nil {
				return nil, fmt.Errorf("pattern %q: %w", l, err)
			}
			if ok {
				ps.list = append(ps.list, p)
			}
		}
	}
	return ps, nil
}

func compileLine(line string, fold bool) (pattern, bool, error) {
	line = strings.TrimSuffix(line, "\r")
	// Trailing spaces are dropped unless a backslash escapes one.
	for strings.HasSuffix(line, " ") && !strings.HasSuffix(line, `\ `) {
		line = line[:len(line)-1]
	}
	if line == "" || strings.HasPrefix(line, "#") {
		return pattern{}, false, nil
	}
	var p pattern
	if strings.HasPrefix(line, "!") {
		p.negate = true
		line = line[1:]
	} else if strings.HasPrefix(line, `\!`) || strings.HasPrefix(line, `\#`) {
		line = line[1:]
	}
	if strings.HasSuffix(line, "/") {
		p.dirOnly = true
		line = strings.TrimRight(line, "/")
	}
	if line == "" {
		return pattern{}, false, nil
	}
	anchored := strings.Contains(line, "/")
	line = strings.TrimPrefix(line, "/")
	p.anchored, p.body = anchored, line
	var b strings.Builder
	b.WriteString("^")
	if fold {
		b.WriteString("(?i)")
	}
	if !anchored {
		b.WriteString("(?:.*/)?")
	}
	segs := strings.Split(line, "/")
	for i, seg := range segs {
		last := i == len(segs)-1
		switch {
		case seg == "**" && last:
			b.WriteString(".*")
		case seg == "**":
			b.WriteString("(?:.*/)?")
		default:
			b.WriteString(globToRegexp(seg))
			if !last {
				b.WriteString("/")
			}
		}
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return pattern{}, false, err
	}
	p.re = re
	return p, true, nil
}

// globToRegexp turns one segment of a pattern into a regular expression
// that does not match a slash.
func globToRegexp(seg string) string {
	var b strings.Builder
	for i := 0; i < len(seg); i++ {
		c := seg[i]
		switch c {
		case '*':
			b.WriteString("[^/]*")
			for i+1 < len(seg) && seg[i+1] == '*' {
				i++
			}
		case '?':
			b.WriteString("[^/]")
		case '\\':
			if i+1 < len(seg) {
				i++
				b.WriteString(regexp.QuoteMeta(seg[i : i+1]))
			}
		case '[':
			class, n, ok := bracket(seg[i:])
			if !ok {
				b.WriteString(`\[`)
				continue
			}
			b.WriteString(class)
			i += n - 1
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	return b.String()
}

// bracket turns a bracket expression at the start of s into a regular
// expression's class, and says how many bytes of s it took.
func bracket(s string) (string, int, bool) {
	var b strings.Builder
	b.WriteString("[")
	i := 1
	if i < len(s) && (s[i] == '!' || s[i] == '^') {
		b.WriteString("^/")
		i++
	}
	first := true
	for ; i < len(s); i++ {
		c := s[i]
		if class, ok := posixClass(s[i:]); ok {
			b.WriteString(class)
			i += len(class) - 1
			first = false
			continue
		}
		switch {
		case c == ']' && !first:
			b.WriteString("]")
			return b.String(), i + 1, true
		case c == '\\' && i+1 < len(s):
			i++
			b.WriteString(regexp.QuoteMeta(s[i : i+1]))
		case c == '[' || c == ']' || c == '^':
			b.WriteString(`\` + string(c))
		default:
			b.WriteByte(c)
		}
		first = false
	}
	return "", 0, false
}

// posixClasses are the classes that git and Go's regular expressions both
// know by name inside brackets.
var posixClasses = []string{"alnum", "alpha", "blank", "cntrl", "digit", "graph", "lower", "print", "punct", "space", "upper", "xdigit"}

// posixClass returns a named class, such as [:alpha:], at the start of s.
func posixClass(s string) (string, bool) {
	for _, name := range posixClasses {
		if class := "[:" + name + ":]"; strings.HasPrefix(s, class) {
			return class, true
		}
	}
	return "", false
}

// Match reports whether a path, with slashes, is matched: the last pattern
// that matches it decides, and a path in a matched folder is matched.
func (ps *Patterns) Match(name string, isDir bool) bool {
	for i := 0; i < len(name); i++ {
		if name[i] == '/' && ps.MatchHere(name[:i], true) {
			return true
		}
	}
	return ps.MatchHere(name, isDir)
}

// MatchHere reports whether the last pattern that matches a path, apart
// from the folders it is in, leaves it matched.
func (ps *Patterns) MatchHere(name string, isDir bool) bool {
	if ps == nil {
		return false
	}
	matched := false
	for _, p := range ps.list {
		if p.dirOnly && !isDir {
			continue
		}
		if p.re.MatchString(name) {
			matched = !p.negate
		}
	}
	return matched
}

// MatchInside is Match for a path in the repository at dir, a path with
// slashes and without a trailing one. Only patterns that name a path from
// the root that begins with dir count, and only the folders below dir.
func (ps *Patterns) MatchInside(dir, name string) bool {
	if ps == nil {
		return false
	}
	inside := &Patterns{}
	for _, p := range ps.list {
		if p.anchored && strings.HasPrefix(p.body, dir+"/") {
			inside.list = append(inside.list, p)
		}
	}
	for i := 0; i < len(name); i++ {
		if name[i] == '/' && inside.MatchHere(dir+"/"+name[:i], true) {
			return true
		}
	}
	return inside.MatchHere(dir+"/"+name, false)
}
