package engine

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/commonfabric/bay/internal/headless"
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

func (e *Engine) validateNewAgentName(agentName string) error {
	if _, configured := e.Config.Agents[agentName]; configured && headless.Reserved(agentName) {
		return headless.ReservedError(agentName)
	}
	return e.validateAgentName(agentName)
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
		if err := e.validateNewAgentName(requested); err != nil {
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
	if err := e.validateNewAgentName(agentName); err != nil {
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
// keeps a resumed session on its own last-selected model).
func (e *Engine) buildAgentCommand(agentName string, agentArgs, launchArgs []string, resume bool) (string, error) {
	validate := e.validateNewAgentName
	if resume {
		validate = e.validateAgentName
	}
	if err := validate(agentName); err != nil {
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
	return strings.Join(parts, " "), nil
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
		quoted[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	return quoted
}

// takesPrompt reports whether the agent's command accepts a first
// instruction as its last argument.
func (e *Engine) takesPrompt(agentName string) bool {
	info, ok := e.Config.ResolveAgent(agentName)
	if !ok {
		return false
	}
	fields := strings.Fields(info.Command)
	if len(fields) == 0 {
		return false
	}
	base := filepath.Base(fields[0])
	return base == "claude" || base == "codex"
}

// CanStartAgent reports, as an error, why an agent cannot be started with
// a first instruction in a new bay of the dock.
func (e *Engine) CanStartAgent(dockName, requested string) error {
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
	if !e.takesPrompt(agent) {
		return fmt.Errorf("agent %q does not take a first instruction; use claude or codex", agent)
	}
	return nil
}
