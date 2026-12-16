// Package occupant finds the Claude Code session running in a tmux pane
// and the messaging address other sessions can reach it at.
//
// The lookup needs no knowledge of Claude login directories:
//
//	pane root pid -> the pane's process or a descendant named "claude"
//	              -> the unix socket that process has open (uds: address)
//
// The login directory is read from the process's CLAUDE_CONFIG_DIR
// (unset means ~/.claude) and is used only to read the session record
// for display fields: session name, status, version.
//
// None of what is read here is a documented Claude Code interface. The
// session record layout and the uds: addressing were observed on
// Claude Code 2.1.329.
package occupant

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

// Process is one row of the process table.
type Process struct {
	PID   int
	PPID  int
	Start time.Time // process start time, UTC, second resolution
	Comm  string    // executable name or path as ps reports it
}

// System is the operating-system surface the resolver reads. The real
// implementation shells out to ps and lsof; tests supply fakes.
type System interface {
	// Processes returns the full process table.
	Processes() ([]Process, error)
	// UnixSockets returns the filesystem paths of unix sockets the
	// process has open. Unnamed and peer-only endpoints are omitted.
	UnixSockets(pid int) ([]string, error)
	// Getenv returns the value of key in the process's environment,
	// or "" when it is unset.
	Getenv(pid int, key string) (string, error)
	// ReadFile reads a file.
	ReadFile(path string) ([]byte, error)
	// HomeDir returns the current user's home directory.
	HomeDir() (string, error)
}

// Occupant describes a live Claude session.
type Occupant struct {
	PID       int
	Start     time.Time
	LoginDir  string // CLAUDE_CONFIG_DIR, or ~/.claude when unset
	Socket    string // messaging socket path
	SessionID string // from the session record; may be empty
	Name      string // session name, from the session record; may be empty
	Status    string // e.g. "busy", "idle", "waiting", "shell", from the session record; may be empty
	Version   string // Claude Code version, from the session record; may be empty
}

// Address is the SendMessage `to` value for this occupant.
func (o *Occupant) Address() string {
	if o.Socket == "" {
		return ""
	}
	return "uds:" + o.Socket
}

// socketLister is implemented by a System that can list several
// processes' sockets in one call (RealSystem: one lsof run).
type socketLister interface {
	UnixSocketsOf(pids []int) (map[int][]string, error)
}

// Prefetch returns a System whose UnixSockets answers for pids from one
// batched lookup, when sys supports batching; otherwise sys itself. If
// the batched lookup fails, sys is returned and each call inspects on
// its own, so the failure is reported per process.
func Prefetch(sys System, pids []int) System {
	l, ok := sys.(socketLister)
	if !ok || len(pids) == 0 {
		return sys
	}
	m, err := l.UnixSocketsOf(pids)
	if err != nil {
		return sys
	}
	known := make(map[int]bool, len(pids))
	for _, p := range pids {
		known[p] = true
	}
	return prefetched{System: sys, known: known, socks: m}
}

type prefetched struct {
	System
	known map[int]bool
	socks map[int][]string
}

func (p prefetched) UnixSockets(pid int) ([]string, error) {
	if p.known[pid] {
		return p.socks[pid], nil
	}
	return p.System.UnixSockets(pid)
}

// claudeComm is the executable name Claude Code runs under.
const claudeComm = "claude"

func isClaude(p Process) bool {
	return filepath.Base(p.Comm) == claudeComm
}

// FindClaude returns the Claude process occupying the pane whose root
// process is panePID: the root itself when it is Claude, otherwise the
// nearest Claude descendants (a Claude started from a shell in the pane).
// Descendants of a Claude process are not considered, so a `claude -p`
// run by an agent's tool is not mistaken for the occupant. When several
// qualify, the most recently started wins. Returns nil when none does.
func FindClaude(procs []Process, panePID int) *Process {
	return FindProgram(procs, panePID, map[string]bool{claudeComm: true})
}

// FindProgram is FindClaude for any of the programs named in names, by
// the base name of their executable. The descendants of a process that
// matches are not considered.
func FindProgram(procs []Process, panePID int, names map[string]bool) *Process {
	children := make(map[int][]int, len(procs))
	byPID := make(map[int]Process, len(procs))
	for _, p := range procs {
		byPID[p.PID] = p
		if p.PID != p.PPID {
			children[p.PPID] = append(children[p.PPID], p.PID)
		}
	}
	root, ok := byPID[panePID]
	if !ok {
		return nil
	}

	var found []Process
	seen := map[int]bool{}
	queue := []Process{root}
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		if seen[p.PID] {
			continue
		}
		seen[p.PID] = true
		if names[filepath.Base(p.Comm)] {
			found = append(found, p)
			continue
		}
		for _, c := range children[p.PID] {
			queue = append(queue, byPID[c])
		}
	}
	if len(found) == 0 {
		return nil
	}
	sort.Slice(found, func(i, j int) bool {
		if !found[i].Start.Equal(found[j].Start) {
			return found[i].Start.After(found[j].Start)
		}
		return found[i].PID > found[j].PID
	})
	return &found[0]
}

// Enclosing returns the nearest Claude process that pid runs under, or nil.
// A program that Claude runs as a hook uses it to tell which Claude that is.
func Enclosing(procs []Process, pid int) *Process {
	byPID := make(map[int]Process, len(procs))
	for _, p := range procs {
		byPID[p.PID] = p
	}
	for seen := map[int]bool{}; !seen[pid]; {
		seen[pid] = true
		p, ok := byPID[pid]
		if !ok {
			return nil
		}
		if isClaude(p) {
			return &p
		}
		pid = p.PPID
	}
	return nil
}

// UnderProgram reports whether pid runs under a process whose program name
// is in names.
func UnderProgram(procs []Process, pid int, names map[string]bool) bool {
	byPID := make(map[int]Process, len(procs))
	for _, p := range procs {
		byPID[p.PID] = p
	}
	p, ok := byPID[pid]
	for seen := map[int]bool{}; ok && !seen[p.PID]; {
		seen[p.PID] = true
		if p, ok = byPID[p.PPID]; ok && names[filepath.Base(p.Comm)] {
			return true
		}
	}
	return false
}

// sessionRecord is the subset of <login>/sessions/<pid>.json read here.
type sessionRecord struct {
	PID                 int    `json:"pid"`
	SessionID           string `json:"sessionId"`
	ProcStart           string `json:"procStart"`
	Version             string `json:"version"`
	Name                string `json:"name"`
	Status              string `json:"status"`
	MessagingSocketPath string `json:"messagingSocketPath"`
}

// psTimeLayout matches `ps -o lstart` under LC_ALL=C and the session
// record's procStart, once runs of spaces are collapsed.
const psTimeLayout = "Mon Jan 2 15:04:05 2006"

// ParseStart parses a ps lstart / procStart timestamp, which is UTC
// when ps runs with TZ=UTC.
func ParseStart(s string) (time.Time, error) {
	return time.ParseInLocation(psTimeLayout, strings.Join(strings.Fields(s), " "), time.UTC)
}

// ErrNoSocket means socket inspection worked and found no open socket
// that is identifiably the process's messaging socket. A failed
// inspection is a different error: it says nothing about whether the
// session can be reached.
var ErrNoSocket = errors.New("claude process has no messaging socket open")

// Describe fills in an Occupant for a Claude process found by FindClaude.
// The login and session record are best effort: failing to read them
// leaves the display fields empty but does not stop the socket lookup.
// The socket itself is never taken on trust: it must be open in the
// process, as lsof reports it (see pickSocket).
func Describe(sys System, p Process) (*Occupant, error) {
	o := &Occupant{PID: p.PID, Start: p.Start}

	var rec *sessionRecord
	if login, ok := loginDir(sys, p.PID); ok {
		o.LoginDir = login
		rec = readRecord(sys, login, p)
	}
	if rec != nil {
		o.SessionID = rec.SessionID
		o.Name = rec.Name
		o.Status = rec.Status
		o.Version = rec.Version
	}

	socks, err := sys.UnixSockets(p.PID)
	if err != nil {
		return o, fmt.Errorf("cannot inspect sockets of claude pid %d: %w", p.PID, err)
	}
	sock, err := pickSocket(socks, rec, p.PID)
	if err != nil {
		return o, err
	}
	o.Socket = sock
	return o, nil
}

// loginDir returns the Claude login directory the process runs under:
// its CLAUDE_CONFIG_DIR, or ~/.claude when that is unset. ok is false
// when it cannot be determined.
func loginDir(sys System, pid int) (string, bool) {
	login, err := sys.Getenv(pid, "CLAUDE_CONFIG_DIR")
	if err != nil {
		return "", false
	}
	if login != "" {
		return login, true
	}
	home, err := sys.HomeDir()
	if err != nil {
		return "", false
	}
	return filepath.Join(home, ".claude"), true
}

// readRecord returns the session record for p, or nil when it is
// missing, unreadable, or belongs to an earlier process that had the
// same pid (its procStart differs from the live process's start).
func readRecord(sys System, login string, p Process) *sessionRecord {
	data, err := sys.ReadFile(filepath.Join(login, "sessions", fmt.Sprintf("%d.json", p.PID)))
	if err != nil {
		return nil
	}
	var rec sessionRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		return nil
	}
	if rec.PID != 0 && rec.PID != p.PID {
		return nil
	}
	if rec.ProcStart != "" && !p.Start.IsZero() {
		if start, err := ParseStart(rec.ProcStart); err == nil && !start.Equal(p.Start) {
			return nil
		}
	}
	return &rec
}

// pickSocket returns the messaging socket among the named unix sockets
// the process has open. It identifies the socket positively or not at
// all: the path the session record names, or, without a record naming
// one, the socket called <pid>.sock (Claude Code's naming, whatever the
// directory). Any other open socket is not the messaging socket, however
// few there are, and two candidates is an error: a wrong pick sends
// messages to some other listener.
func pickSocket(socks []string, rec *sessionRecord, pid int) (string, error) {
	want := func(s string) bool { return filepath.Base(s) == fmt.Sprintf("%d.sock", pid) }
	if rec != nil && rec.MessagingSocketPath != "" {
		want = func(s string) bool { return s == rec.MessagingSocketPath }
	}
	var found []string
	for _, s := range socks {
		if want(s) && !slices.Contains(found, s) {
			found = append(found, s)
		}
	}
	switch len(found) {
	case 0:
		return "", ErrNoSocket
	case 1:
		return found[0], nil
	}
	return "", fmt.Errorf("claude pid %d has several sockets that could be its messaging socket: %s",
		pid, strings.Join(found, ", "))
}
