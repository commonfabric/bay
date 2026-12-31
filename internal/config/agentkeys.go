package config

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// DefaultAgentKeys are the letters that the built-in agents have when the
// config does not say otherwise.
var DefaultAgentKeys = map[string]string{
	"claude":      "c",
	"codex":       "x",
	"antigravity": "g",
	"fable":       "f",
	"opus":        "o",
}

// AgentNames returns the sorted names of every agent that can be started:
// the built-in ones, the built-in profiles and those in the config.
func (c *Config) AgentNames() []string {
	all := map[string]bool{}
	for name := range KnownAgents {
		all[name] = true
	}
	for name := range BuiltinProfiles {
		all[name] = true
	}
	for name := range c.Agents {
		all[name] = true
	}
	maps.DeleteFunc(all, func(name string, _ bool) bool {
		_, ok := c.ResolveAgent(name)
		return !ok
	})
	return slices.Sorted(maps.Keys(all))
}

// AgentKeys returns the letter of each agent that has one. A letter that is
// not one small letter, or that two agents have, is a mistake: it is given
// to no agent, and problems says so.
func (c *Config) AgentKeys() (keys map[string]string, problems []string) {
	keys = map[string]string{}
	owners := map[string][]string{}
	for _, name := range c.AgentNames() {
		key := DefaultAgentKeys[name]
		if own := c.Agents[name].Key; own != nil {
			key = *own
		}
		switch {
		case key == "":
		case len(key) != 1 || key[0] < 'a' || key[0] > 'z':
			problems = append(problems, fmt.Sprintf("agent %q has the key %q, which is not one small letter, so it has none", name, key))
		default:
			owners[key] = append(owners[key], name)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(owners)) {
		names := owners[key]
		if len(names) == 1 {
			keys[names[0]] = key
			continue
		}
		problems = append(problems, fmt.Sprintf("agents %s have the same key %q, so none of them has it; change one, or remove it with key = \"\"", strings.Join(names, " and "), key))
	}
	return keys, problems
}

// ownModel says of an agent that it is a program with no model named: the
// program uses the model it is set to use.
const ownModel = "the program's own model"

// AgentAbout says in a few words what an agent is: the program it runs,
// ownModel when nothing names the model, and the agents that it gives work
// to, such as "antigravity, astra implements". The program is left out when
// it is the agent's own name.
func (c *Config) AgentAbout(name string) string {
	info, _ := c.ResolveAgent(name)
	program := cmp.Or(c.ProfileBase(name), CanonicalAgentName(name))
	known, ok := KnownAgents[program]
	var parts []string
	switch {
	case !ok && c.ProfileBase(name) != "":
		parts = []string{program}
	case !ok || info.Command != known.Command:
		parts = []string{info.Command}
	case namesModel(program, info.Args) || namesModel(program, info.LaunchArgs):
		parts = []string{program}
	case program == CanonicalAgentName(name):
		parts = []string{ownModel}
	default:
		parts = []string{program, ownModel}
	}
	ac, _ := c.lookupAgentConfig(name)
	for _, role := range c.HelperRoles(name) {
		verb := role
		if role == "implement" || role == "review" {
			verb += "s"
		}
		parts = append(parts, strings.Join(ac.Helpers[role], " or ")+" "+verb)
	}
	return strings.Join(parts, ", ")
}

// namesModel reports whether a program's arguments choose its model, or a
// profile of the program, which can choose one. Of the programs, only codex
// has -p for a profile.
func namesModel(program string, args []string) bool {
	return slices.ContainsFunc(args, func(a string) bool {
		return slices.Contains([]string{"-m", "--model", "--profile"}, a) || a == "-p" && program == "codex" ||
			strings.HasPrefix(a, "--model=") || strings.HasPrefix(a, "--profile=") || strings.HasPrefix(a, "model=")
	})
}
