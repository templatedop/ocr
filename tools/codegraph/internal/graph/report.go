package graph

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
)

const (
	maxGroups   = 12  // dependants listed per symbol
	maxLines    = 6   // line numbers listed per dependant
	maxEntries  = 5   // routes and workflows listed per symbol
	maxRoutes   = 100 // routes in one list
	searchDepth = 12
)

// uses returns the places that depend on id, without worker registration and
// routing. A call through an interface counts for the methods behind it.
func (g *Graph) uses(id string) []Edge {
	var out []Edge
	for _, e := range g.Incoming(id) {
		switch e.Kind {
		case EdgeRegister:
		case EdgeInterface:
			for _, via := range g.Incoming(e.Symbol) {
				if via.Kind != EdgeInterface {
					out = append(out, via)
				}
			}
		default:
			out = append(out, e)
		}
	}
	return out
}

// entryPoints walks up from id to the HTTP routes and workflows that lead to it.
func (g *Graph) entryPoints(id string) (routes, workflows []string) {
	seen := map[string]bool{id: true}
	level := []string{id}
	routeSet, workflowSet := map[string]bool{}, map[string]bool{}
	for range searchDepth {
		var next []string
		for _, at := range level {
			if s := g.Symbols[at]; s != nil {
				for _, r := range s.Routes {
					routeSet[r] = true
				}
				if at != id && len(s.Workflows) > 0 {
					workflowSet[s.Name()] = true
				}
			}
			for _, e := range g.uses(at) {
				if !seen[e.Symbol] {
					seen[e.Symbol] = true
					next = append(next, e.Symbol)
				}
			}
		}
		level = next
	}
	return slices.Sorted(maps.Keys(routeSet)), slices.Sorted(maps.Keys(workflowSet))
}

// tablesOf returns the tables that id touches itself or through what it calls,
// up to three calls away. The value tells whether it writes.
func (g *Graph) tablesOf(id string) map[string]bool {
	reached := map[string]bool{id: true}
	level := []string{id}
	for range 3 {
		var next []string
		for _, at := range level {
			for _, e := range g.Outgoing(at) {
				if runs := e.Kind == EdgeCall || e.Kind == EdgeInterface || (e.Kind == EdgeUse && g.isFunc(e.To)); runs && !reached[e.To] {
					reached[e.To] = true
					next = append(next, e.To)
				}
			}
		}
		level = next
	}
	out := map[string]bool{}
	for table, uses := range g.Tables {
		for _, u := range uses {
			if reached[u.Symbol] {
				out[table] = out[table] || u.Write
			}
		}
	}
	return out
}

// isFunc tells a method value, which is about to be called, from a mention of
// a type or constant.
func (g *Graph) isFunc(id string) bool {
	s := g.Symbols[id]
	return s != nil && s.Kind == KindFunc
}

type group struct {
	symbol, file string
	kind         EdgeKind
	lines        []int
}

func groupEdges(edges []Edge) []*group {
	var out []*group
	index := map[[3]string]*group{}
	for _, e := range edges {
		key := [3]string{e.Symbol, e.File, string(e.Kind)}
		gr := index[key]
		if gr == nil {
			gr = &group{symbol: e.Symbol, file: e.File, kind: e.Kind}
			index[key] = gr
			out = append(out, gr)
		}
		if !slices.Contains(gr.lines, e.Line) {
			gr.lines = append(gr.lines, e.Line)
		}
	}
	rank := map[EdgeKind]int{EdgeActivity: 0, EdgeChild: 0, EdgeStart: 0, EdgeCall: 1, EdgeUse: 2}
	slices.SortStableFunc(out, func(a, b *group) int {
		return cmp.Or(cmp.Compare(rank[a.kind], rank[b.kind]), cmp.Compare(a.symbol, b.symbol))
	})
	return out
}

func (gr *group) lineList() string {
	var lines []string
	for _, n := range gr.lines[:min(len(gr.lines), maxLines)] {
		lines = append(lines, fmt.Sprint(n))
	}
	if more := len(gr.lines) - maxLines; more > 0 {
		lines = append(lines, fmt.Sprintf("and %d more", more))
	}
	return strings.Join(lines, ", ")
}

// moreIn names the files of the groups that did not fit.
func moreIn(groups []*group) string {
	if len(groups) <= maxGroups {
		return ""
	}
	var files []string
	for _, gr := range groups[maxGroups:] {
		if !slices.Contains(files, gr.file) {
			files = append(files, gr.file)
		}
	}
	const most = 15
	tail := ""
	if len(files) > most {
		tail = fmt.Sprintf(" and %d more files", len(files)-most)
		files = files[:most]
	}
	return fmt.Sprintf(" and %d more in %s%s", len(groups)-maxGroups, strings.Join(files, ", "), tail)
}

func (gr *group) String() string {
	verb := map[EdgeKind]string{
		EdgeCall: "calls it", EdgeUse: "uses it", EdgeActivity: "starts it as an activity",
		EdgeChild: "starts it as a child workflow", EdgeStart: "starts it as a workflow",
	}[gr.kind]
	return fmt.Sprintf("%s %s (%s:%s)", gr.symbol, verb, gr.file, gr.lineList())
}

// Impact describes what depends on s. Dependants inside skipFiles are counted
// but not listed: a reviewer already sees them.
func (g *Graph) Impact(s *Symbol, skipFiles map[string]bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s (%s:%d-%d)\n", s.Kind, s.ID, s.File, s.Line, s.End)
	if len(s.Activities) > 0 {
		fmt.Fprintf(&b, "  Registered as activity %s.\n", strings.Join(s.Activities, ", "))
	}
	if len(s.Workflows) > 0 {
		fmt.Fprintf(&b, "  Registered as workflow %s.\n", strings.Join(s.Workflows, ", "))
	}

	uses := g.uses(s.ID)
	outside := slices.DeleteFunc(slices.Clone(uses), func(e Edge) bool { return skipFiles[e.File] })
	groups := groupEdges(outside)
	switch {
	case len(uses) == 0 && s.Kind == KindFunc && len(s.Routes) == 0 && len(s.Workflows) == 0:
		b.WriteString("  Nothing in this module calls it.\n")
	case len(groups) > 0:
		fmt.Fprintf(&b, "  Used in %d place(s)", len(outside))
		if n := len(uses) - len(outside); n > 0 {
			fmt.Fprintf(&b, ", not counting %d in the changed files", n)
		}
		b.WriteString(":\n")
		for _, gr := range groups[:min(len(groups), maxGroups)] {
			fmt.Fprintf(&b, "  - %s\n", gr)
		}
		if more := moreIn(groups); more != "" {
			fmt.Fprintf(&b, "  -%s\n", more)
		}
	}
	if s.Kind != KindFunc {
		return b.String()
	}
	routes, workflows := g.entryPoints(s.ID)
	writeList(&b, "Reached from HTTP", routes)
	writeList(&b, "Reached from workflow", workflows)
	var reads, writes []string
	tables := g.tablesOf(s.ID)
	for _, t := range slices.Sorted(maps.Keys(tables)) {
		if tables[t] {
			writes = append(writes, t)
		} else {
			reads = append(reads, t)
		}
	}
	writeList(&b, "Writes tables", writes)
	writeList(&b, "Reads tables", reads)
	return b.String()
}

func writeList(b *strings.Builder, label string, items []string) {
	if len(items) == 0 {
		return
	}
	shown := strings.Join(items[:min(len(items), maxEntries)], ", ")
	if more := len(items) - maxEntries; more > 0 {
		shown += fmt.Sprintf(" and %d more", more)
	}
	fmt.Fprintf(b, "  %s: %s.\n", label, shown)
}

// Links describes both sides of a Temporal name: an activity, a workflow, a
// signal or a query.
func (g *Graph) Links(name string) string {
	var b strings.Builder
	for _, id := range slices.Sorted(maps.Keys(g.Symbols)) {
		s := g.Symbols[id]
		if slices.Contains(s.Activities, name) || slices.Contains(s.Workflows, name) || (s.Name() == name && len(s.Workflows) > 0) {
			b.WriteString(g.Impact(s, nil))
			if len(s.Workflows) > 0 {
				var starts []string
				for _, e := range g.Outgoing(id) {
					if e.Kind == EdgeActivity || e.Kind == EdgeChild {
						starts = append(starts, g.Symbols[e.To].Name())
					}
				}
				slices.Sort(starts)
				writeList(&b, "Starts", slices.Compact(starts))
			}
		}
	}
	for what, m := range map[string]map[string]*Channel{"signal": g.Signals, "query": g.Queries} {
		c := m[name]
		if c == nil {
			continue
		}
		fmt.Fprintf(&b, "%s %q\n", what, name)
		writeSites(&b, "Sent by", c.Senders)
		writeSites(&b, "Received by", c.Receivers)
	}
	return b.String()
}

// TableUsers describes which code reads and writes a table.
func (g *Graph) TableUsers(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	var b strings.Builder
	for _, table := range slices.Sorted(maps.Keys(g.Tables)) {
		if table != name && !strings.HasSuffix(table, "."+name) {
			continue
		}
		var reads, writes []Site
		for _, u := range g.Tables[table] {
			if u.Write {
				writes = append(writes, u.Site)
			} else {
				reads = append(reads, u.Site)
			}
		}
		fmt.Fprintf(&b, "table %s\n", table)
		writeSites(&b, "Written by", writes)
		writeSites(&b, "Read by", reads)
	}
	return b.String()
}

func writeSites(b *strings.Builder, label string, sites []Site) {
	if len(sites) == 0 {
		fmt.Fprintf(b, "  %s: nothing in this module.\n", label)
		return
	}
	fmt.Fprintf(b, "  %s:\n", label)
	const most = 25
	for _, s := range sites[:min(len(sites), most)] {
		fmt.Fprintf(b, "  - %s (%s:%d)\n", s.Symbol, s.File, s.Line)
	}
	if more := len(sites) - most; more > 0 {
		fmt.Fprintf(b, "  - and %d more\n", more)
	}
}

// Describe answers a lookup by name. Many matches are listed, not described.
func (g *Graph) Describe(query string) string {
	found := g.Find(query)
	if len(found) == 0 {
		return fmt.Sprintf("Nothing named %q in this module. Try \"Type.Method\", \"Func\" or \"path/file.go:line\".", query)
	}
	const most = 4
	if len(found) > most {
		var b strings.Builder
		fmt.Fprintf(&b, "%d symbols match %q. Ask again with one of these names:\n", len(found), query)
		for _, s := range found[:min(len(found), 40)] {
			fmt.Fprintf(&b, "- %s (%s:%d), used in %d place(s)\n", s.ID, s.File, s.Line, len(g.uses(s.ID)))
		}
		return b.String()
	}
	var parts []string
	for _, s := range found {
		parts = append(parts, g.Impact(s, nil))
	}
	return strings.Join(parts, "\n")
}

// RouteList lists the HTTP routes whose method and path contain filter, one per
// line with the function that serves them. An empty filter lists them all.
func (g *Graph) RouteList(filter string) string {
	filter = strings.ToLower(strings.TrimSpace(filter))
	var lines []string
	for _, s := range g.Symbols {
		for _, r := range s.Routes {
			if strings.Contains(strings.ToLower(r), filter) {
				lines = append(lines, fmt.Sprintf("%s: %s (%s:%d)\n", r, s.ID, s.File, s.Line))
			}
		}
	}
	slices.Sort(lines)
	hidden := max(len(lines)-maxRoutes, 0)
	text := strings.Join(lines[:len(lines)-hidden], "")
	if hidden > 0 {
		text += fmt.Sprintf("%d more; give a longer part of the path.\n", hidden)
	}
	return text
}
