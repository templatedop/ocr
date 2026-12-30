package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"codegraph/internal/graph"
)

func repo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	put := func(name, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	put("go.mod", "module shop\n")
	put("lib/lib.go", "package lib\n\nfunc Rate() int { return 1 }\n")
	put("use/use.go", "package use\n\nimport \"shop/lib\"\n\nfunc Price() int { return lib.Rate() }\n")
	run("init", "-q")
	run("add", ".")
	run("commit", "-qm", "one")
	put("lib/lib.go", "package lib\n\nfunc Rate() int { return 100 }\n")
	run("commit", "-qam", "two")
	return dir
}

func TestBackgroundCommand(t *testing.T) {
	dir := repo(t)
	file := filepath.Join(t.TempDir(), "context.md")
	if err := run(t.Context(), []string{"background", "--repo", dir, "--from", "HEAD~1", "--to", "HEAD", "--out", file}, nil); err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(text), "use.Price calls it (use/use.go:5)") {
		t.Errorf("context = %s", text)
	}
}

func TestCommands(t *testing.T) {
	dir := repo(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"stats", "--repo", dir}, "module shop"},
		{[]string{"impact", "--repo", dir, "--ref", "HEAD", "Rate"}, "use.Price calls it"},
		{[]string{"links", "--repo", dir, "nope"}, "No activity"},
		{[]string{"table", "--repo", dir, "nope"}, "No SQL"},
		{[]string{"check", "--repo", dir}, ""},
		{[]string{"routes", "--repo", dir}, "No HTTP route"},
		{[]string{"help"}, "codegraph shows"},
	} {
		var out bytes.Buffer
		if err := run(t.Context(), tc.args, &out); err != nil {
			t.Errorf("%v: %v", tc.args, err)
		}
		if !strings.Contains(out.String(), tc.want) {
			t.Errorf("%v: output %q, want %q", tc.args, out.String(), tc.want)
		}
	}
	for _, args := range [][]string{nil, {"nope"}, {"stats", "--bad"}, {"background", "--repo", dir}, {"stats", "--repo", dir, "--ref", "no-such-ref"}, {"stats", "--repo", dir, "--ref", "--output=x"}} {
		if err := run(t.Context(), args, &bytes.Buffer{}); err == nil {
			t.Errorf("%v: want an error", args)
		}
	}
}

func TestServer(t *testing.T) {
	dir := repo(t)
	server := newServer(func() (*graph.Graph, error) { return graph.Build(dir) })
	serverSide, clientSide := mcp.NewInMemoryTransports()
	if _, err := server.Connect(t.Context(), serverSide, nil); err != nil {
		t.Fatal(err)
	}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(t.Context(), clientSide, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	tools, err := session.ListTools(t.Context(), nil)
	if err != nil || len(tools.Tools) != 4 {
		t.Fatalf("tools = %v, err = %v", tools, err)
	}
	res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "impact_of", Arguments: map[string]any{"name": "Rate"}})
	if err != nil {
		t.Fatal(err)
	}
	if text := res.Content[0].(*mcp.TextContent).Text; res.IsError || !strings.Contains(text, "use.Price calls it") {
		t.Errorf("answer = %q", text)
	}
}
