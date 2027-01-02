package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/docket"
	"github.com/spf13/cobra"
)

func newDocketSummaryCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "summary <area>",
		Short: "Print what the summary of a docket area is written from",
		Long: `Print what an area's session writes the area's summary from: its summary
now and what changed since, the summaries of the areas directly beneath,
and where each of the area's own items stands. Nothing further down is
printed.

'docket summary <area>' runs this command, and adds the number that
'docket summary <area> --reading <number> --write' needs. With --json the
command also gives the facts that docket keeps with the summary, by which
bay later sees that it is out of date.`,
		Args:        cobra.ExactArgs(1),
		Annotations: map[string]string{noMonitorAutostartAnnotation: "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			stateDir, items, order, err := summaryItems()
			if err != nil {
				return err
			}
			area := docket.Renamed(args[0], docket.Renames(items))
			if item, ok := items[area]; !ok {
				return fmt.Errorf("docket has no item named %q", args[0])
			} else if item.Kind != "area" {
				return fmt.Errorf("only an area has a summary; %s is a %s", area, item.Kind)
			}
			// The facts are read before the text, so that a change between the
			// two makes the summary out of date.
			saw, err := docket.SummaryFactsOf(stateDir, items, order, area)
			if err != nil {
				return err
			}
			text, err := docket.SummaryReading(stateDir, items, order, area)
			if err != nil {
				return err
			}
			if !asJSON {
				fmt.Fprint(cmd.OutOrStdout(), text)
				return nil
			}
			return json.NewEncoder(cmd.OutOrStdout()).Encode(struct {
				Text string              `json:"text"`
				Saw  docket.SummaryFacts `json:"saw"`
			}{text, saw})
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the text and the facts as JSON")
	return cmd
}

func summaryItems() (stateDir string, items map[string]docket.Item, order []string, err error) {
	if stateDir, err = docket.StateDir(); err != nil {
		return "", nil, nil, err
	}
	if items, err = docket.LoadItems(stateDir); err != nil {
		return "", nil, nil, err
	}
	order, err = docket.LoadRootOrder(stateDir)
	return stateDir, items, order, err
}

// summaryTellPrefix begins the id of each message that asks for a summary,
// so that the log of messages to an area says when it was last asked.
const summaryTellPrefix = "summary-"

// summaryAsked is when the area's session was last asked for a summary, or
// zero when that is more than a day ago.
func summaryAsked(area string) time.Time {
	var last time.Time
	for _, st := range readTellLog(area) {
		if at := time.Unix(st.At, 0); strings.HasPrefix(st.ID, summaryTellPrefix) && at.After(last) {
			last = at
		}
	}
	return last
}

// summaryText is the message that asks the area's session for a summary. why
// is what changed, or "".
func summaryText(area, why string, byPerson bool) string {
	text := "The summary of " + areaLabel(area) + " is to be written."
	switch {
	case byPerson:
		text = "Mike asks on the status page for a new summary of " + areaLabel(area) + "."
	case why != "":
		text = "The summary of " + areaLabel(area) + " is out of date: " + why + "."
	}
	return text + " Run docket summary " + area + " and do what it says at its end."
}

// askSummary asks the area's session for a new summary at the person's word,
// and starts it when none runs.
func askSummary(area string) tellResult {
	if !ownData(config.DefaultPaths().ManifestFile) {
		return tellResult{Note: "no new summary was asked for: bay or docket uses a copy of your data here"}
	}
	r, err := runTell(realAreaTeller(), area, summaryText(area, "", true), fromDocket, summaryTellPrefix+newTellID())
	if err != nil {
		return tellResult{Note: "no new summary was asked for: " + err.Error()}
	}
	r.Note = "a new summary: " + r.Note
	return r
}

// summarizer has the sessions of areas write their summaries.
type summarizer struct {
	due  func() ([]docket.SummaryDue, error)
	live func(area string) (bool, error)
	// room returns why no session can be started now, or nil. started notes
	// that one is started.
	room    func() error
	started func(area string) error
	ask     func(area, text string) error
}

// run asks for the first summary that is due and whose area has a session or
// can be given one, and for no other.
func (s summarizer) run() error {
	due, err := s.due()
	errs := []error{err}
	var noStart error
	asked := false
	for _, d := range due {
		live, err := s.live(d.Area)
		if err != nil {
			errs = append(errs, fmt.Errorf("the summary of %s: %w", d.Area, err))
			continue
		}
		if !live {
			if !asked {
				asked, noStart = true, s.room()
			}
			if noStart != nil {
				continue
			}
			if err := s.started(d.Area); err != nil {
				errs = append(errs, err)
				break
			}
		}
		if err := s.ask(d.Area, summaryText(d.Area, d.Why, false)); err != nil {
			errs = append(errs, fmt.Errorf("the summary of %s: %w", d.Area, err))
		}
		break
	}
	if noStart != nil {
		errs = append(errs, fmt.Errorf("no area's session is started for a summary now: %w", noStart))
	}
	return errors.Join(errs...)
}

// runSummaries asks for one summary that is out of date, as part of a run of
// the worker that has told no area's session yet.
func runSummaries(a attender) error {
	return summarizer{
		due: func() ([]docket.SummaryDue, error) {
			stateDir, items, order, err := summaryItems()
			if err != nil {
				return nil, err
			}
			asked := map[string]time.Time{}
			for name, item := range items {
				if at := summaryAsked(name); item.Kind == "area" && !at.IsZero() {
					asked[name] = at
				}
			}
			return docket.SummariesDue(stateDir, items, order, asked, a.now)
		},
		live:    a.live,
		room:    a.roomToStart,
		started: a.noteStarted,
		ask: func(area, text string) error {
			r, err := runTell(realAreaTeller(), area, text, fromDocket, summaryTellPrefix+newTellID())
			if err == nil && !r.OK {
				err = errors.New(r.Note)
			}
			return err
		},
	}.run()
}
