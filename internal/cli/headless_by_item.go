package cli

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/headless"
)

// itemRounds is a line of ls --by-item, as --json gives it.
type itemRounds struct {
	headless.Summary
	PRs []string `json:"prs"`
}

// pullRequest matches an item's link to a pull request, such as
// commonfabric/bay#12.
var pullRequest = regexp.MustCompile(`^[\w./-]+#\d+$`)

// printByItem prints the rounds added up by item. The items' names now and
// their PRs come from docket. Without docket, the names are as the rounds
// recorded them and there are no PRs.
func printByItem(out io.Writer, records []headless.Record, asJSON bool) error {
	items := map[string]docket.Item{}
	if dir, err := docket.StateDir(); err == nil {
		if loaded, _, err := docket.LoadReadableItems(dir); err == nil {
			items = loaded
		}
	}
	renames := docket.Renames(items)
	summaries, err := headless.Summarize(records, func(name string) string { return docket.Renamed(name, renames) })
	if err != nil {
		return err
	}
	rows := []itemRounds{}
	for _, s := range summaries {
		row := itemRounds{s, []string{}}
		for _, link := range items[s.Item].Links {
			if pullRequest.MatchString(link) {
				row.PRs = append(row.PRs, link)
			}
		}
		rows = append(rows, row)
	}
	if asJSON {
		return json.NewEncoder(out).Encode(rows)
	}
	table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "ITEM\tLEAD\tHELPERS\tROUNDS\tCORRECTIONS\tNO RESULT\tTIME\tINPUT\tCACHED\tOUTPUT\tPRS")
	for _, r := range rows {
		var helpers []string
		for _, h := range r.Helpers {
			helpers = append(helpers, h.Agent+" ("+h.Role+")")
		}
		rounds := fmt.Sprint(r.Rounds)
		if r.Unfinished > 0 {
			rounds += fmt.Sprintf(" (%d not finished)", r.Unfinished)
		}
		output := tokenCount(r.Tokens.Output)
		if r.NoTokens > 0 {
			output += fmt.Sprintf(" (%d not reported)", r.NoTokens)
		}
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%d\t%d\t%s\t%s\t%s\t%s\t%s\n",
			cmp.Or(r.Item, "-"), cmp.Or(r.Lead, "-"), strings.Join(helpers, ", "), rounds, r.Corrections, r.NoResult,
			time.Duration(r.Seconds)*time.Second, tokenCount(r.Tokens.Input), tokenCount(r.Tokens.CachedInput), output,
			cmp.Or(strings.Join(r.PRs, ", "), "-"))
	}
	return table.Flush()
}

// tokenCount is a number of tokens in the unit that suits it.
func tokenCount(n int64) string {
	switch {
	case n >= 999_950:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	}
	return fmt.Sprint(n)
}
