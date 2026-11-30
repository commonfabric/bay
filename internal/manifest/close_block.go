package manifest

import "fmt"

// The kinds of reason bay has for not closing a bay.
const (
	BlockFiles   = "files"   // uncommitted files
	BlockCommits = "commits" // commits that are not merged
	BlockIgnored = "ignored" // files that git ignores
	BlockLeft    = "left"    // commits that were checked out there before
	BlockPR      = "pr"      // an open PR holds the commits
	BlockSession = "session" // a session is working, or may be
	BlockError   = "error"   // a check could not be made, or the close failed
)

// CloseBlock says why bay could not close a bay: the bay was emptied, or
// its item was closed.
type CloseBlock struct {
	Kind   string `json:"kind"`
	Detail string `json:"detail,omitempty"` // on BlockSession and BlockError, what was found
	Files  int    `json:"files,omitempty"`
	// FileNames names the uncommitted files, one to a line.
	FileNames string `json:"file_names,omitempty"`
	// Ignored counts the files that git ignores, and IgnoredNames names
	// them, one to a line, a folder with the number of files in it.
	Ignored      int    `json:"ignored,omitempty"`
	IgnoredNames string `json:"ignored_names,omitempty"`
	// Left counts the commits and branches that were checked out in the
	// worktree before and whose work is nowhere else, and LeftNames names
	// them, one to a line.
	Left      int    `json:"left,omitempty"`
	LeftNames string `json:"left_names,omitempty"`
	// NoLog says that git's log of the worktree does not tell what was
	// checked out there before.
	NoLog   bool   `json:"no_log,omitempty"`
	Commits int    `json:"commits,omitempty"`
	PR      string `json:"pr,omitempty"`
	Branch  string `json:"branch,omitempty"` // empty when HEAD is detached
}

// Short is the reason in the few words a row has room for.
func (b *CloseBlock) Short() string {
	plural := func(n int, thing string) string {
		if n == 1 {
			return "1 " + thing
		}
		return fmt.Sprintf("%d %ss", n, thing)
	}
	switch b.Kind {
	case BlockFiles:
		return plural(b.Files, "file")
	case BlockIgnored:
		return plural(b.Ignored, "ignored file")
	case BlockCommits:
		return plural(b.Commits, "commit")
	case BlockLeft:
		if b.Left == 0 {
			return "no log"
		}
		return plural(b.Left, "old commit")
	case BlockPR:
		return "PR open"
	case BlockSession:
		if b.Detail != "" {
			return b.Detail
		}
		return "session working"
	}
	return "check failed"
}

// NeedsPerson reports whether only the person can settle the reason.
func (b *CloseBlock) NeedsPerson() bool {
	return b != nil && (b.Kind == BlockFiles || b.Kind == BlockCommits || b.Kind == BlockIgnored || b.Kind == BlockLeft)
}

// Same reports whether two reasons are equal; either may be nil.
func (b *CloseBlock) Same(o *CloseBlock) bool {
	if b == nil || o == nil {
		return b == o
	}
	return *b == *o
}
