// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package llmloop

import (
	"encoding/json"
	"fmt"
	"math/bits"
	"regexp"
	"strconv"
	"strings"

	"github.com/alibaba/open-code-review/internal/llm"
	"github.com/alibaba/open-code-review/internal/tool"
)

// maxRepeatRounds is how many rounds in a row may consist only of lookups the
// model already made, or findings it already submitted, before the conversation goes to its final round.
const maxRepeatRounds = 3

// A model can also alternate between repeats and calls it changes a little each
// time. Then this many repeating rounds among the last 16 end the lookups.
const maxRecentRepeats = 8

// maxSameSearch is how often one text may be searched for with different file
// filters or options before a further search counts as a repeat.
const maxSameSearch = 5

const repeatMessage = "You already made this exact call and its result is still in this conversation. " +
	"The code has not changed, so the answer is the same. Do not repeat it. " +
	"Look up something else, submit a finding, or call task_done."

const repeatFinalMessage = "You keep repeating lookups whose results you already have. " +
	"Submit every finding you have not reported yet and call task_done in the same reply."

const linesKnownMessage = "All of these lines are already in this conversation, from your earlier file_read calls. " +
	"The code has not changed. Do not read them again. " +
	"Look up something else, submit a finding, or call task_done."

const findingKnownMessage = "This finding is already recorded. Do not submit it again. " +
	"Submit a different finding, or call task_done."

const sameCodeMessage = "You already submitted a finding for the same code. " +
	"Do not reword or correct findings that are recorded. If you have no different finding, call task_done."

const sameSearchMessage = "You keep searching for the same text with different file_patterns or options. " +
	"If you have enough to decide, submit your findings and call task_done. Otherwise search for something more specific."

const finishMessage = "Your findings so far are recorded. Submit any that are missing, then call task_done. No other tool is available."

// repeatRounds tracks which of the recent rounds brought nothing new, the
// latest round in the lowest bit.
type repeatRounds uint16

// add records a round and reports whether the model is going round in circles.
func (r *repeatRounds) add(repeated bool) bool {
	*r <<= 1
	if repeated {
		*r |= 1
	}
	const inARow = 1<<maxRepeatRounds - 1
	return *r&inARow == inARow || bits.OnesCount16(uint16(*r)) >= maxRecentRepeats
}

// repeatGuard recognises calls that bring one conversation no further: lookups
// it already made and findings it already submitted. The code under review does
// not change during a run, so a lookup's answer cannot differ.
type repeatGuard struct {
	resultID map[string]string // lookup signature to the ID of the call that answered it
	reads    []readLines
	searches map[string]int  // searches run, by their text
	findings map[string]bool // submitted findings, by content and by the code they are about
}

// readLines is a range of lines that one file_read call returned.
type readLines struct {
	callID     string
	source     string // the arguments that select the file
	start, end int
	total      int // lines in the file
}

func newRepeatGuard() *repeatGuard {
	return &repeatGuard{resultID: map[string]string{}, searches: map[string]int{}, findings: map[string]bool{}}
}

// answer returns what to tell the model in place of running call, and whether
// call is a repeat at all. A lookup counts only while messages still hold its
// result: compression may have removed it, and then the call must run again.
func (g *repeatGuard) answer(call llm.ToolCall, messages []llm.Message, taskKey string) (string, bool) {
	if call.Function.Name == tool.CodeComment.Name() {
		contents, _ := findingKeys(call, taskKey)
		return findingKnownMessage, g.hasFindings(contents)
	}
	present := make(map[string]bool)
	for _, m := range messages {
		if m.Role == "tool" {
			present[m.ToolCallID] = true
		}
	}
	signature, ok := lookupSignature(call)
	if !ok {
		return "", false
	}
	if id, ok := g.resultID[signature]; ok && present[id] {
		return repeatMessage, true
	}
	return linesKnownMessage, g.linesKnown(call, present)
}

// remember records an executed call. It returns a warning for the model if the
// call was new but brought it hardly further: findings only about code that
// already has one, or one more search for the same text. The
// result stands, but a model that does nothing else is going round in circles.
func (g *repeatGuard) remember(call llm.ToolCall, result, taskKey string) string {
	if result == "" || strings.HasPrefix(result, "Error") {
		return ""
	}
	if call.Function.Name == tool.CodeComment.Name() {
		contents, places := findingKeys(call, taskKey)
		sameCode := g.hasFindings(places)
		for _, key := range append(contents, places...) {
			g.findings[key] = true
		}
		if sameCode {
			return sameCodeMessage
		}
		return ""
	}
	signature, ok := lookupSignature(call)
	if !ok {
		return ""
	}
	g.resultID[signature] = call.ID
	if source, _, _, ok := readRequest(call); ok {
		lines := readLines{callID: call.ID, source: source}
		if parseReadHeader(result, &lines) {
			g.reads = append(g.reads, lines)
		}
	}
	if text, ok := searchText(call); ok {
		g.searches[text]++
		if g.searches[text] > maxSameSearch {
			return sameSearchMessage
		}
	}
	return ""
}

// searchText returns the text a code_search looks for.
func searchText(call llm.ToolCall) (string, bool) {
	if call.Function.Name != tool.CodeSearch.Name() {
		return "", false
	}
	var args struct {
		SearchText string `json:"search_text"`
	}
	err := json.Unmarshal([]byte(call.Function.Arguments), &args)
	return args.SearchText, err == nil && args.SearchText != ""
}

func (g *repeatGuard) hasFindings(keys []string) bool {
	for _, key := range keys {
		if key == "" || !g.findings[key] {
			return false
		}
	}
	return len(keys) > 0
}

// findingKeys returns, for each finding in a code_comment call, a key for its
// exact content and one for the code it is about. The latter is empty when the
// finding quotes no code.
func findingKeys(call llm.ToolCall, taskKey string) (contents, places []string) {
	var args map[string]any
	if err := json.Unmarshal([]byte(call.Function.Arguments), &args); err != nil {
		return nil, nil
	}
	comments, _, _ := tool.ParseCommentsWithPath(args, taskKey)
	for _, c := range comments {
		code := strings.Join(strings.Fields(c.ExistingCode), " ")
		contents = append(contents, fmt.Sprintf("content %q %q %q", c.Path, code, c.Content))
		place := ""
		if code != "" {
			place = fmt.Sprintf("place %q %q", c.Path, code)
		}
		places = append(places, place)
	}
	return contents, places
}

// linesKnown reports whether earlier reads that are still present returned
// every line that call asks for.
func (g *repeatGuard) linesKnown(call llm.ToolCall, present map[string]bool) bool {
	source, next, end, ok := readRequest(call)
	if !ok {
		return false
	}
	for {
		reached := next
		for _, lines := range g.reads {
			if lines.source != source || !present[lines.callID] {
				continue
			}
			if end == 0 || end > lines.total {
				end = lines.total
			}
			if lines.start <= next && lines.end >= next {
				reached = max(reached, lines.end+1)
			}
		}
		if reached == next {
			return false
		}
		if reached > end {
			return true
		}
		next = reached
	}
}

// readRequest splits a file_read call into the lines it asks for and the
// remaining arguments, which select the file. end is 0 for the end of the file.
func readRequest(call llm.ToolCall) (source string, start, end int, ok bool) {
	if call.Function.Name != tool.FileRead.Name() {
		return "", 0, 0, false
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(call.Function.Arguments), &args); err != nil {
		return "", 0, 0, false
	}
	start, startErr := tool.ParseFileReadLine("start_line", args["start_line"])
	end, endErr := tool.ParseFileReadLine("end_line", args["end_line"])
	start, end = max(start, 1), max(end, 0)
	if startErr != nil || endErr != nil || (end > 0 && end < start) {
		return "", 0, 0, false
	}
	delete(args, "start_line")
	delete(args, "end_line")
	canonical, err := json.Marshal(args)
	return string(canonical), start, end, err == nil
}

var readHeader = regexp.MustCompile(`^File: .* \(Total lines: (\d+)\)\nIS_TRUNCATED: \w+\nLINE_RANGE: (\d+)-(\d+)\n`)

func parseReadHeader(result string, lines *readLines) bool {
	m := readHeader.FindStringSubmatch(result)
	if m == nil {
		return false
	}
	for i, field := range []*int{&lines.total, &lines.start, &lines.end} {
		value, err := strconv.Atoi(m[i+1])
		if err != nil {
			return false
		}
		*field = value
	}
	return true
}

// lookupSignature identifies a read-only call by its name and arguments,
// whatever the order of the arguments.
func lookupSignature(call llm.ToolCall) (string, bool) {
	switch call.Function.Name {
	case tool.CodeSearch.Name(), tool.FileRead.Name(), tool.FileFind.Name(), tool.FileReadDiff.Name():
	default:
		return "", false
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(call.Function.Arguments), &args); err != nil {
		return "", false
	}
	canonical, err := json.Marshal(args)
	if err != nil {
		return "", false
	}
	return fmt.Sprintf("%s %s", call.Function.Name, canonical), true
}
