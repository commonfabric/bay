package cleanup

import (
	"flag"
	"fmt"
	"os"
	"testing"
)

// TestMain ends at once when the test binary was started with a command's
// arguments, so that it never runs the suite in place of a bay command.
func TestMain(m *testing.M) {
	flag.Parse()
	if flag.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "the test binary was started as a command: %q\n", flag.Args())
		os.Exit(2)
	}
	os.Exit(m.Run())
}
