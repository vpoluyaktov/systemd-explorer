package model

import (
	"cmp"
	"slices"
	"strings"
)

// Type and state filter values that are not literal unit types or states.
const (
	TypeDefault = ""    // services, plus failed units of any type
	TypeAll     = "all" // every type
	StateAll    = ""
)

// Types and States are the choices offered to the user.
var (
	Types  = []string{TypeDefault, TypeAll, "service", "socket", "timer", "target", "mount", "automount", "swap", "path", "slice", "scope", "device"}
	States = []string{StateAll, "active", "inactive", "failed", "activating", "deactivating", "reloading"}
)

// Filter selects units for the list.
type Filter struct {
	Search string // case-insensitive, matched against name and description
	Type   string
	State  string
}

// Match reports whether u passes the filter.
func (f Filter) Match(u Unit) bool {
	switch f.Type {
	case TypeAll:
	case TypeDefault:
		if u.Type() != "service" && !u.Failed() {
			return false
		}
	default:
		if u.Type() != f.Type {
			return false
		}
	}
	if f.State != StateAll && u.Active != f.State {
		return false
	}
	if f.Search == "" {
		return true
	}
	needle := strings.ToLower(f.Search)
	return strings.Contains(strings.ToLower(u.Name), needle) ||
		strings.Contains(strings.ToLower(u.Description), needle)
}

// Select returns the matching units, failed ones first, then by name.
func Select(units []Unit, f Filter) []Unit {
	var out []Unit
	for _, u := range units {
		if f.Match(u) {
			out = append(out, u)
		}
	}
	slices.SortStableFunc(out, func(a, b Unit) int {
		if a.Failed() != b.Failed() {
			if a.Failed() {
				return -1
			}
			return 1
		}
		return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out
}
