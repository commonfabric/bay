package occupant

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// RealSystem reads the live machine with ps and lsof.
type RealSystem struct{}

var _ System = RealSystem{}

// psEnv pins ps output to UTC and the C locale, so lstart parses and
// compares with the session record's UTC procStart.
func psEnv() []string {
	return append(os.Environ(), "TZ=UTC", "LC_ALL=C")
}

const psTimeout = 20 * time.Second

// Processes walks the whole table with ps rather than `pgrep -P`, which
// returns nothing inside some sandboxes. ps is stopped after psTimeout. It
// runs in its own process group, so that closing the terminal of the
// program that asks does not end it.
func (RealSystem) Processes() ([]Process, error) {
	ctx, cancel := context.WithTimeout(context.Background(), psTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ps", "-A", "-o", "pid=,ppid=,lstart=,comm=")
	cmd.WaitDelay = time.Second
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Env = psEnv()
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("ps: %w", err)
	}
	return ParsePS(out), nil
}

// ParsePS parses `ps -A -o pid=,ppid=,lstart=,comm=` output. lstart is
// five fields ("Fri Nov 20 18:20:59 2026"); comm is the rest of the line
// and may contain spaces. Unparseable lines are skipped.
func ParsePS(out []byte) []Process {
	var procs []Process
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 8 {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		ppid, err2 := strconv.Atoi(f[1])
		start, err3 := ParseStart(strings.Join(f[2:7], " "))
		if err1 != nil || err2 != nil || err3 != nil {
			continue
		}
		procs = append(procs, Process{PID: pid, PPID: ppid, Start: start, Comm: strings.Join(f[7:], " ")})
	}
	return procs
}

// Executable is the path of the program file that the process pid runs,
// from the system. Process.Comm can be only the name the program was
// started by. The error is os.ErrProcessDone when the process has exited.
func (RealSystem) Executable(pid int) (string, error) {
	path, err := executable(pid)
	if err != nil && errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		return "", os.ErrProcessDone
	}
	return path, err
}

// UnixSockets lists the named unix sockets the process has open.
func (r RealSystem) UnixSockets(pid int) ([]string, error) {
	m, err := r.UnixSocketsOf([]int{pid})
	return m[pid], err
}

// UnixSocketsOf lists the named unix sockets of several processes with
// one lsof run. A process with none, or one that has exited, is absent
// from the map.
func (RealSystem) UnixSocketsOf(pids []int) (map[int][]string, error) {
	if len(pids) == 0 {
		return map[int][]string{}, nil
	}
	list := make([]string, len(pids))
	for i, p := range pids {
		list[i] = strconv.Itoa(p)
	}
	out, err := exec.Command("lsof", "-a", "-U", "-p", strings.Join(list, ","), "-F", "pn").Output()
	return lsofResult(out, err)
}

// OpenFilesOf lists the files that several processes have open, with one
// lsof run, by path. A process that has exited is absent from the map.
func (RealSystem) OpenFilesOf(pids []int) (map[int][]string, error) {
	if len(pids) == 0 {
		return map[int][]string{}, nil
	}
	list := make([]string, len(pids))
	for i, p := range pids {
		list[i] = strconv.Itoa(p)
	}
	out, err := exec.Command("lsof", "-a", "-p", strings.Join(list, ","), "-F", "pn").Output()
	return lsofResult(out, err)
}

// lsofResult interprets an lsof run. lsof exits 1, saying nothing on
// stderr, when some requested process matched nothing (no unix sockets,
// or it has exited); the output for the others is still complete. Exit 1
// with a diagnostic on stderr (a permission problem, say), or any other
// failure, is an inspection error.
func lsofResult(out []byte, err error) (map[int][]string, error) {
	if err != nil {
		var exitErr *exec.ExitError
		noMatch := errors.As(err, &exitErr) && exitErr.ExitCode() == 1 &&
			len(bytes.TrimSpace(exitErr.Stderr)) == 0
		if !noMatch {
			return nil, fmt.Errorf("lsof: %w", err)
		}
	}
	return ParseLsof(out), nil
}

// ParseLsof extracts socket paths per process from `lsof -F pn` output:
// "p<pid>" starts a process; "n/path" is a named socket; "n->0x…" is a
// peer endpoint and skipped. Linux lsof appends " type=STREAM" (or
// another socket type) to a unix socket's name; that annotation is not
// part of the path. Only the exact socket-type names are stripped, so a
// path that happens to contain " type=" is kept whole.
func ParseLsof(out []byte) map[int][]string {
	m := map[int][]string{}
	pid := 0
	for _, line := range strings.Split(string(out), "\n") {
		switch {
		case strings.HasPrefix(line, "p"):
			pid, _ = strconv.Atoi(line[1:])
		case strings.HasPrefix(line, "n/") && pid != 0:
			m[pid] = append(m[pid], linuxSocketType.ReplaceAllString(line[1:], ""))
		}
	}
	return m
}

// linuxSocketType matches the socket-type annotation Linux lsof appends.
var linuxSocketType = regexp.MustCompile(` type=(?:STREAM|DGRAM|SEQPACKET|RAW|RDM|PACKET|UNKNOWN)$`)

// Getenv reads one variable from another process's environment: from
// /proc on Linux, from `ps -E` on macOS.
func (RealSystem) Getenv(pid int, key string) (string, error) {
	if data, err := os.ReadFile(fmt.Sprintf("/proc/%d/environ", pid)); err == nil {
		for _, kv := range bytes.Split(data, []byte{0}) {
			if v, ok := strings.CutPrefix(string(kv), key+"="); ok {
				return v, nil
			}
		}
		return "", nil
	}
	cmd := exec.Command("ps", "-E", "-ww", "-o", "command=", "-p", strconv.Itoa(pid))
	cmd.Env = psEnv()
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("ps -E: %w", err)
	}
	return EnvFromPSE(out, key), nil
}

// EnvFromPSE finds key in `ps -E -o command=` output, where the
// environment follows the command's arguments, space-separated with no
// quoting. The last occurrence wins, since environment entries come
// after the arguments. A value runs up to the next " NAME=" that looks
// like another variable, so a path containing spaces survives; a value
// that itself contains " NAME=" is cut there.
func EnvFromPSE(out []byte, key string) string {
	line := strings.TrimRight(string(out), "\n")
	starts := envStartRE.FindAllStringSubmatchIndex(line, -1)
	val := ""
	for i, m := range starts {
		if line[m[2]:m[3]] != key {
			continue
		}
		end := len(line)
		if i+1 < len(starts) {
			end = starts[i+1][0]
		}
		val = line[m[1]:end]
	}
	return val
}

// envStartRE matches the start of one environment entry: start of line
// or a space, then NAME=. Group 1 is NAME.
var envStartRE = regexp.MustCompile(`(?:^| )([A-Za-z_][A-Za-z0-9_]*)=`)

func (RealSystem) ReadFile(path string) ([]byte, error) { return os.ReadFile(path) }

func (RealSystem) HomeDir() (string, error) { return os.UserHomeDir() }
