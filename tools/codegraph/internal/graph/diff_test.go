package graph

import (
	"slices"
	"strings"
	"testing"
)

const sampleDiff = `diff --git a/activities/a.go b/activities/a.go
--- a/activities/a.go
+++ b/activities/a.go
@@ -20 +20 @@ type Acts struct{ R Saver }
-old
+func (a *Acts) UpdateStatus(ctx context.Context, in Input) error { return a.R.Save(ctx, in.ID) }
@@ -21,0 +22,2 @@
+// only a comment
+
@@ -30,2 +33,0 @@
-gone
-gone
diff --git a/x.go b/x.go
--- a/x.go
+++ /dev/null
@@ -1 +0,0 @@
-package x
`

func TestParseDiff(t *testing.T) {
	got := ParseDiff(sampleDiff)
	if len(got) != 1 || !slices.Equal(got["activities/a.go"], []int{20, 33}) {
		t.Errorf("changes = %v, want lines 20 and 33 of a.go", got)
	}
}

func TestParseDiff_AddedLineThatLooksLikeAHeader(t *testing.T) {
	got := ParseDiff("diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,0 +2 @@\n+++ b/evil.go\n")
	if _, ok := got["evil.go"]; ok || !slices.Equal(got["a.go"], []int{2}) {
		t.Errorf("changes = %v", got)
	}
}

func TestBackground(t *testing.T) {
	g := index(t, nil)
	c := Changes{"activities/a.go": {20}}
	got := g.Background(c, nil, 6000)
	if !strings.Contains(got, "workflows.Order starts it as an activity") {
		t.Errorf("background lacks the workflow:\n%s", got)
	}
	if got := g.Background(Changes{"repo/repo.go": {18}}, nil, 6000); got != "" {
		t.Errorf("a function without dependants needs no context, got:\n%s", got)
	}
	if got := g.Background(c, nil, len(backgroundHeader)+100); !strings.Contains(got, "1 more changed declaration") || strings.Contains(got, "Registered as") {
		t.Errorf("limit is not respected:\n%s", got)
	}
}

func TestNewProblems_OnlyWhatTheDiffBroke(t *testing.T) {
	before := index(t, nil)
	after := index(t, map[string]string{
		"main.go": strings.Replace(module["main.go"], `Name: "OrderStatus"`, `Name: "OrderStatusV2"`, 1),
	})
	got := after.NewProblems(before)
	if len(got) == 0 {
		t.Fatal("renaming a registration breaks the workflows that use the old name")
	}
	for _, p := range got {
		if !strings.Contains(p.Message, `"OrderStatus" is started by name, but nothing`) {
			t.Errorf("unexpected problem: %+v", p)
		}
	}
	if same := before.NewProblems(before); len(same) != 0 {
		t.Errorf("nothing changed, got %v", same)
	}
	text := after.Background(Changes{"main.go": {15}}, got, 6000)
	if !strings.Contains(text, "Broken links that this change introduces") {
		t.Errorf("background lacks the broken link:\n%s", text)
	}
}

func TestNewProblems_SignalRenamedOnOneSide(t *testing.T) {
	listener := "package workflows\n\nimport \"go.temporal.io/sdk/workflow\"\n\n" +
		"func Other(ctx workflow.Context) { workflow.GetSignalChannel(ctx, \"paid\") }\n\n" +
		"func Resend(ctx workflow.Context) { workflow.SignalExternalWorkflow(ctx, \"id\", \"\", \"paid\", nil) }\n"
	before := index(t, map[string]string{"workflows/other.go": listener})
	after := index(t, map[string]string{
		"workflows/other.go": listener,
		"workflows/w.go":     strings.Replace(module["workflows/w.go"], `SignalPaid = "paid"`, `SignalPaid = "payed"`, 1),
	})
	var text string
	for _, p := range after.NewProblems(before) {
		text += p.Symbol + ": " + p.Message + "\n"
	}
	if !strings.Contains(text, `handler.H.Create: signal "paid" is no longer sent here, but workflows.Other (workflows/other.go:5) still awaits it`) {
		t.Errorf("problems:\n%s", text)
	}
	if !strings.Contains(text, `workflows.Order: signal "paid" is no longer awaited here, but workflows.Resend (workflows/other.go:7) still sends it`) {
		t.Errorf("problems:\n%s", text)
	}
}

func TestNewProblems_DeletedSenderIsReportedToo(t *testing.T) {
	before := index(t, nil)
	after := index(t, map[string]string{
		"handler/h.go": strings.Replace(module["handler/h.go"], `h.c.SignalWorkflow(ctx, "id", "", workflows.SignalPaid, nil)`, "", 1),
	})
	var text string
	for _, p := range after.NewProblems(before) {
		text += p.Message + "\n"
	}
	if !strings.Contains(text, `signal "paid" is awaited, but nothing in this module sends it`) {
		t.Errorf("problems:\n%s", text)
	}
}

func TestBackground_GroupsRepeatedProblems(t *testing.T) {
	g := index(t, nil)
	p := func(symbol, file string, line int) Problem {
		return Problem{Site{symbol, file, line}, "activity is gone"}
	}
	got := g.Background(Changes{"main.go": {15}}, []Problem{p("w.A", "a.go", 1), p("w.A", "a.go", 5), p("w.B", "b.go", 7)}, 6000)
	if want := "- activity is gone: w.A (a.go:1, 5), w.B (b.go:7)\n"; !strings.Contains(got, want) {
		t.Errorf("background lacks %q:\n%s", want, got)
	}
}
