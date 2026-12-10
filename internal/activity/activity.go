// Package activity finds when the person and the agents last worked in
// each bay, from the agents' transcripts.
//
// Transcripts are large, so each file is read once and then only from
// where the last scan stopped. What was found is kept in a file, which
// other programs read with Load.
package activity

import (
	"encoding/json"
	"hash/fnv"
	"os"
	"path/filepath"
	"time"

	"github.com/commonfabric/bay/internal/docket"
)

// MinTurn is how long a turn of an agent lasts to count as work. A
// shorter one is most often a reply to a message.
const MinTurn = 2 * time.Minute

const (
	// keptPrompts is how many of a file's last typed prompts are kept.
	keptPrompts = 8
	// Prompts in two bays within copiedWithin that begin with the same
	// copiedLength bytes were sent by a program.
	copiedLength = 60
	copiedWithin = 10 * time.Minute
)

// prompt is one prompt that may have been typed by the person.
type prompt struct {
	At   time.Time `json:"at"`
	Hash uint64    `json:"hash,omitempty"` // of how the text begins; 0 when it is too short to compare
	// Typed is set when the person was seen to send the prompt. It is
	// unset when nobody watched the window as it was sent.
	Typed bool `json:"typed,omitempty"`
}

// fileState is what is known of one transcript, up to Offset.
type fileState struct {
	Ref    string    `json:"ref"` // the bay, as dock/bay
	Offset int64     `json:"offset"`
	Turn   time.Time `json:"turn"`  // when the current turn started
	Agent  time.Time `json:"agent"` // the last time in a turn that counts
	Ended  time.Time `json:"ended"` // the last end of an agent's turn
	// Judged is the offset before which the prompts were judged at an
	// earlier read. Reading the file again from its start keeps Prompts
	// for that part and does not judge its prompts a second time.
	Judged  int64    `json:"judged,omitempty"`
	Prompts []prompt `json:"prompts,omitempty"`
}

// Saved is what is kept between scans.
type Saved struct {
	Version int                     `json:"version"`
	Files   map[string]*fileState   `json:"files"`
	Bays    map[string]docket.Touch `json:"bays"` // keyed by dock/bay
	// Ends is set once the files have been read for the ends of the
	// agents' turns too. Programs that do not read them keep the same
	// version, and drop this field when they save.
	Ends bool `json:"ends,omitempty"`
}

// version changes when what the files are read for changes, so that they
// are read again.
const version = 1

// Load reads what the last scan found. A missing or unreadable file has
// found nothing.
func Load(path string) Saved {
	var s Saved
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &s)
	}
	if s.Version != version {
		s = Saved{Version: version}
	}
	if s.Files == nil {
		s.Files = map[string]*fileState{}
	}
	if s.Bays == nil {
		s.Bays = map[string]docket.Touch{}
	}
	return s
}

// Scanned reports whether a scan has been kept. Before one has, nothing
// is known of when the bays were worked in.
func (s Saved) Scanned() bool { return len(s.Files) > 0 }

func (s Saved) save(path string) error {
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Bay is a bay to look for transcripts of.
type Bay struct {
	Ref  string // dock/bay
	Path string // its worktree
}

// Scanner finds the bays' transcripts and reads what was added to them.
type Scanner struct {
	Home string
	Path string // the file that keeps what was found
	// Typed reports whether the person was typing in the bay's window when
	// a prompt was sent there. known is false when that was not observed.
	Typed func(ref string, at time.Time) (typed, known bool)

	saved  Saved
	loaded bool
	// again holds the files to read again from their start for the ends
	// of turns, each once, when it is next followed.
	again  map[string]bool
	codex  map[string]string // each Codex session file, and its worktree
	walked time.Time
	now    time.Time // when the current scan started
}

// Scan reads what was added to the bays' transcripts and returns when
// each bay was last worked in. A file that cannot be read is tried again
// at the next scan.
func (s *Scanner) Scan(bays []Bay, now time.Time) (map[string]docket.Touch, error) {
	if !s.loaded {
		s.saved, s.loaded = Load(s.Path), true
		if !s.saved.Ends {
			// What was read before has no ends of turns: each file is
			// read again from its start when it is next followed,
			// keeping the prompts already judged. A file not followed
			// keeps its place.
			s.again = map[string]bool{}
			for path := range s.saved.Files {
				s.again[path] = true
			}
			s.saved.Ends = true
		}
	}
	s.now = now
	changed := false
	for path, ref := range s.files(bays, now) {
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		f := s.saved.Files[path]
		if f == nil || f.Ref != ref || info.Size() < f.Offset {
			f = &fileState{Ref: ref}
			s.saved.Files[path] = f
		} else if s.again[path] {
			*f = fileState{Ref: f.Ref, Judged: max(f.Judged, f.Offset), Prompts: f.Prompts}
			changed = true
		}
		delete(s.again, path)
		if info.Size() == f.Offset {
			continue
		}
		before := *f
		s.read(path, f)
		changed = changed || before.Offset != f.Offset
	}
	if !changed {
		return s.saved.Bays, nil
	}
	s.saved.Bays = touches(s.saved.Files)
	return s.saved.Bays, s.saved.save(s.Path)
}

// touches works out each bay's last work from the files.
func touches(files map[string]*fileState) map[string]docket.Touch {
	// A beginning found in two bays at about one time is of a message a
	// program sent to both.
	type sent struct {
		ref string
		at  time.Time
	}
	byHash := map[uint64][]sent{}
	for _, f := range files {
		for _, p := range f.Prompts {
			if p.Hash != 0 {
				byHash[p.Hash] = append(byHash[p.Hash], sent{f.Ref, p.At})
			}
		}
	}
	copied := func(ref string, p prompt) bool {
		for _, o := range byHash[p.Hash] {
			if p.Hash != 0 && o.ref != ref && o.at.Sub(p.At).Abs() <= copiedWithin {
				return true
			}
		}
		return false
	}
	bays := map[string]docket.Touch{}
	for _, f := range files {
		t := bays[f.Ref]
		t.Agent = later(t.Agent, f.Agent)
		var last time.Time
		typed, any := false, false
		for _, p := range f.Prompts {
			// A message a program sent to several bays is not the
			// person's, and an answer to it does not wait on the person.
			last = later(last, p.At)
			if copied(f.Ref, p) {
				continue
			}
			any = true
			t.Person = later(t.Person, p.At)
			if p.Typed {
				typed = true
				t.Typed = later(t.Typed, p.At)
			}
		}
		switch {
		case !f.Ended.After(last):
		case typed:
			t.Waits = later(t.Waits, f.Ended)
		case !any:
			t.Unasked = later(t.Unasked, f.Ended)
		}
		bays[f.Ref] = t
	}
	return bays
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func hash(text string) uint64 {
	if len(text) < copiedLength {
		return 0
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(text[:copiedLength]))
	return h.Sum64()
}
