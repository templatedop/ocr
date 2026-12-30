// Command codegraph answers "what depends on this code?" for a Go module. It
// runs on its own or as an MCP server for a code review tool.
package main

import (
	"archive/tar"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"

	"codegraph/internal/graph"
)

const usage = `codegraph shows what depends on Go code, without a model and without the network.

  codegraph stats      [--repo DIR] [--ref REF]
  codegraph impact     [--repo DIR] [--ref REF] NAME...
  codegraph links      [--repo DIR] [--ref REF] NAME...
  codegraph table      [--repo DIR] [--ref REF] TABLE...
  codegraph routes     [--repo DIR] [--ref REF] [PART OF A PATH...]
  codegraph check      [--repo DIR] [--ref REF]
  codegraph background [--repo DIR] --from REF [--to REF] [--limit BYTES] [--out FILE]
  codegraph serve      [--repo DIR] [--ref REF]

DIR is the folder with go.mod. Without REF the files on disk are read.
serve speaks MCP on standard input and output.
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "codegraph:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("no command given\n\n%s", usage)
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	repo := fs.String("repo", ".", "")
	ref := fs.String("ref", "", "")
	from := fs.String("from", "", "")
	to := fs.String("to", "", "")
	limit := fs.Int("limit", 6000, "")
	outFile := fs.String("out", "", "")
	if err := fs.Parse(args[1:]); err != nil {
		return fmt.Errorf("%w\n\n%s", err, usage)
	}

	switch args[0] {
	case "help", "-h", "--help":
		_, err := io.WriteString(out, usage)
		return err
	case "background":
		return background(ctx, *repo, *from, *to, *limit, *outFile, out)
	case "serve":
		return serve(ctx, func() (*graph.Graph, error) { return buildAt(ctx, *repo, *ref) })
	case "stats", "impact", "links", "table", "routes", "check":
	default:
		return fmt.Errorf("unknown command %q\n\n%s", args[0], usage)
	}

	g, err := buildAt(ctx, *repo, *ref)
	if err != nil {
		return err
	}
	switch args[0] {
	case "stats":
		fmt.Fprintf(out, "module %s: %d symbols, %d links, %d tables, %d signals, %d broken links\n",
			g.Module, len(g.Symbols), g.Edges(), len(g.Tables), len(g.Signals), len(g.Problems))
	case "check":
		for _, p := range g.Problems {
			fmt.Fprintf(out, "%s:%d: %s\n", p.File, p.Line, p.Message)
		}
	default:
		answer := map[string]func(*graph.Graph, string) string{"impact": (*graph.Graph).Describe, "links": links, "table": tableUsers, "routes": routes}[args[0]]
		names := fs.Args()
		if len(names) == 0 && args[0] == "routes" {
			names = []string{""}
		}
		for _, name := range names {
			fmt.Fprintln(out, answer(g, name))
		}
	}
	return nil
}

func links(g *graph.Graph, name string) string {
	if text := g.Links(name); text != "" {
		return text
	}
	return fmt.Sprintf("No activity, workflow, signal or query is named %q in this module.", name)
}

func tableUsers(g *graph.Graph, name string) string {
	if text := g.TableUsers(name); text != "" {
		return text
	}
	return fmt.Sprintf("No SQL in this module mentions the table %q.", name)
}

func routes(g *graph.Graph, filter string) string {
	if text := g.RouteList(filter); text != "" {
		return text
	}
	return fmt.Sprintf("No HTTP route in this module contains %q.", filter)
}

// background writes the context file for reviewing from..to.
func background(ctx context.Context, repo, from, to string, limit int, outFile string, out io.Writer) error {
	if from == "" {
		return errors.New("background needs --from")
	}
	// The merge base is what review tools compare against.
	base := from
	if text, err := git(ctx, repo, "merge-base", from, orHead(to)); err == nil {
		base = strings.TrimSpace(text)
	}
	args := []string{"diff", "--no-ext-diff", "--no-color", "--unified=0", "--relative", "-M", base}
	if to != "" {
		args = append(args, to)
	}
	diff, err := git(ctx, repo, append(args, "--", "*.go")...)
	if err != nil {
		return err
	}
	head, err := buildAt(ctx, repo, to)
	if err != nil {
		return err
	}
	before, err := buildAt(ctx, repo, base)
	if err != nil {
		fmt.Fprintln(os.Stderr, "codegraph: no graph for the old version, so old broken links are listed too:", err)
	}
	text := head.Background(graph.ParseDiff(diff), head.NewProblems(before), limit)
	if outFile == "" {
		_, err = io.WriteString(out, text)
		return err
	}
	return os.WriteFile(outFile, []byte(text), 0o600)
}

func orHead(ref string) string {
	if ref == "" {
		return "HEAD"
	}
	return ref
}

// buildAt indexes the module on disk, or as it was at ref.
func buildAt(ctx context.Context, repo, ref string) (*graph.Graph, error) {
	if ref == "" {
		return graph.Build(repo)
	}
	dir, err := os.MkdirTemp("", "codegraph-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if err := checkout(ctx, repo, ref, dir); err != nil {
		return nil, err
	}
	return graph.Build(dir)
}

func git(ctx context.Context, repo string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", repo}, args...)...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

// checkout copies the Go, SQL and go.mod files of ref into dir.
func checkout(ctx context.Context, repo, ref, dir string) error {
	if strings.HasPrefix(ref, "-") {
		return fmt.Errorf("invalid ref %q", ref)
	}
	cmd := exec.CommandContext(ctx, "git", "-C", repo, "archive", "--format=tar", ref)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	unpackErr := unpack(pipe, dir)
	if unpackErr != nil {
		_, _ = io.Copy(io.Discard, pipe) // let git finish
	}
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("git archive %s: %w: %s", ref, err, strings.TrimSpace(stderr.String()))
	}
	return unpackErr
}

func unpack(r io.Reader, dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		ext := filepath.Ext(h.Name)
		if h.Typeflag != tar.TypeReg || (ext != ".go" && ext != ".sql" && filepath.Base(h.Name) != "go.mod") {
			continue
		}
		if err := root.MkdirAll(filepath.Dir(h.Name), 0o755); err != nil {
			return err
		}
		f, err := root.Create(h.Name)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(f, tr)
		if err := errors.Join(copyErr, f.Close()); err != nil {
			return err
		}
	}
}
