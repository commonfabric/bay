package cli

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/commonfabric/bay/internal/describe"
	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/docketcheck"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/transcript"
	"github.com/spf13/cobra"
)

// docketCheckParallel is how many bays are checked at once.
const docketCheckParallel = 4

func newDocketCheckCmd() *cobra.Command {
	var show, force bool
	cmd := &cobra.Command{
		Use:   "check [dock/bay...]",
		Short: "Compare each bay's agent session with its docket entries and report differences",
		Long: `Compare what each bay's agent session says with the docket entries for that
bay, and report where they differ: a question the agent's latest reply asks
that docket does not record, an open entry the person answered in the
session, and an open entry the session shows no longer needs an answer.

The comparison is made by the describe command's model, so a finding can be
wrong; each one quotes the session as its evidence. The check never changes
docket. Reports are kept, and a bay whose session and entries are unchanged
since its last check is not asked about again.

With no bays named, every bay that has docket entries or works on an open
docket item is checked.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			eng, err := newEngine()
			if err != nil {
				return err
			}
			p := bayPaths()
			checker := docketcheck.Checker{
				Dir:       filepath.Join(p.DataDir, "docket-check"),
				Summarize: describe.CommandSummarizer(eng.Config).Summarize,
				Gather: func(cwd string) transcript.Conversation {
					return transcript.Reader{ClaudeRoots: transcript.ClaudeLoginRoots()}.Gather(cwd)
				},
			}
			out := cmd.OutOrStdout()
			if show {
				reports, err := checker.LoadAll()
				if err != nil {
					return err
				}
				if len(args) > 0 {
					reports = slices.DeleteFunc(reports, func(r docketcheck.Report) bool { return !slices.Contains(args, r.Bay) })
				}
				printDocketChecks(out, reports, nil)
				return nil
			}
			stateDir, err := docket.StateDir()
			if err != nil {
				return err
			}
			items, err := docket.LoadItems(stateDir)
			if err != nil {
				return err
			}
			m, err := manifest.Load(p.ManifestFile)
			if err != nil {
				return err
			}
			bays, err := docketCheckBays(m, items, args)
			if err != nil {
				return err
			}
			reports := make([]docketcheck.Report, len(bays))
			failed := make([]string, len(bays))
			var wg sync.WaitGroup
			slots := make(chan struct{}, docketCheckParallel)
			for i, b := range bays {
				wg.Add(1)
				go func() {
					defer wg.Done()
					slots <- struct{}{}
					defer func() { <-slots }()
					ctx, cancel := context.WithTimeout(cmd.Context(), 2*time.Minute)
					defer cancel()
					r, _, err := checker.Check(ctx, b.ref, b.path, b.linked, items, force)
					if err != nil {
						failed[i] = fmt.Sprintf("%s: %v", b.ref, err)
						return
					}
					reports[i] = r
				}()
			}
			wg.Wait()
			var done []docketcheck.Report
			var errs []string
			for i := range bays {
				if failed[i] != "" {
					errs = append(errs, failed[i])
				} else {
					done = append(done, reports[i])
				}
			}
			printDocketChecks(out, done, errs)
			return nil
		},
	}
	cmd.Flags().BoolVar(&show, "show", false, "print the kept reports without checking again")
	cmd.Flags().BoolVar(&force, "force", false, "check again even when nothing changed since the last check")
	return cmd
}

type docketCheckBay struct {
	ref, path string
	linked    []string
}

// docketCheckBays lists the bays to check: those named, or else every bay
// with a worktree that has docket entries or works on an open docket item.
func docketCheckBays(m *manifest.Manifest, items map[string]docket.Item, named []string) ([]docketCheckBay, error) {
	wanted := map[string]bool{}
	for _, item := range items {
		for _, q := range item.Questions {
			if q.Bay != "" {
				wanted[q.Bay] = true
			}
		}
		if item.Status == "open" {
			for _, ref := range item.BayRefs() {
				wanted[ref] = true
			}
		}
	}
	var out []docketCheckBay
	found := map[string]bool{}
	for _, dock := range m.Docks {
		for _, bay := range dock.Bays {
			ref := dock.Name + "/" + bay.ID
			if bay.Path == "" || bay.ID == manifest.HomeBayID || bay.Type == manifest.BayTypeHome {
				continue
			}
			var linked []string
			if bay.Item != "" {
				if item, ok := items[bay.Item]; ok && item.Status == "open" {
					linked = append(linked, bay.Item)
				}
			}
			if len(named) > 0 {
				if !slices.Contains(named, ref) {
					continue
				}
			} else if !wanted[ref] && len(linked) == 0 {
				continue
			}
			found[ref] = true
			out = append(out, docketCheckBay{ref: ref, path: bay.Path, linked: linked})
		}
	}
	for _, ref := range named {
		if !found[ref] {
			return nil, fmt.Errorf("no bay %s with a worktree", ref)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ref < out[j].ref })
	return out, nil
}

// printDocketChecks prints each bay's differences, then the bays with none
// and the bays whose check failed.
func printDocketChecks(w io.Writer, reports []docketcheck.Report, errs []string) {
	var quiet []string
	for _, r := range reports {
		if len(r.Findings) == 0 {
			quiet = append(quiet, r.Bay)
			continue
		}
		fmt.Fprintf(w, "%s  (checked %s)\n", r.Bay, r.CheckedAt.Local().Format("2006-01-02 15:04"))
		for _, f := range r.Findings {
			switch f.Kind {
			case docketcheck.Missing:
				fmt.Fprintf(w, "  not in docket: %s\n", f.Text)
			case docketcheck.Answered:
				fmt.Fprintf(w, "  answered in the session: %s\n", f.Entry)
			case docketcheck.Settled:
				fmt.Fprintf(w, "  no longer needs an answer: %s\n", f.Entry)
			}
			fmt.Fprintf(w, "      %q\n", f.Evidence)
		}
		fmt.Fprintln(w)
	}
	if len(quiet) > 0 {
		fmt.Fprintf(w, "No differences: %s\n", strings.Join(quiet, ", "))
	}
	for _, e := range errs {
		fmt.Fprintf(w, "Not checked: %s\n", e)
	}
	if len(reports) == 0 && len(errs) == 0 {
		fmt.Fprintln(w, "No bays to check.")
	}
}
