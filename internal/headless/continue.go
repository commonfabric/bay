package headless

import (
	"fmt"
	"os"
	"slices"
)

// Continuation returns a round that goes on with the conversation of the
// finished round id: the same agent, role and name. The caller gives the
// bay, which must be the earlier round's.
func (s Store) Continuation(id string, next Record) (Record, error) {
	earlier, err := s.Show(id)
	if err != nil {
		return next, err
	}
	switch {
	case earlier.Dock != next.Dock || earlier.BayID != next.BayID:
		return next, fmt.Errorf("round %s is of bay %s/%s, not of %s/%s", id, earlier.Dock, earlier.BayID, next.Dock, next.BayID)
	}
	if err := earlier.Continuable(); err != nil {
		return next, err
	}
	next.Continues, next.ConversationID, next.Login = id, earlier.ConversationID, earlier.Login
	next.Program, next.Role, next.Name = earlier.Program, earlier.RoundRole(), earlier.Name
	next.Model, next.Effort, next.Agent = earlier.Model, earlier.Effort, earlier.Agent
	return next, nil
}

// Continuable says why the round's conversation cannot go on, or nil.
func (r Record) Continuable() error {
	id := r.ID()
	switch {
	case r.Program != "codex":
		return fmt.Errorf("round %s cannot be continued: only Codex keeps a round's conversation (it ran %s)", id, r.Program)
	case r.active():
		return fmt.Errorf("round %s is still running; wait for it, or stop it", id)
	case r.State == BrokenOff:
		return fmt.Errorf("round %s broke off, and its agent may still be running, so it cannot be continued", id)
	case r.ConversationID == "":
		return fmt.Errorf("round %s cannot be continued: it recorded no conversation", id)
	}
	return nil
}

// Open calls open with the finished round id of the bay with the given ID
// and folder, when its conversation can be opened in a pane. No round takes
// the conversation until open returns.
func (s Store) Open(id, bay, path string, open func(Record) error) error {
	r, err := s.Show(id)
	if err != nil {
		return err
	}
	if err := r.Continuable(); err != nil {
		return err
	}
	lock, err := s.lockConversation(r.ConversationID)
	if err != nil {
		return err
	}
	defer lock.Close()
	r, err = s.openable(id, bay, path)
	if err != nil {
		return err
	}
	return open(r)
}

func (s Store) openable(id, bay, path string) (Record, error) {
	r, err := s.Show(id)
	if err != nil {
		return r, err
	}
	if err := r.Continuable(); err != nil {
		return r, err
	}
	records, err := s.List(bay, path)
	if err != nil {
		return r, err
	}
	if !slices.ContainsFunc(records, func(other Record) bool { return other.Number == r.Number }) {
		return r, fmt.Errorf("round %s is of bay %s/%s, which is closed", id, r.Dock, r.BayID)
	}
	return r, checkConversationFree(records, r.ConversationID)
}

// checkConversationFree refuses a round whose conversation another round
// of the list is in.
func checkConversationFree(records []Record, conversation string) error {
	for _, r := range records {
		if r.ConversationID == conversation && r.active() {
			return fmt.Errorf("round %s is in the same conversation and has not finished", r.ID())
		}
	}
	return nil
}

// continueFrom sets the starting commit of a round that continues an
// implement round. It is the bay's HEAD when that holds the earlier round's
// commits, and otherwise the earlier round's last commit.
func (s Store) continueFrom(r *Record) error {
	earlier, err := s.Show(r.Continues)
	if err != nil {
		return err
	}
	if earlier.Implementation == nil {
		return nil
	}
	commit := earlier.ResultCommit
	if commit == "" {
		return fmt.Errorf("the commits of round %s were not read from its clone; see bay agent bring-back %s", earlier.ID(), earlier.ID())
	}
	if _, err := gitOutput(r.Worktree, "cat-file", "-e", commit+"^{commit}"); err != nil {
		return fmt.Errorf("the repository lacks the commits of round %s; see bay agent bring-back %s", earlier.ID(), earlier.ID())
	}
	_, err = gitOutput(r.Worktree, "merge-base", "--is-ancestor", commit, r.BaseCommit)
	if gitExited(err, 1) {
		r.BaseCommit, r.BaseBranch = commit, earlier.ImplementBranch()
		return nil
	}
	return err
}

// continuationNote tells the agent of a continued implement round what
// changed since its last one. It goes before the brief.
func (r Record) continuationNote() string {
	if r.Continues == "" || r.Implementation == nil {
		return ""
	}
	return fmt.Sprintf("This continues your round %s as round %s. Your working folder is now %s, a new clone on the branch %s at commit %s, and TMPDIR is now %s. "+
		"Work only there: you cannot write to the earlier round's folder, which may be gone. Changes that you did not commit are not in the new clone.\n\n",
		r.Continues, r.ID(), r.Clone, r.ImplementBranch(), r.BaseCommit, r.TempDir())
}

// writeBrief saves what the round's program is given.
func (r Record) writeBrief(brief []byte) error {
	return os.WriteFile(r.BriefPath, append([]byte(r.continuationNote()), brief...), 0o600)
}
