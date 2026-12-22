package graph

import (
	"cmp"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Changes maps a file to the changed line numbers in its new version.
type Changes map[string][]int

var hunkHeader = regexp.MustCompile(`^@@ -\d+(?:,\d+)? \+(\d+)(?:,(\d+))? @@`)

// ParseDiff reads "git diff --unified=0" output. A pure deletion counts as a
// change of the line it followed. Added blank and comment lines do not count.
func ParseDiff(diff string) Changes {
	out := Changes{}
	file, line := "", 0
	inHunk := false
	for text := range strings.Lines(diff) {
		text = strings.TrimRight(text, "\r\n")
		if strings.HasPrefix(text, "diff --git ") {
			file, inHunk = "", false
			continue
		}
		if !inHunk && strings.HasPrefix(text, "+++ ") {
			file = strings.TrimPrefix(strings.TrimPrefix(text, "+++ "), "b/")
			if file == "/dev/null" {
				file = ""
			} else {
				out[file] = nil
			}
			continue
		}
		if m := hunkHeader.FindStringSubmatch(text); m != nil {
			inHunk = true
			line, _ = strconv.Atoi(m[1])
			if m[2] == "0" && file != "" {
				out[file] = append(out[file], max(line, 1))
			}
			continue
		}
		if !inHunk || !strings.HasPrefix(text, "+") {
			continue
		}
		if code := strings.TrimSpace(text[1:]); code != "" && !strings.HasPrefix(code, "//") && file != "" {
			out[file] = append(out[file], line)
		}
		line++
	}
	return out
}

// Changed returns the declarations that contain a changed line.
func (g *Graph) Changed(c Changes) []*Symbol {
	var out []*Symbol
	for file, lines := range c {
		for _, line := range lines {
			if s := g.at(file, line); s != nil && !s.Generated && !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
	}
	slices.SortFunc(out, func(a, b *Symbol) int {
		return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line))
	})
	return out
}

// NewProblems returns the problems of g that base does not have. Line numbers
// are ignored, since a diff moves them.
func (g *Graph) NewProblems(base *Graph) []Problem {
	if base == nil {
		return g.Problems
	}
	type key struct{ symbol, message string }
	left := map[key]int{}
	for _, p := range base.Problems {
		left[key{p.Symbol, p.Message}]++
	}
	var out []Problem
	for _, p := range g.Problems {
		k := key{p.Symbol, p.Message}
		if left[k] > 0 {
			left[k]--
			continue
		}
		out = append(out, p)
	}
	out = append(out, splitChannels("signal", base.Signals, g.Signals)...)
	return append(out, splitChannels("query", base.Queries, g.Queries)...)
}

// splitChannels finds names that one side stopped using while the other side
// still does, which happens when only one of two spellings is renamed. A name
// with a side that is empty now is already a Problem of its own.
func splitChannels(what string, before, after map[string]*Channel) []Problem {
	var out []Problem
	for _, name := range slices.Sorted(maps.Keys(before)) {
		now := after[name]
		if now == nil || len(now.Senders) == 0 || len(now.Receivers) == 0 {
			continue
		}
		report := func(old, current, other []Site, did, still string) {
			kept := symbolsOf(current)
			for _, s := range old {
				if !slices.Contains(kept, s.Symbol) {
					out = append(out, Problem{s, fmt.Sprintf("%s %q is no longer %s here, but %s still %s it",
						what, name, did, placesOf(other), still)})
				}
			}
		}
		report(before[name].Senders, now.Senders, now.Receivers, "sent", "awaits")
		report(before[name].Receivers, now.Receivers, now.Senders, "awaited", "sends")
	}
	return out
}

// placesOf names each declaration once, with the first place in it.
func placesOf(sites []Site) string {
	var seen, out []string
	for _, s := range sites {
		if !slices.Contains(seen, s.Symbol) {
			seen = append(seen, s.Symbol)
			out = append(out, fmt.Sprintf("%s (%s:%d)", s.Symbol, s.File, s.Line))
		}
	}
	return strings.Join(out, ", ")
}

func symbolsOf(sites []Site) []string {
	var out []string
	for _, s := range sites {
		if !slices.Contains(out, s.Symbol) {
			out = append(out, s.Symbol)
		}
	}
	return out
}

const backgroundHeader = `Dependencies of the changed code, found by static analysis of the whole module.
They show code outside this diff that relies on it. Use them to judge whether a
change breaks a caller, and open the named file before you report anything.
Comment only on code in the diff.
`

// Background writes the review context for a diff, at most limit bytes long.
// It returns "" when nothing outside the changed files depends on the change.
func (g *Graph) Background(c Changes, problems []Problem, limit int) string {
	files := map[string]bool{}
	for f := range c {
		files[f] = true
	}
	type entry struct {
		text   string
		weight int
	}
	var entries []entry
	for _, s := range g.Changed(c) {
		weight := 0
		for _, e := range g.uses(s.ID) {
			if files[e.File] {
				continue
			}
			weight++
			if e.Kind == EdgeActivity || e.Kind == EdgeChild || e.Kind == EdgeStart {
				weight += 10 // a text search does not find these
			}
		}
		if weight > 0 {
			entries = append(entries, entry{g.Impact(s, files), weight})
		}
	}
	if len(entries) == 0 && len(problems) == 0 {
		return ""
	}
	slices.SortStableFunc(entries, func(a, b entry) int { return cmp.Compare(b.weight, a.weight) })

	var b strings.Builder
	b.WriteString(backgroundHeader)
	if len(problems) > 0 {
		b.WriteString("\nBroken links that this change introduces:\n")
		writeProblems(&b, problems)
	}
	for i, e := range entries {
		if b.Len()+len(e.text)+80 > limit {
			fmt.Fprintf(&b, "\n%d more changed declaration(s) have dependants. Ask impact_of for them.\n", len(entries)-i)
			break
		}
		b.WriteString("\n" + e.text)
	}
	return b.String()
}

// writeProblems prints each message once, followed by all its places.
func writeProblems(b *strings.Builder, problems []Problem) {
	var messages []string
	places := map[string][]Edge{}
	for _, p := range problems {
		if places[p.Message] == nil {
			messages = append(messages, p.Message)
		}
		places[p.Message] = append(places[p.Message], Edge{Site: p.Site})
	}
	const most = 10
	for i, message := range messages {
		if i == most {
			fmt.Fprintf(b, "- and %d more\n", len(messages)-i)
			return
		}
		var at []string
		groups := groupEdges(places[message])
		for _, gr := range groups[:min(len(groups), maxGroups)] {
			at = append(at, fmt.Sprintf("%s (%s:%s)", gr.symbol, gr.file, gr.lineList()))
		}
		fmt.Fprintf(b, "- %s: %s%s\n", message, strings.Join(at, ", "), moreIn(groups))
	}
}
