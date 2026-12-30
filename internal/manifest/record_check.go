package manifest

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// CheckRecord checks the record of the data folder of the manifest at
// path against its schema, and gives each problem found. It gives none
// for a data folder whose record is still manifest.json.
func CheckRecord(path string) []string {
	s := storeFor(path)
	if s.root == "" {
		return nil
	}
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	files, err := s.read()
	if err != nil {
		return []string{err.Error()}
	}
	if _, err := s.decode(files); err != nil {
		add("%v", err)
	}
	closed := store{root: s.root, closed: true}
	closedFiles, err := closed.read()
	if err == nil {
		_, err = closed.decodeClosed(closedFiles)
	}
	if err != nil {
		add("%v", err)
	}
	for rel, data := range closedFiles {
		files[rel] = data
	}

	fields := schemaFields()
	for rel, data := range files {
		var top map[string]json.RawMessage
		if err := json.Unmarshal(data, &top); err != nil {
			continue // decoding named it
		}
		known := fields[schemaKey(rel)]
		for key := range top {
			if key != "format" && !known[key] {
				add("%s has a field the schema does not name: %s", rel, key)
			}
		}
	}

	var whole recordWhole
	_ = json.Unmarshal(files[wholeFile], &whole)
	listed := map[string]bool{}
	for _, name := range whole.Docks {
		listed[name] = true
		data, ok := files[dockFile(name)]
		if !ok {
			add("%s names dock %s, which has no %s", wholeFile, name, dockFile(name))
			continue
		}
		var rd recordDock
		if json.Unmarshal(data, &rd) != nil {
			continue
		}
		bays := map[string]bool{}
		for _, id := range rd.Bays {
			bays[id] = true
		}
		for rel := range files {
			if dock, id, ok := bayOf(rel); ok && dock == name && !bays[id] {
				add("%s is not among the bays of %s", rel, dockFile(name))
			}
		}
	}
	places := map[string][]string{}
	for rel := range files {
		if dock, id, ok := bayOf(rel); ok {
			places[bayFile(dock, id)] = append(places[bayFile(dock, id)], rel)
			if _, isTab := tabItem(rel); isTab && !listed[dock] {
				add("%s is of dock %s, which %s does not name", rel, dock, wholeFile)
			}
		}
	}
	for _, rels := range places {
		if len(rels) > 1 {
			slices.Sort(rels)
			add("one bay has %d files: %s; the next change to its dock keeps one", len(rels), strings.Join(rels, ", "))
		}
	}
	docks, _ := os.ReadDir(filepath.Join(s.root, "docks"))
	for _, d := range docks {
		name := d.Name()
		_, hasDock := files[dockFile(name)]
		_, hasClosed := files[closedFile(name)]
		switch {
		case hasDock && !listed[name]:
			add("dock %s has a %s, but %s does not name it", name, dockFile(name), wholeFile)
		case !hasDock && !hasClosed:
			add("%s holds neither an open dock nor closed bays", dockDir(name))
		}
	}
	leftovers, _ := filepath.Glob(s.root + ".tmp-*")
	for _, l := range leftovers {
		add("%s is left from a move of the record that did not finish; it can be removed", l)
	}
	slices.Sort(problems)
	return problems
}

// schemaKey is the name schema.json gives the file at rel.
func schemaKey(rel string) string {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	switch {
	case len(parts) == 3 && parts[0] == "docks":
		return "docks/<dock>/" + parts[2]
	case len(parts) == 4 && parts[0] == "docks" && parts[2] == "bays":
		return "docks/<dock>/bays/<id>.json"
	case len(parts) == 4 && parts[0] == "items" && parts[3] == closedTabs:
		return "items/<item>/tabs/closed.json"
	case len(parts) == 4 && parts[0] == "items" && parts[2] == tabsDir:
		return "items/<item>/tabs/<dock>-<id>.json"
	}
	return rel
}

// schemaFields gives the fields schema.json names, by file.
func schemaFields() map[string]map[string]bool {
	var schema struct {
		Files map[string]struct {
			Fields map[string]string `json:"fields"`
			Like   string            `json:"like"`
		} `json:"files"`
	}
	_ = json.Unmarshal([]byte(schemaJSON), &schema)
	out := map[string]map[string]bool{}
	for file, f := range schema.Files {
		out[file] = map[string]bool{}
		for field := range f.Fields {
			out[file][field] = true
		}
	}
	for file, f := range schema.Files {
		for field := range out[f.Like] {
			out[file][field] = true
		}
	}
	return out
}
