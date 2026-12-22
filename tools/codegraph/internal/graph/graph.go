// Package graph builds a dependency graph of one Go module by static analysis.
//
// It links functions, types, struct fields, constants and variables to the code
// that uses them, and adds the links that a text search cannot follow: Temporal
// activities and workflows started by name, signals and queries, interface
// implementations, HTTP routes and SQL tables.
package graph

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
)

// Kind tells what a Symbol is.
type Kind string

const (
	KindFunc  Kind = "func"
	KindType  Kind = "type"
	KindField Kind = "field"
	KindConst Kind = "const"
	KindVar   Kind = "var"
)

// Symbol is one package-level declaration, method or struct field.
type Symbol struct {
	// ID is the package directory followed by the name, for example
	// "repo/postgres.CustomerRepository.Create".
	ID        string `json:"id"`
	Kind      Kind   `json:"kind"`
	File      string `json:"file"`
	Line      int    `json:"line"`
	End       int    `json:"end"`
	Generated bool   `json:"generated,omitempty"`
	// Activities and Workflows are the names this function is registered under.
	Activities []string `json:"activities,omitempty"`
	Workflows  []string `json:"workflows,omitempty"`
	// Routes are the HTTP endpoints it serves, such as "POST /customers".
	Routes []string `json:"routes,omitempty"`
}

// Name returns the ID without its package directory: "CustomerRepository.Create".
func (s *Symbol) Name() string {
	id := s.ID[strings.LastIndexByte(s.ID, '/')+1:]
	_, name, _ := strings.Cut(id, ".")
	return name
}

// EdgeKind tells how one symbol depends on another.
type EdgeKind string

const (
	EdgeCall EdgeKind = "call"
	// EdgeUse is any other mention: a method value, a type, a field, a constant.
	EdgeUse EdgeKind = "use"
	// EdgeInterface leads from an interface method to a method that implements it.
	EdgeInterface EdgeKind = "implements"
	EdgeActivity  EdgeKind = "activity"
	EdgeChild     EdgeKind = "child workflow"
	EdgeStart     EdgeKind = "starts workflow"
	// EdgeRegister marks worker registration and routing, which is wiring and
	// not a use of the function's result.
	EdgeRegister EdgeKind = "register"
)

// Site is a place in the code.
type Site struct {
	Symbol string `json:"symbol"` // enclosing declaration
	File   string `json:"file"`
	Line   int    `json:"line"`
}

// Edge says that the code at Site depends on To.
type Edge struct {
	Site
	To   string   `json:"to"`
	Kind EdgeKind `json:"kind"`
}

// Channel collects both ends of a signal or query name.
type Channel struct {
	Senders   []Site `json:"senders,omitempty"`
	Receivers []Site `json:"receivers,omitempty"`
}

// TableUse is one statement on a SQL table.
type TableUse struct {
	Site
	Write bool `json:"write"`
}

// Problem is a broken link that the compiler cannot see.
type Problem struct {
	Site
	Message string `json:"message"`
}

// Graph is the finished index.
type Graph struct {
	Module   string
	Symbols  map[string]*Symbol
	Signals  map[string]*Channel
	Queries  map[string]*Channel
	Tables   map[string][]TableUse
	Problems []Problem

	incoming map[string][]Edge
	outgoing map[string][]Edge
	seen     map[Edge]bool
}

func newGraph(module string) *Graph {
	return &Graph{
		Module:   module,
		Symbols:  map[string]*Symbol{},
		Signals:  map[string]*Channel{},
		Queries:  map[string]*Channel{},
		Tables:   map[string][]TableUse{},
		incoming: map[string][]Edge{},
		outgoing: map[string][]Edge{},
		seen:     map[Edge]bool{},
	}
}

func (g *Graph) addEdge(e Edge) {
	if e.Symbol == e.To || g.seen[e] {
		return
	}
	g.seen[e] = true
	g.incoming[e.To] = append(g.incoming[e.To], e)
	g.outgoing[e.Symbol] = append(g.outgoing[e.Symbol], e)
}

// Incoming returns the edges that lead to id, in file order.
func (g *Graph) Incoming(id string) []Edge { return g.incoming[id] }

// Outgoing returns the edges that start in id, in file order.
func (g *Graph) Outgoing(id string) []Edge { return g.outgoing[id] }

// Edges returns the total number of edges.
func (g *Graph) Edges() int { return len(g.seen) }

func (g *Graph) sort() {
	order := func(a, b Site) int {
		return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line), cmp.Compare(a.Symbol, b.Symbol))
	}
	for _, m := range []map[string][]Edge{g.incoming, g.outgoing} {
		for _, edges := range m {
			slices.SortFunc(edges, func(a, b Edge) int {
				return cmp.Or(order(a.Site, b.Site), cmp.Compare(a.To, b.To), cmp.Compare(a.Kind, b.Kind))
			})
		}
	}
	for _, m := range []map[string]*Channel{g.Signals, g.Queries} {
		for _, c := range m {
			slices.SortFunc(c.Senders, order)
			slices.SortFunc(c.Receivers, order)
		}
	}
	for _, uses := range g.Tables {
		slices.SortFunc(uses, func(a, b TableUse) int { return order(a.Site, b.Site) })
	}
	slices.SortFunc(g.Problems, func(a, b Problem) int {
		return cmp.Or(order(a.Site, b.Site), cmp.Compare(a.Message, b.Message))
	})
	for _, s := range g.Symbols {
		slices.Sort(s.Routes)
		s.Routes = slices.Compact(s.Routes)
		slices.Sort(s.Activities)
		s.Activities = slices.Compact(s.Activities)
		slices.Sort(s.Workflows)
		s.Workflows = slices.Compact(s.Workflows)
	}
}

// Find resolves what a person or a model types for a symbol: a full ID, a name
// such as "Repo.Create" or "Create", or a position "path/file.go:120". Several
// symbols can match a short name.
func (g *Graph) Find(query string) []*Symbol {
	query = strings.TrimSpace(query)
	query = strings.NewReplacer("(", "", ")", "", "*", "").Replace(query)
	if s := g.Symbols[query]; s != nil {
		return []*Symbol{s}
	}
	if file, line, ok := parsePosition(query); ok {
		if s := g.at(file, line); s != nil {
			return []*Symbol{s}
		}
		return nil
	}
	var out []*Symbol
	for id, s := range g.Symbols {
		if strings.HasSuffix(id, "."+query) || strings.HasSuffix(id, "/"+query) ||
			slices.Contains(s.Activities, query) || slices.Contains(s.Workflows, query) {
			out = append(out, s)
		}
	}
	// A method or type is what people mean; fields share many names.
	if slices.ContainsFunc(out, func(s *Symbol) bool { return s.Kind != KindField }) {
		out = slices.DeleteFunc(out, func(s *Symbol) bool { return s.Kind == KindField })
	}
	slices.SortFunc(out, func(a, b *Symbol) int { return cmp.Compare(a.ID, b.ID) })
	return out
}

// at returns the innermost symbol whose lines include line.
func (g *Graph) at(file string, line int) *Symbol {
	var best *Symbol
	for _, s := range g.Symbols {
		if s.File != file || line < s.Line || line > s.End {
			continue
		}
		if best == nil || s.End-s.Line < best.End-best.Line || (s.End-s.Line == best.End-best.Line && s.ID < best.ID) {
			best = s
		}
	}
	return best
}

func parsePosition(q string) (file string, line int, ok bool) {
	file, num, found := strings.Cut(q, ":")
	if !found || !strings.HasSuffix(file, ".go") {
		return "", 0, false
	}
	line, err := strconv.Atoi(num)
	return strings.TrimPrefix(file, "./"), line, err == nil
}
