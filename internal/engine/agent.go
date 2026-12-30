package engine

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/manifest"
)

func (e *Engine) validateAgentName(agentName string) error {
	if agentName == "" {
		return fmt.Errorf("agent name is required")
	}
	info, ok := e.Config.ResolveAgent(agentName)
	if !ok {
		return fmt.Errorf("unknown agent %q", agentName)
	}
	if strings.TrimSpace(info.Command) == "" {
		return fmt.Errorf("agent %q has no command configured", agentName)
	}
	return nil
}

// DefaultAgent returns the effective default agent for a dock, or "" if none.
func (e *Engine) DefaultAgent(dockName string) string {
	m, err := e.LoadManifest()
	if err != nil {
		return ""
	}
	return e.resolvedDockAgent(dockName, m)
}

func (e *Engine) resolveBayAgent(dockName string, m *manifest.Manifest, requested string, requireAgent bool) (string, error) {
	if requested != "" {
		if err := e.validateAgentName(requested); err != nil {
			return "", err
		}
		return requested, nil
	}

	agentName := e.resolvedDockAgent(dockName, m)
	if agentName == "" {
		if requireAgent {
			return "", fmt.Errorf("dock %q has no default agent configured", dockName)
		}
		return "", nil
	}
	if err := e.validateAgentName(agentName); err != nil {
		return "", err
	}
	return agentName, nil
}

// buildAgentCommand assembles the agent launch command. When resume is
// true, the agent's configured resume_args are spliced in (e.g.
// "--continue" for Claude Code) so the prior session is picked up;
// used by recovery and undo-close. launchArgs are dropped on resume:
// they carry session-start flags like --model, and replaying those
// would override state the resumed session restores itself (Claude
// keeps a resumed session on its own last-selected model). prompt, when
// given, is always quoted so the shell expands nothing in it, preceded
// by the agent's prompt flag when it needs one (such as
// --prompt-interactive for agy).
func (e *Engine) buildAgentCommand(agentName string, agentArgs, launchArgs []string, prompt string, resume bool) (string, error) {
	if err := e.validateAgentName(agentName); err != nil {
		return "", err
	}
	info, _ := e.Config.ResolveAgent(agentName)
	parts := []string{info.Command}
	if resume && info.ResumeArgs != "" {
		parts = append(parts, strings.Fields(info.ResumeArgs)...)
	}
	parts = append(parts, quoteArgs(agentArgs)...)
	if !resume {
		parts = append(parts, quoteArgs(launchArgs)...)
	}
	if prompt != "" {
		if flag, ok := e.promptArg(agentName); ok && flag != "" {
			parts = append(parts, flag)
		}
		parts = append(parts, shellQuoteAlways(prompt))
	}
	return strings.Join(parts, " "), nil
}

// buildResumeCommand returns the command that starts agentName with
// resumeArgs, which name the conversation to resume, in place of its
// configured resume_args.
func (e *Engine) buildResumeCommand(agentName string, agentArgs, resumeArgs []string) (string, error) {
	if err := e.validateAgentName(agentName); err != nil {
		return "", err
	}
	info, _ := e.Config.ResolveAgent(agentName)
	parts := append([]string{info.Command}, quoteArgs(resumeArgs)...)
	parts = append(parts, quoteArgs(agentArgs)...)
	return strings.Join(parts, " "), nil
}

// agentEnv returns the agent's configured environment as KEY=VALUE
// strings, sorted by key. Sorting keeps the tmux command line and the
// typed resume prefix byte-identical across runs — Go map iteration
// order is randomized, so without it two otherwise-identical launches
// would differ and assertions on them would flake.
//
// Values are expanded with config.ExpandPath so a leading ~ works in
// paths like CLAUDE_CONFIG_DIR. Unlike launch args, this applies on
// resume too: see the AgentInfo doc comment.
func (e *Engine) agentEnv(agentName string) []string {
	info, ok := e.Config.ResolveAgent(agentName)
	if !ok || len(info.Env) == 0 {
		return nil
	}
	keys := make([]string, 0, len(info.Env))
	for k := range info.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	env := make([]string, 0, len(keys))
	for _, k := range keys {
		env = append(env, k+"="+config.ExpandPath(info.Env[k]))
	}
	return env
}

// launchEnvironment is what an agent's start changes in the environment
// it inherits from the tmux server: variables set, as KEY=VALUE, and
// variables removed.
type launchEnvironment struct {
	set   []string
	unset []string
}

// launchEnv returns the environment an agent starts with: its configured
// environment, and, when account is not empty, the variable that selects
// that login in place of the same variable in the agent's own
// environment. An account in the program's default folder removes the
// variable, also when the tmux server has it. With no account the agent
// keeps what it inherits.
func (e *Engine) launchEnv(agentName, account string) (launchEnvironment, error) {
	env := launchEnvironment{set: e.agentEnv(agentName)}
	if account == "" {
		return env, nil
	}
	key, value, err := e.Config.AccountEnv(account, agentName)
	if err != nil {
		return launchEnvironment{}, err
	}
	env.set = slices.DeleteFunc(env.set, func(kv string) bool { return strings.HasPrefix(kv, key+"=") })
	if value == "" {
		env.unset = []string{key}
		return env, nil
	}
	env.set = append(env.set, key+"="+value)
	sort.Strings(env.set)
	return env, nil
}

// unsetPrefix renders the variables to remove as an `env -u` command
// prefix, or "" when there are none. tmux's -e can set a variable but not
// remove one.
func unsetPrefix(unset []string) string {
	if len(unset) == 0 {
		return ""
	}
	return "env -u " + strings.Join(unset, " -u ") + " "
}

// checkAccount says why the agent agentName cannot start under account:
// there is no agent, or the account does not fit it. It is nil when
// account is empty.
func (e *Engine) checkAccount(agentName, account string) error {
	if account == "" {
		return nil
	}
	if agentName == "" {
		return fmt.Errorf("an account is for an agent pane; this pane starts no agent")
	}
	_, _, err := e.Config.AccountEnv(account, agentName)
	return err
}

// envPrefix renders env as an `env` command prefix, for the resume path
// where the command is typed into a live shell instead of being handed
// to tmux (which takes -e and needs no quoting).
//
// It emits `env K=V cmd` rather than the shorter `K=V cmd` because the
// bare form is a POSIX-shell assignment that fish rejects outright, and
// this line is typed into whatever interactive shell the pane happens to
// be running. Only the value is quoted: quoting the whole KEY=VALUE word
// would make the shell read it as a command name, not an assignment.
// Every value is quoted, so the shell expands nothing in it, as tmux's
// -e does not.
func envPrefix(env launchEnvironment) string {
	var parts []string
	for _, key := range env.unset {
		parts = append(parts, "-u", key)
	}
	for _, kv := range env.set {
		key, value, found := strings.Cut(kv, "=")
		if !found || key == "" {
			continue
		}
		parts = append(parts, key+"="+shellQuoteAlways(value))
	}
	if len(parts) == 0 {
		return ""
	}
	return "env " + strings.Join(parts, " ") + " "
}

// shellSafeRe matches args that need no quoting when joined into a
// shell command line. Conservative: anything outside this set gets
// single-quoted. Deliberately keeps ~ unquoted so leading-tilde paths
// still expand.
var shellSafeRe = regexp.MustCompile(`^[a-zA-Z0-9@%+=:,./_^~-]+$`)

// quoteArgs shell-quotes each configured arg as a single word. Args
// come from TOML lists where one element is one argument, so an
// element containing spaces or quotes (e.g. an initial prompt in
// launch_args) must survive the shell as one word.
func quoteArgs(args []string) []string {
	quoted := make([]string, len(args))
	for i, a := range args {
		if a != "" && shellSafeRe.MatchString(a) {
			quoted[i] = a
			continue
		}
		quoted[i] = shellQuoteAlways(a)
	}
	return quoted
}

// shellQuoteAlways quotes s as one word in which the shell expands nothing.
func shellQuoteAlways(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// promptArg reports whether agentName accepts a first instruction, and
// returns the flag that precedes it, or "" when it is taken as a
// positional last argument.
func (e *Engine) promptArg(agentName string) (flag string, ok bool) {
	info, resolved := e.Config.ResolveAgent(agentName)
	if !resolved {
		return "", false
	}
	fields := strings.Fields(info.Command)
	if len(fields) == 0 {
		return "", false
	}
	switch filepath.Base(fields[0]) {
	case "claude", "codex":
		return "", true
	case "agy":
		return "--prompt-interactive", true
	default:
		return "", false
	}
}

// takesPrompt reports whether the agent's command accepts a first
// instruction.
func (e *Engine) takesPrompt(agentName string) bool {
	_, ok := e.promptArg(agentName)
	return ok
}

// checkPrompt says why agentName cannot be started with a first
// instruction. It is nil when agentName accepts one.
func (e *Engine) checkPrompt(agentName string) error {
	if !e.takesPrompt(agentName) {
		return fmt.Errorf("agent %q does not take a first instruction; use claude, codex, or antigravity", agentName)
	}
	return nil
}

// CanStartAgent reports, as an error, why an agent cannot be started with
// a first instruction in a new bay of the dock, under account when it is
// not empty.
func (e *Engine) CanStartAgent(dockName, requested, account string) error {
	m, err := e.LoadManifest()
	if err != nil {
		return err
	}
	dock := m.FindDock(dockName)
	if dock == nil {
		return fmt.Errorf("unknown dock %q", dockName)
	}
	if dock.Path == "" {
		return fmt.Errorf("dock %q has no checkout", dockName)
	}
	agent, err := e.resolveBayAgent(dockName, m, requested, true)
	if err != nil {
		return err
	}
	if err := e.checkPrompt(agent); err != nil {
		return err
	}
	return e.checkAccount(agent, account)
}
