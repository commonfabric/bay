package config

import (
	"fmt"
	"maps"
	"slices"
)

// joinRepositories puts the entries of the repositories table in Docks. An
// entry there comes before one of the same name in the docks table.
func (c *Config) joinRepositories() {
	for name, entry := range c.Repositories {
		if old, ok := c.Docks[name]; ok {
			if c.hidden == nil {
				c.hidden = map[string]DockConfig{}
			}
			c.hidden[name] = old
		}
		c.Docks[name] = entry
	}
}

// splitRepositories returns the config as it is written to a file: each
// entry of Docks in the table that it was read from, and a new one in docks.
func (c *Config) splitRepositories() *Config {
	out := *c
	out.Docks, out.Repositories = maps.Clone(c.hidden), nil
	for name, entry := range c.Docks {
		table := &out.Docks
		if _, ok := c.Repositories[name]; ok {
			table = &out.Repositories
		}
		if *table == nil {
			*table = map[string]DockConfig{}
		}
		(*table)[name] = entry
	}
	return &out
}

// RenameDock moves the settings of a dock to its new name, in the table they
// are in. It reports whether the dock had any.
func (c *Config) RenameDock(from, to string) bool {
	entry, ok := c.Docks[from]
	if !ok {
		return false
	}
	c.Docks[to] = entry
	if _, ok := c.Repositories[from]; ok {
		c.Repositories[to] = entry
	}
	if old, ok := c.hidden[from]; ok {
		c.hidden[to] = old
	}
	c.RemoveDock(from)
	return true
}

// RemoveDock removes the settings of a dock.
func (c *Config) RemoveDock(name string) {
	delete(c.Docks, name)
	delete(c.Repositories, name)
	delete(c.hidden, name)
}

// table is the config's table that holds the named dock's settings.
func (c *Config) table(name string) string {
	if _, ok := c.Repositories[name]; ok {
		return "repositories"
	}
	return "docks"
}

// entryKind is what a message calls the named dock.
func (c *Config) entryKind(name string) string {
	if c.table(name) == "repositories" {
		return "repository"
	}
	return "dock"
}

// twiceNamed says which names are in both tables.
func (c *Config) twiceNamed() (problems []string) {
	for _, name := range slices.Sorted(maps.Keys(c.hidden)) {
		problems = append(problems, fmt.Sprintf("%q is in both [repositories] and [docks], its old name; bay uses the one in [repositories], so move what you need there and remove [docks.%s]", name, name))
	}
	return problems
}
