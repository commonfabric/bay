package manifest

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
)

// The record is bay's record of its docks and bays, kept as one folder of
// small JSON files beside where manifest.json was:
//
//	record/schema.json                  what each file and field means
//	record/whole.json                   the order of the docks; the describe status
//	record/docks/<dock>/dock.json       the dock, its panes, the queue of closed panes
//	record/docks/<dock>/bays/<id>.json  one bay with no docket item, and its panes and windows
//	(docket's items)/<item>/tabs/       the bays that have an item; see tabs.go
//	record/docks/<dock>/state.json      what holds only while things run
//	record/docks/<dock>/closed.json     the dock's closed bays; see closed_tabs.go
//	record/locks/                       the locks
//
// dock.json and the bay files hold the facts that stay true across a
// restart. state.json holds the rest: tmux ids, process ids, the times of
// the last checks, and the state of prepare steps. In memory the record is
// a Manifest, the same as manifest.json gave.

// RecordFormat is the version of the record's file format.
const RecordFormat = 1

// RecordDir is the name of the record's folder in bay's data folder.
const RecordDir = "record"

type recordWhole struct {
	Format   int             `json:"format"`
	ID       string          `json:"id,omitempty"`    // the record's id, which its files in docket's items give
	Items    string          `json:"items,omitempty"` // docket's items folder, relative to the record's; "" while no bay's file is there
	Docks    []string        `json:"docks"`
	Describe *DescribeStatus `json:"describe_status,omitempty"`
}

type recordDock struct {
	Format               int                 `json:"format"`
	Name                 string              `json:"name"`
	Path                 string              `json:"path,omitempty"`
	WorktreeDir          string              `json:"worktree_dir,omitempty"`
	Agent                string              `json:"agent,omitempty"`
	AgentArgs            map[string][]string `json:"agent_args,omitempty"`
	Terminal             *recordApp          `json:"terminal,omitempty"`
	TrustPromptDismissed bool                `json:"trust_prompt_dismissed,omitempty"`
	Panes                []recordPane        `json:"panes,omitempty"`
	Windows              []recordWindow      `json:"windows,omitempty"`
	Bays                 []string            `json:"bays"`
	ClosedPanes          []ClosedEntry       `json:"closed_panes,omitempty"`
}

type recordBay struct {
	Format            int                `json:"format"`
	ID                string             `json:"id"`
	Dock              string             `json:"dock,omitempty"`   // in an item's folder only
	Record            string             `json:"record,omitempty"` // in an item's folder only
	Name              string             `json:"name"`
	Type              BayType            `json:"type"`
	Path              string             `json:"path,omitempty"`
	Description       string             `json:"description,omitempty"`
	DescriptionSource string             `json:"description_source,omitempty"`
	Item              string             `json:"item,omitempty"`
	ItemSince         int64              `json:"item_since,omitempty"`
	Role              string             `json:"role,omitempty"`
	State             string             `json:"state,omitempty"`
	Worktree          *recordBranch      `json:"worktree,omitempty"`
	PendingCloseAt    int64              `json:"pending_close_at,omitempty"`
	CloseBlocked      *CloseBlock        `json:"close_blocked,omitempty"`
	ClosingSince      int64              `json:"closing_since,omitempty"`
	RemovingSince     int64              `json:"removing_since,omitempty"`
	Kept              bool               `json:"kept,omitempty"`
	KeptHolds         string             `json:"kept_holds,omitempty"`
	Saved             string             `json:"saved,omitempty"`
	Left              []LeftConversation `json:"left,omitempty"`
	StoppedLead       *StoppedLead       `json:"stopped_lead,omitempty"`
	Panes             []recordPane       `json:"panes"`
	Windows           []recordWindow     `json:"windows,omitempty"`
}

type recordBranch struct {
	Branch string `json:"branch"`
	PR     string `json:"pr,omitempty"`
	Merged bool   `json:"merged,omitempty"`
}

type recordPane struct {
	ID           int            `json:"id"`
	Name         string         `json:"name"`
	Type         SurfaceType    `json:"type"`
	Backend      SurfaceBackend `json:"backend"`
	Agent        *string        `json:"agent,omitempty"`
	Account      string         `json:"account,omitempty"`
	Lead         string         `json:"lead,omitempty"`
	Command      *string        `json:"command,omitempty"`
	Conversation *Conversation  `json:"conversation,omitempty"`
	CarriedOn    *CarriedOn     `json:"carried_on,omitempty"`
	CarriedAt    int64          `json:"carried_at,omitempty"`
	CarriedLimit int64          `json:"carried_limit,omitempty"`
	State        string         `json:"state,omitempty"`
	App          *recordApp     `json:"app,omitempty"`
}

type recordApp struct {
	Command  string `json:"command"`
	BundleID string `json:"bundle_id,omitempty"`
}

// recordWindow is one tmux window: its number among the bay's windows,
// and its panes as a tree of splits.
type recordWindow struct {
	Group  int           `json:"group"`
	Layout []recordSplit `json:"layout"`
}

// recordSplit is a pane of a window, and the panes split from it. Dir is
// how the pane was split from the one above it in the tree: "h" or "v".
// From names the pane it was split from when that pane is not above it.
type recordSplit struct {
	Pane   int           `json:"pane"`
	Dir    string        `json:"dir,omitempty"`
	From   int           `json:"from,omitempty"`
	Splits []recordSplit `json:"splits,omitempty"`
}

type recordState struct {
	Format      int                        `json:"format"`
	SessionID   string                     `json:"session_id,omitempty"`
	TerminalPID int                        `json:"terminal_pid,omitempty"`
	Panes       map[string]recordPaneState `json:"panes,omitempty"`
	Bays        map[string]recordBayState  `json:"bays,omitempty"`
}

type recordBayState struct {
	// ItemFolder is the folder, in docket's items, where the bay's file
	// was when this was written. A reader looks there first.
	ItemFolder string `json:"item_folder,omitempty"`

	LastFocused             int                        `json:"last_focused,omitempty"`
	LastActive              int64                      `json:"last_active,omitempty"`
	PRCheckedAt             int64                      `json:"pr_checked_at,omitempty"`
	DescriptionSummarizedAt int64                      `json:"description_summarized_at,omitempty"`
	DescriptionInputHash    string                     `json:"description_input_hash,omitempty"`
	DescriptionStableStreak int                        `json:"description_stable_streak,omitempty"`
	Prepare                 []PrepareStep              `json:"prepare,omitempty"`
	PendingSurfaces         []PendingLaunch            `json:"pending_surfaces,omitempty"`
	Panes                   map[string]recordPaneState `json:"panes,omitempty"`
}

type recordPaneState struct {
	PaneID   string `json:"pane_id,omitempty"`
	WindowID string `json:"window_id,omitempty"`
	AppPID   int    `json:"app_pid,omitempty"`
}

func (s recordBayState) empty() bool {
	return s.LastFocused == 0 && s.LastActive == 0 && s.PRCheckedAt == 0 && s.DescriptionSummarizedAt == 0 &&
		s.DescriptionInputHash == "" && s.DescriptionStableStreak == 0 && len(s.Prepare) == 0 &&
		len(s.PendingSurfaces) == 0 && len(s.Panes) == 0
}

type recordClosed struct {
	Format int         `json:"format"`
	Bays   []closedBay `json:"bays"`
}

// recordFiles is a set of the record's files, by path in the record's
// folder, and their contents.
type recordFiles map[string][]byte

func dockDir(dock string) string { return filepath.Join("docks", dock) }

func dockFile(dock string) string  { return filepath.Join(dockDir(dock), "dock.json") }
func stateFile(dock string) string { return filepath.Join(dockDir(dock), "state.json") }
func closedFile(dock string) string {
	return filepath.Join(dockDir(dock), "closed.json")
}
func bayFile(dock, id string) string { return filepath.Join(dockDir(dock), "bays", id+".json") }

const wholeFile = "whole.json"

// encodeRecord gives the files that hold m's open docks. Each file ends
// in a newline.
func encodeRecord(m *Manifest) (recordFiles, error) {
	files := recordFiles{}
	whole := recordWhole{Format: RecordFormat, Docks: []string{}, Describe: m.Describe}
	for i := range m.Docks {
		whole.Docks = append(whole.Docks, m.Docks[i].Name)
		if err := encodeDock(&m.Docks[i], files); err != nil {
			return nil, err
		}
	}
	if err := put(files, wholeFile, whole); err != nil {
		return nil, err
	}
	return files, nil
}

// encodeDock adds the files of one open dock to files.
func encodeDock(d *Dock, files recordFiles) error {
	if err := checkFileName("dock", d.Name); err != nil {
		return err
	}
	rd := recordDock{
		Format: RecordFormat, Name: d.Name, Path: d.Path, WorktreeDir: d.WorktreeDir,
		Agent: d.Agent, AgentArgs: d.AgentArgs, TrustPromptDismissed: d.TrustPromptDismissed,
		Bays: []string{}, ClosedPanes: d.ClosedEntries,
	}
	st := recordState{Format: RecordFormat, SessionID: d.SessionID}
	if d.Host != nil {
		rd.Terminal = &recordApp{Command: d.Host.AppCommand, BundleID: d.Host.BundleID}
		st.TerminalPID = d.Host.PID
	}
	var err error
	var paneState map[string]recordPaneState
	rd.Panes, rd.Windows, paneState, err = encodePanes(d.Surfaces)
	if err != nil {
		return fmt.Errorf("dock %s: %w", d.Name, err)
	}
	st.Panes = paneState
	seen := map[string]bool{}
	for j := range d.Bays {
		b := &d.Bays[j]
		if err := checkFileName("bay id", b.ID); err != nil {
			return fmt.Errorf("dock %s: %w", d.Name, err)
		}
		if seen[b.ID] {
			return fmt.Errorf("dock %s has two bays with id %s", d.Name, b.ID)
		}
		seen[b.ID] = true
		rb, bs, err := encodeBay(b)
		if err != nil {
			return fmt.Errorf("bay %s/%s: %w", d.Name, b.ID, err)
		}
		rd.Bays = append(rd.Bays, b.ID)
		if !bs.empty() {
			if st.Bays == nil {
				st.Bays = map[string]recordBayState{}
			}
			st.Bays[b.ID] = bs
		}
		if err := put(files, bayFile(d.Name, b.ID), rb); err != nil {
			return err
		}
	}
	if err := put(files, dockFile(d.Name), rd); err != nil {
		return err
	}
	return put(files, stateFile(d.Name), st)
}

func encodeBay(b *Bay) (recordBay, recordBayState, error) {
	rb := recordBay{
		Format: RecordFormat, ID: b.ID, Name: b.Name, Type: b.Type, Path: b.Path,
		Description: b.Description, DescriptionSource: b.DescriptionSource,
		Item: b.Item, ItemSince: b.ItemSince, Role: b.Role, State: b.State,
		PendingCloseAt: b.PendingCloseAt, CloseBlocked: b.CloseBlocked, StoppedLead: b.StoppedLead,
		ClosingSince: b.ClosingSince, RemovingSince: b.RemovingSince,
		Kept: b.Kept, KeptHolds: b.KeptHolds, Saved: b.Saved, Left: b.Left,
	}
	bs := recordBayState{
		LastFocused: b.LastFocused, LastActive: b.LastActive,
		DescriptionSummarizedAt: b.DescriptionSummarizedAt, DescriptionInputHash: b.DescriptionInputHash,
		DescriptionStableStreak: b.DescriptionStableStreak,
	}
	if len(b.Prepare) > 0 {
		bs.Prepare = b.Prepare
	}
	if len(b.PendingSurfaces) > 0 {
		bs.PendingSurfaces = b.PendingSurfaces
	}
	if w := b.Worktree; w != nil {
		rb.Worktree = &recordBranch{Branch: w.Branch, PR: w.PR, Merged: w.Merged}
		bs.PRCheckedAt = w.PRCheckedAt
	}
	var err error
	rb.Panes, rb.Windows, bs.Panes, err = encodePanes(b.Surfaces)
	if rb.Panes == nil {
		rb.Panes = []recordPane{}
	}
	return rb, bs, err
}

// encodePanes splits surfaces into their lasting facts, their windows as
// trees of splits, and their tmux and process ids, by surface id.
func encodePanes(surfaces []Surface) ([]recordPane, []recordWindow, map[string]recordPaneState, error) {
	var panes []recordPane
	var state map[string]recordPaneState
	var groups []int
	inGroup := map[int][]int{} // group -> indices into surfaces
	ids := map[int]bool{}
	for i := range surfaces {
		s := &surfaces[i]
		if ids[s.ID] {
			return nil, nil, nil, fmt.Errorf("two panes have id %d", s.ID)
		}
		ids[s.ID] = true
		p := recordPane{
			ID: s.ID, Name: s.Name, Type: s.Type, Backend: s.Backend, Agent: s.Agent,
			Account: s.Account, Lead: s.Lead, Command: s.Command, Conversation: s.Conversation, State: s.State,
			CarriedOn: s.CarriedOn, CarriedAt: s.CarriedAt, CarriedLimit: s.CarriedLimit,
		}
		var ps recordPaneState
		if s.GUI != nil {
			p.App = &recordApp{Command: s.GUI.AppCommand, BundleID: s.GUI.BundleID}
			ps.AppPID = s.GUI.PID
		}
		if t := s.Tmux; t != nil {
			ps.PaneID, ps.WindowID = t.PaneID, t.WindowID
			if _, ok := inGroup[t.LayoutGroup]; !ok {
				groups = append(groups, t.LayoutGroup)
			}
			inGroup[t.LayoutGroup] = append(inGroup[t.LayoutGroup], i)
		}
		if ps != (recordPaneState{}) {
			if state == nil {
				state = map[string]recordPaneState{}
			}
			state[strconv.Itoa(s.ID)] = ps
		}
		panes = append(panes, p)
	}
	var windows []recordWindow
	for _, g := range groups {
		layout, err := splitTree(surfaces, inGroup[g])
		if err != nil {
			return nil, nil, nil, fmt.Errorf("window %d: %w", g, err)
		}
		windows = append(windows, recordWindow{Group: g, Layout: layout})
	}
	return panes, windows, state, nil
}

// splitTree arranges the surfaces at the given indices, all of one window,
// as trees of splits: each pane below the pane it was split from.
func splitTree(surfaces []Surface, members []int) ([]recordSplit, error) {
	here := map[int]bool{}
	for _, i := range members {
		here[surfaces[i].ID] = true
	}
	placed := 0
	var build func(i int) recordSplit
	build = func(i int) recordSplit {
		placed++
		s := &surfaces[i]
		node := recordSplit{Pane: s.ID, Dir: s.Tmux.SplitDir}
		for _, j := range members {
			c := &surfaces[j]
			if j != i && c.Tmux.SplitFrom == s.ID && c.Tmux.SplitFrom != c.ID {
				node.Splits = append(node.Splits, build(j))
			}
		}
		return node
	}
	var roots []recordSplit
	for _, i := range members {
		t := surfaces[i].Tmux
		if t.SplitFrom == 0 || !here[t.SplitFrom] || t.SplitFrom == surfaces[i].ID {
			root := build(i)
			root.From = t.SplitFrom
			roots = append(roots, root)
		}
	}
	if placed != len(members) {
		return nil, fmt.Errorf("its panes' splits form a loop")
	}
	return roots, nil
}

// decodeRecord builds a Manifest from the files of its open docks. tabs
// holds the bays that have their file in an item's folder, by the path
// that bayFile gives; each counts before a file at that path.
func decodeRecord(files recordFiles, tabs map[string]recordBay) (*Manifest, error) {
	m := New()
	var whole recordWhole
	if err := get(files, wholeFile, &whole); err != nil {
		return nil, err
	}
	m.Describe = whole.Describe
	for _, name := range whole.Docks {
		d, err := decodeDock(files, tabs, name)
		if err != nil {
			return nil, err
		}
		if d != nil {
			m.Docks = append(m.Docks, *d)
		}
	}
	ensureV7Defaults(m)
	return m, nil
}

// decodeDock reads one open dock from files.
func decodeDock(files recordFiles, tabs map[string]recordBay, name string) (*Dock, error) {
	var rd recordDock
	if err := get(files, dockFile(name), &rd); err != nil {
		return nil, err
	}
	var st recordState
	if _, ok := files[stateFile(name)]; ok {
		if err := get(files, stateFile(name), &st); err != nil {
			return nil, err
		}
	}
	d := &Dock{
		Name: rd.Name, Path: rd.Path, WorktreeDir: rd.WorktreeDir, Agent: rd.Agent,
		AgentArgs: rd.AgentArgs, TrustPromptDismissed: rd.TrustPromptDismissed,
		SessionID: st.SessionID, ClosedEntries: rd.ClosedPanes, Bays: []Bay{},
	}
	if rd.Name != name {
		return nil, fmt.Errorf("%s names dock %q", dockFile(name), rd.Name)
	}
	if rd.Terminal != nil {
		d.Host = &GUIAttrs{AppCommand: rd.Terminal.Command, BundleID: rd.Terminal.BundleID, PID: st.TerminalPID}
	}
	var err error
	if d.Surfaces, err = decodePanes(rd.Panes, rd.Windows, st.Panes); err != nil {
		return nil, fmt.Errorf("%s: %w", dockFile(name), err)
	}
	for _, id := range rd.Bays {
		rb, ok := tabs[bayFile(name, id)]
		if !ok {
			if err := get(files, bayFile(name, id), &rb); err != nil {
				return nil, err
			}
		}
		b, err := decodeBay(rb, st.Bays[id])
		if err != nil {
			return nil, fmt.Errorf("%s: %w", bayFile(name, id), err)
		}
		d.Bays = append(d.Bays, b)
	}
	return d, nil
}

func decodeBay(rb recordBay, bs recordBayState) (Bay, error) {
	b := Bay{
		ID: rb.ID, Name: rb.Name, Type: rb.Type, Path: rb.Path,
		Description: rb.Description, DescriptionSource: rb.DescriptionSource,
		Item: rb.Item, ItemSince: rb.ItemSince, Role: rb.Role, State: rb.State,
		DescriptionSummarizedAt: bs.DescriptionSummarizedAt, DescriptionInputHash: bs.DescriptionInputHash,
		DescriptionStableStreak: bs.DescriptionStableStreak,
		LastFocused:             bs.LastFocused, LastActive: bs.LastActive,
		PendingCloseAt: rb.PendingCloseAt, CloseBlocked: rb.CloseBlocked, StoppedLead: rb.StoppedLead,
		ClosingSince: rb.ClosingSince, RemovingSince: rb.RemovingSince,
		Kept: rb.Kept, KeptHolds: rb.KeptHolds, Saved: rb.Saved, Left: rb.Left,
		Prepare: bs.Prepare, PendingSurfaces: bs.PendingSurfaces,
	}
	if w := rb.Worktree; w != nil {
		b.Worktree = &WorktreeAttrs{Branch: w.Branch, PR: w.PR, Merged: w.Merged, PRCheckedAt: bs.PRCheckedAt}
	}
	var err error
	b.Surfaces, err = decodePanes(rb.Panes, rb.Windows, bs.Panes)
	if b.Surfaces == nil {
		b.Surfaces = []Surface{}
	}
	return b, err
}

func decodePanes(panes []recordPane, windows []recordWindow, state map[string]recordPaneState) ([]Surface, error) {
	tmux := map[int]*TmuxAttrs{}
	var walk func(group, from int, nodes []recordSplit) error
	walk = func(group, from int, nodes []recordSplit) error {
		for _, n := range nodes {
			if _, dup := tmux[n.Pane]; dup {
				return fmt.Errorf("pane %d is in a window twice", n.Pane)
			}
			parent := from
			if parent == 0 {
				parent = n.From
			}
			tmux[n.Pane] = &TmuxAttrs{LayoutGroup: group, SplitFrom: parent, SplitDir: n.Dir}
			if err := walk(group, n.Pane, n.Splits); err != nil {
				return err
			}
		}
		return nil
	}
	for _, w := range windows {
		if err := walk(w.Group, 0, w.Layout); err != nil {
			return nil, err
		}
	}
	var out []Surface
	for _, p := range panes {
		s := Surface{
			ID: p.ID, Name: p.Name, Type: p.Type, Backend: p.Backend, Agent: p.Agent,
			Account: p.Account, Lead: p.Lead, Command: p.Command, Conversation: p.Conversation, State: p.State,
			CarriedOn: p.CarriedOn, CarriedAt: p.CarriedAt, CarriedLimit: p.CarriedLimit,
		}
		ps := state[strconv.Itoa(p.ID)]
		if p.App != nil {
			s.GUI = &GUIAttrs{AppCommand: p.App.Command, BundleID: p.App.BundleID, PID: ps.AppPID}
		}
		if t, ok := tmux[p.ID]; ok {
			t.PaneID, t.WindowID = ps.PaneID, ps.WindowID
			s.Tmux = t
			delete(tmux, p.ID)
		}
		out = append(out, s)
	}
	if len(tmux) > 0 {
		missing := make([]int, 0, len(tmux))
		for id := range tmux {
			missing = append(missing, id)
		}
		slices.Sort(missing)
		return nil, fmt.Errorf("a window names pane %d, which is not among the panes", missing[0])
	}
	return out, nil
}

// checkFileName refuses a name that cannot be a file's name in the
// record's folder.
func checkFileName(what, name string) error {
	if name == "" || name == "." || name == ".." || filepath.Base(name) != name || name[0] == '.' {
		return fmt.Errorf("%s %q cannot name a file of the record", what, name)
	}
	return nil
}

func put(files recordFiles, path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding %s: %w", path, err)
	}
	files[path] = append(data, '\n')
	return nil
}

// errNoFile means that a file of the record names another that is not
// there.
var errNoFile = errors.New("the record has no such file")

// get decodes the file at path into v, a pointer to a struct with the
// field Format.
func get(files recordFiles, path string, v any) error {
	data, ok := files[path]
	if !ok {
		return fmt.Errorf("%w: %s", errNoFile, path)
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("reading %s: %w", path, err)
	}
	return checkFormat(path, int(reflect.ValueOf(v).Elem().FieldByName("Format").Int()))
}

// checkFormat refuses a file of a newer format than this bay reads.
func checkFormat(path string, format int) error {
	if format > tabsFormat {
		return fmt.Errorf("%s is in a newer record format (%d) than this bay reads (%d); install a newer bay", path, format, tabsFormat)
	}
	return nil
}
