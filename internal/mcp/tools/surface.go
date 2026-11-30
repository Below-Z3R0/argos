package tools

import (
	"fmt"
	"sort"
	"strings"
)

// Group is a family of tools. A client asks for families, not for tools: the
// surface is what an agent pays for in every request while it is connected.
type Group string

// The families of the MCP surface.
const (
	GroupSearch   Group = "search"
	GroupStatus   Group = "status"
	GroupJobs     Group = "jobs"
	GroupDB       Group = "db"
	GroupConfig   Group = "config"
	GroupModels   Group = "models"
	GroupSnapshot Group = "snapshot"
	GroupIndex    Group = "index"
	GroupEval     Group = "eval"
	GroupDoctor   Group = "doctor"
	GroupPaths    Group = "paths"
)

// allGroups is every family, in the order they are published.
var allGroups = []Group{
	GroupSearch, GroupStatus, GroupJobs, GroupDB, GroupConfig, GroupModels,
	GroupSnapshot, GroupIndex, GroupEval, GroupDoctor, GroupPaths,
}

// Groups is the set of families a server exposes. A nil Groups means all of
// them: the zero value of Deps keeps working.
type Groups map[Group]bool

// AllGroups returns every family.
func AllGroups() Groups {
	out := Groups{}
	for _, g := range allGroups {
		out[g] = true
	}
	return out
}

// Has reports whether the family is exposed.
func (g Groups) Has(name Group) bool {
	if g == nil {
		return true
	}
	return g[name]
}

// ParseGroups reads the value of the -tools flag: "all" or a list of
// families, for example "search,status,jobs".
func ParseGroups(spec string) (Groups, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, fmt.Errorf("-tools vacío: usá 'all' o una lista de %s", strings.Join(groupNames(), ", "))
	}
	if spec == "all" {
		return AllGroups(), nil
	}
	out := Groups{}
	for _, part := range strings.Split(spec, ",") {
		name := Group(strings.TrimSpace(part))
		if name == "" {
			return nil, fmt.Errorf("-tools tiene un elemento vacío")
		}
		if !knownGroup(name) {
			return nil, fmt.Errorf("familia desconocida: %q (las de ahora: %s)", name, strings.Join(groupNames(), ", "))
		}
		out[name] = true
	}
	return out, nil
}

// knownGroup reports whether the family exists.
func knownGroup(name Group) bool {
	for _, g := range allGroups {
		if g == name {
			return true
		}
	}
	return false
}

// groupNames lists the families, sorted: the order is what the error message
// shows.
func groupNames() []string {
	out := make([]string, 0, len(allGroups))
	for _, g := range allGroups {
		out = append(out, string(g))
	}
	sort.Strings(out)
	return out
}
