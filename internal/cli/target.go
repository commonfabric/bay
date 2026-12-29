package cli

import (
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/commonfabric/bay/internal/engine"
)

// An item address names a bay by the docket item it works on: "item" is the
// item's primary bay, "item:role" its bay with that role, and either form
// followed by "/pane" is one of that bay's surfaces. An argument with a slash
// is always an item address. Without one, it is read as an item address only
// when it names no bay as a bay ID or dock:id.

// splitItemAddress splits "item", "item:role", "item/pane" or
// "item:role/pane".
func splitItemAddress(arg string) (item, role, pane string, err error) {
	left, pane, hasPane := strings.Cut(arg, "/")
	item, role, hasRole := strings.Cut(left, ":")
	if item == "" || (hasRole && role == "") || (hasPane && pane == "") ||
		strings.ContainsAny(role, ":/") || strings.Contains(pane, "/") {
		return "", "", "", fmt.Errorf("invalid item address %q (expected item, item:role, item/pane or item:role/pane)", arg)
	}
	return item, role, pane, nil
}

// findItemBay returns the bay that works on item in role, the empty role
// being the item's primary bay. found is false when no bay works on the item.
func findItemBay(eng *engine.Engine, item, role string) (dock, bay string, found bool, err error) {
	m, err := eng.LoadManifest()
	if err != nil {
		return "", "", false, err
	}
	var all, matched []string
	for i := range m.Docks {
		d := &m.Docks[i]
		for j := range d.Bays {
			b := &d.Bays[j]
			if b.Item != item {
				continue
			}
			ref := d.Name + ":" + b.ID
			if b.Role != "" {
				ref += " (" + b.Role + ")"
			}
			all = append(all, ref)
			if b.Role == role {
				dock, bay = d.Name, b.ID
				matched = append(matched, d.Name+":"+b.ID)
			}
		}
	}
	sort.Strings(all)
	sort.Strings(matched)
	what := "primary bay"
	if role != "" {
		what = "bay with role " + role
	}
	switch {
	case len(all) == 0:
		return "", "", false, nil
	case len(matched) == 0:
		return "", "", true, fmt.Errorf("item %s has no %s; its bays: %s", item, what, strings.Join(all, ", "))
	case len(matched) > 1:
		return "", "", true, fmt.Errorf("item %s has %d bays as its %s: %s; give dock:id", item, len(matched), what, strings.Join(matched, ", "))
	}
	return dock, bay, true, nil
}

// resolveItemAddress resolves an item address to its bay and, when it has
// one, its pane.
func resolveItemAddress(eng *engine.Engine, arg string) (dock, bay, pane string, err error) {
	item, role, pane, err := splitItemAddress(arg)
	if err != nil {
		return "", "", "", err
	}
	dock, bay, found, err := findItemBay(eng, item, role)
	if err != nil {
		return "", "", "", err
	}
	if !found {
		return "", "", "", fmt.Errorf("no bay works on item %s", item)
	}
	return dock, bay, pane, nil
}

// orItemBay returns the bay that dock, bay and err name, or, when err is set
// and arg is an item address of a bay (no pane), the bay that works on that
// item. err is returned as it is when no bay works on the item.
func orItemBay(eng *engine.Engine, arg, dock, bay string, err error) (string, string, error) {
	if err == nil {
		return dock, bay, nil
	}
	item, role, pane, splitErr := splitItemAddress(arg)
	if splitErr != nil || pane != "" {
		return "", "", err
	}
	itemDock, itemBay, found, itemErr := findItemBay(eng, item, role)
	if !found {
		return "", "", err
	}
	if itemErr != nil {
		return "", "", itemErr
	}
	return itemDock, itemBay, nil
}

// refusePane refuses an item address with a pane where a bay is wanted.
func refusePane(arg string) error {
	if strings.Contains(arg, "/") {
		return fmt.Errorf("%q names a pane; give a bay (item or item:role)", arg)
	}
	return nil
}

// A command that removes a bay, a pane or a bay's work holds an item address
// to stricter rules. With --force an item address is refused. Without it,
// the bay or pane the address resolved to is printed on stderr before the
// command's own checks run. An argument that names a bay as a bay ID or
// dock:id and is also the address of an item's bay is refused.

// removalNotice receives the line naming what an item address resolved to.
var removalNotice io.Writer = os.Stderr

// namesBayByID reports whether arg names a bay as a bay ID or dock:id.
func namesBayByID(eng *engine.Engine, arg string) bool {
	var err error
	if strings.Contains(arg, ":") {
		_, _, err = eng.ResolveBay(arg)
	} else {
		_, _, err = resolveBareBay(eng, arg)
	}
	return err == nil
}

// checkItemRemoval applies the rules for removing commands to arg, the
// argument that named the bay, which resolved to dock:bay and, for a pane,
// to pane in it.
func checkItemRemoval(eng *engine.Engine, arg, dock, bay, pane string, force bool) error {
	if !strings.Contains(arg, "/") {
		item, role, _, err := splitItemAddress(arg)
		if err != nil {
			return nil
		}
		if _, _, found, _ := findItemBay(eng, item, role); !found {
			return nil
		}
		if namesBayByID(eng, arg) {
			return fmt.Errorf("%q names bay %s:%s and is also an address of item %s; to remove bay %s:%s, give --dock %s and the bay ID %s",
				arg, dock, bay, item, dock, bay, dock, bay)
		}
	}
	what := "bay " + dock + ":" + bay
	name := dock + ":" + bay
	if pane != "" {
		what = "pane " + pane + " in bay " + dock + ":" + bay
		name += ":" + pane
	}
	if force {
		return fmt.Errorf("%q is an item address, which --force does not take; name it as %s", arg, name)
	}
	fmt.Fprintf(removalNotice, "%s is %s\n", arg, what)
	return nil
}

// resolveBayToRemove is resolveBayArg for a command that removes the bay or
// its work.
func resolveBayToRemove(eng *engine.Engine, posArg, dockFlag string, force bool) (string, string, error) {
	dock, bay, err := resolveBayArg(eng, posArg, dockFlag)
	if err != nil || posArg == "self" || dockFlag != "" {
		return dock, bay, err
	}
	if err := checkItemRemoval(eng, posArg, dock, bay, "", force); err != nil {
		return "", "", err
	}
	return dock, bay, nil
}

// resolveSurfaceToRemove is resolveSurfaceArgOrSelf for a command that
// removes the pane.
func resolveSurfaceToRemove(eng *engine.Engine, posArg, bayFlag, dockFlag string, force bool) (string, string, string, error) {
	dock, bay, pane, err := resolveSurfaceArgOrSelf(eng, posArg, bayFlag, dockFlag)
	if err != nil || dockFlag != "" || bay == "" {
		return dock, bay, pane, err
	}
	arg := ""
	switch {
	case strings.Contains(posArg, "/"):
		arg = posArg
	case bayFlag != "":
		arg = bayFlag
	default:
		return dock, bay, pane, nil
	}
	if err := checkItemRemoval(eng, arg, dock, bay, pane, force); err != nil {
		return "", "", "", err
	}
	return dock, bay, pane, nil
}

// parseBayArg parses a bay positional argument like "b1" or "labs:b1".
// dock may be empty if no prefix was given.
func parseBayArg(arg string) (dock, bay string, err error) {
	parts := strings.Split(arg, ":")
	switch len(parts) {
	case 1:
		return "", parts[0], nil
	case 2:
		return parts[0], parts[1], nil
	default:
		return "", "", fmt.Errorf("invalid bay argument %q (expected id or dock:id)", arg)
	}
}

// parseSurfaceArg parses a surface positional argument. Accepted forms:
//
//	name
//	bay:name
//	dock:bay:name
//
// dock and bay may be empty.
func parseSurfaceArg(arg string) (dock, bay, surface string, err error) {
	parts := strings.Split(arg, ":")
	switch len(parts) {
	case 1:
		return "", "", parts[0], nil
	case 2:
		return "", parts[0], parts[1], nil
	case 3:
		return parts[0], parts[1], parts[2], nil
	default:
		return "", "", "", fmt.Errorf("invalid surface argument %q (expected name, bay:name, or dock:bay:name)", arg)
	}
}

// resolveBayArg resolves a bay positional + --dock flag into
// (dockName, bayName). The positional may be "self", a bare bay ID,
// or "dock:id". --dock disambiguates a bare ID and may not conflict
// with a dock prefix in the positional.
//
// For a bare ID, the current dock (resolved from cwd/tmux) wins if it
// has a bay with that ID. This matches user intent: typing
// `bay close b2` from inside loom means loom:b2, not "error because
// crew also has b2". Falls through to a full-manifest search when the
// current dock doesn't have a match, which may then error with
// "ambiguous" as before.
func resolveBayArg(eng *engine.Engine, posArg, dockFlag string) (string, string, error) {
	if posArg == "self" {
		if dockFlag != "" {
			return "", "", fmt.Errorf("--dock cannot be combined with self")
		}
		return eng.ResolveSelf()
	}
	if dockFlag == "" {
		if err := refusePane(posArg); err != nil {
			return "", "", err
		}
	}

	dock, bay, err := parseBayArg(posArg)
	if err != nil {
		return "", "", err
	}

	if dockFlag != "" {
		if dock != "" {
			return "", "", fmt.Errorf("--dock conflicts with dock prefix in argument")
		}
		return eng.ResolveBay(dockFlag + ":" + bay)
	}

	if dock != "" {
		d, b, err := eng.ResolveBay(dock + ":" + bay)
		return orItemBay(eng, posArg, d, b, err)
	}
	return resolveBareBayOrItem(eng, bay)
}

// resolveBareBay resolves a bare bay ID, preferring the current dock
// to disambiguate. If the current dock (from cwd/tmux) has a bay
// with this ID, that wins; otherwise falls through to a full-manifest
// search, which may error with "ambiguous" if the ID
// appears in multiple docks and none is the current one.
func resolveBareBay(eng *engine.Engine, bay string) (string, string, error) {
	if ctx, err := eng.CurrentContext(); err == nil && ctx.Dock != "" {
		if dn, wn, resolveErr := eng.ResolveBay(ctx.Dock + ":" + bay); resolveErr == nil {
			return dn, wn, nil
		}
	}
	return eng.ResolveBay(bay)
}

// resolveBareBayOrItem is resolveBareBay for an argument that names a bay,
// which may also be an item address: item or item:role.
func resolveBareBayOrItem(eng *engine.Engine, arg string) (string, string, error) {
	if err := refusePane(arg); err != nil {
		return "", "", err
	}
	var dock, bay string
	var err error
	if strings.Contains(arg, ":") {
		dock, bay, err = eng.ResolveBay(arg)
	} else {
		dock, bay, err = resolveBareBay(eng, arg)
	}
	return orItemBay(eng, arg, dock, bay, err)
}

// resolveSurfaceArgOrSelf is like resolveSurfaceArg but treats a bare "self"
// positional (no flags, no colons) specially: it resolves to the current
// pane's surface, unless a literal surface named "self" exists in the
// resolved bay — in which case the literal wins. Qualified forms
// like "b1:self" or "labs:b1:self" are always literal — no virtual fallback.
func resolveSurfaceArgOrSelf(eng *engine.Engine, posArg, bayFlag, dockFlag string) (string, string, string, error) {
	if posArg != "self" || bayFlag != "" || dockFlag != "" {
		return resolveSurfaceArg(eng, posArg, bayFlag, dockFlag)
	}

	dockName, bayName, err := eng.ResolveSelf()
	if err != nil {
		return "", "", "", err
	}
	bay, err := eng.BayShow(dockName, bayName)
	if err != nil {
		return "", "", "", err
	}
	// Literal surface named "self" wins if it exists.
	if bay.FindSurface("self") != nil {
		return dockName, bayName, "self", nil
	}
	// Otherwise resolve to the surface owning the current tmux pane.
	paneID, tmuxErr := eng.Panes.CurrentPaneID()
	if tmuxErr != nil {
		return "", "", "", fmt.Errorf("cannot determine current pane")
	}
	for _, s := range bay.Surfaces {
		if s.Tmux != nil && s.Tmux.PaneID == paneID {
			return dockName, bayName, s.Name, nil
		}
	}
	// Check dock-level surfaces (e.g., dock editor).
	m, loadErr := eng.LoadManifest()
	if loadErr == nil {
		if dock := m.FindDock(dockName); dock != nil {
			for _, s := range dock.Surfaces {
				if s.Tmux != nil && s.Tmux.PaneID == paneID {
					// Return a special marker so callers know this is a dock surface.
					return dockName, "", s.Name, nil
				}
			}
		}
	}
	return "", "", "", fmt.Errorf("current pane is not a tracked surface")
}

// isDockSurface returns true if the positional is "dock:surfacename",
// meaning a dock-level surface in the current dock.
func isDockSurface(posArg string) (string, bool) {
	parts := strings.SplitN(posArg, ":", 2)
	if len(parts) == 2 && parts[0] == "dock" {
		return parts[1], true
	}
	return "", false
}

// resolveSurfaceArg resolves a surface positional + --bay/--dock flags into
// (dockName, bayName, surfaceName). The positional may be "name", "bay:name",
// "dock:bay:name", or the special form "dock:name" for dock-level surfaces.
// Flags may not conflict with corresponding parts in the positional.
// If neither positional nor flags name a bay, the current bay (ResolveSelf)
// is used.
func resolveSurfaceArg(eng *engine.Engine, posArg, bayFlag, dockFlag string) (string, string, string, error) {
	if strings.Contains(posArg, "/") {
		if bayFlag != "" || dockFlag != "" {
			return "", "", "", fmt.Errorf("--bay and --dock cannot be combined with an item address")
		}
		dock, bay, pane, err := resolveItemAddress(eng, posArg)
		if err == nil && pane == "" {
			err = fmt.Errorf("item address %q names no pane (expected item/pane or item:role/pane)", posArg)
		}
		return dock, bay, pane, err
	}
	dock, bay, surface, err := parseSurfaceArg(posArg)
	if err != nil {
		return "", "", "", err
	}

	if bayFlag != "" {
		if bay != "" {
			return "", "", "", fmt.Errorf("--bay conflicts with bay prefix in argument")
		}
		bay = bayFlag
	}
	if dockFlag != "" {
		if dock != "" {
			return "", "", "", fmt.Errorf("--dock conflicts with dock prefix in argument")
		}
		dock = dockFlag
	}
	if dock != "" && bay == "" {
		return "", "", "", fmt.Errorf("--dock requires --bay or a bay prefix")
	}

	var dockName, bayName string
	switch {
	case dock != "" && bay != "":
		dockName, bayName, err = eng.ResolveBay(dock + ":" + bay)
	case bayFlag != "":
		dockName, bayName, err = resolveBareBayOrItem(eng, bay)
	case bay != "":
		dockName, bayName, err = resolveBareBay(eng, bay)
	default:
		dockName, bayName, err = eng.ResolveSelf()
	}
	if err != nil {
		return "", "", "", err
	}
	return dockName, bayName, surface, nil
}
