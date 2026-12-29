package config

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// roundRoles lists the roles each program can take in a headless round.
var roundRoles = map[string][]string{
	"codex":  {"review", "implement"},
	"claude": {"review"},
}

// ErrDisabled means that the config disables an agent.
var ErrDisabled = errors.New("is disabled")

// RoundAgent is what a named agent runs as in a headless round.
type RoundAgent struct {
	Name    string
	Program string
	// Model and Effort are "" for the program's own choice.
	Model  string
	Effort string
}

// Helpers returns the agents that agentName gives work of the role to, in
// order of preference. Each helper is followed by those of its own
// fallback_agents that can do the role in a headless round.
func (c *Config) Helpers(agentName, role string) []string {
	ac, _ := c.lookupAgentConfig(agentName)
	var names []string
	add := func(name string) {
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	for _, helper := range ac.Helpers[role] {
		add(helper)
		own, _ := c.lookupAgentConfig(helper)
		for _, fb := range own.FallbackAgents {
			if round, err := c.ResolveRoundAgent(fb); err == nil && slices.Contains(roundRoles[round.Program], role) {
				add(fb)
			}
		}
	}
	return names
}

// HelperRoles returns the roles that agentName has helpers for, sorted.
func (c *Config) HelperRoles(agentName string) []string {
	ac, _ := c.lookupAgentConfig(agentName)
	var roles []string
	for role, names := range ac.Helpers {
		if len(names) > 0 {
			roles = append(roles, role)
		}
	}
	slices.Sort(roles)
	return roles
}

// OwnFallbacks reports whether agentName itself says which agents may take
// its place. An agent with helpers does, also when it lists none.
func (c *Config) OwnFallbacks(agentName string) bool {
	ac, _ := c.lookupAgentConfig(agentName)
	return ac.FallbackAgents != nil || len(c.HelperRoles(agentName)) > 0
}

// ResolveRoundAgent returns what the agent name runs as in a headless
// round. A round chooses its own permissions, so a profile can set only the
// model and the reasoning effort for it, and any other argument, command or
// variable of the profile is an error.
func (c *Config) ResolveRoundAgent(name string) (RoundAgent, error) {
	round := RoundAgent{Name: name, Program: name}
	ac, ok := c.lookupAgentConfig(name)
	if ok && ac.Disabled {
		return round, fmt.Errorf("agent %q %w", name, ErrDisabled)
	}
	if !ok || ac.Extends == "" {
		return round, nil
	}
	if _, ok := c.ResolveAgent(name); !ok {
		return round, fmt.Errorf("agent %q extends %q, which is not a base agent that can start", name, ac.Extends)
	}
	round.Program = CanonicalAgentName(ac.Extends)
	if ac.Command != "" || len(ac.Env) > 0 {
		return round, fmt.Errorf("agent %q sets command or env, which a headless round does not use", name)
	}
	args := slices.Concat(ac.Args, ac.LaunchArgs)
	for i := 0; i < len(args); i++ {
		flag, value, joined := strings.Cut(args[i], "=")
		if !joined {
			if i+1 == len(args) {
				return round, fmt.Errorf("agent %q: a headless round cannot use the argument %q", name, args[i])
			}
			i++
			value = args[i]
		}
		target := &round.Model
		switch {
		case flag == "-m" || flag == "--model":
		case flag == "--effort" && round.Program == "claude":
			target = &round.Effort
		case (flag == "-c" || flag == "--config") && round.Program == "codex" && strings.HasPrefix(value, "model_reasoning_effort="):
			target = &round.Effort
			value = strings.Trim(strings.TrimPrefix(value, "model_reasoning_effort="), `"'`)
		default:
			return round, fmt.Errorf("agent %q: a headless round cannot use the argument %q; it takes only a model and a reasoning effort", name, flag)
		}
		if value == "" || strings.HasPrefix(value, "-") {
			return round, fmt.Errorf("agent %q: %q is not a value for %s", name, value, flag)
		}
		*target = value
	}
	return round, nil
}

func (c *Config) validateHelpers(name string, ac AgentConfig) []string {
	var errs []string
	for _, fb := range ac.FallbackAgents {
		if _, ok := c.ResolveAgent(fb); !ok {
			errs = append(errs, fmt.Sprintf("agent %q fallback_agents entry %q is not a known or configured agent", name, fb))
		}
	}
	for _, role := range slices.Sorted(maps.Keys(ac.Helpers)) {
		if role != "implement" && role != "review" {
			errs = append(errs, fmt.Sprintf("agent %q has helpers for %q; the roles are implement and review", name, role))
			continue
		}
		for _, helper := range ac.Helpers[role] {
			if _, ok := c.ResolveAgent(helper); !ok {
				errs = append(errs, fmt.Sprintf("agent %q helper %q is not a known or configured agent", name, helper))
				continue
			}
			round, err := c.ResolveRoundAgent(helper)
			if err != nil {
				errs = append(errs, fmt.Sprintf("agent %q helper: %v", name, err))
			} else if !slices.Contains(roundRoles[round.Program], role) {
				errs = append(errs, fmt.Sprintf("agent %q helper %q runs %s, which cannot %s in a headless round", name, helper, round.Program, role))
			}
		}
	}
	return errs
}
