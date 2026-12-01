package cli

import "os"

// selfProgram returns the path of the program to start for a further bay
// command. Tests replace it, since their own program is the test binary.
var selfProgram = os.Executable
