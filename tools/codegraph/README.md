# codegraph

Answers one question for a Go module: what depends on this code?

It parses the source and needs no model, no network and no database. A service with about 580 Go files
takes 2 seconds, so it rebuilds the graph each time instead of storing one.

It follows links that a text search misses:

- Temporal activities and workflows started by a name string, also when a helper passes the name on
- signals and queries, from sender to receiver
- calls through an interface
- HTTP routes that reach a function
- SQL tables that a function reads or writes

It also reports broken links that the compiler cannot see: an activity name nobody registers, a payload that does
not fit the activity, a signal that nobody receives.

## Install

    cd tools/codegraph && go install .

## Use it with OCR

    # once: let the model ask questions during a review
    ocr config set mcp_servers.codegraph.command codegraph
    ocr config set mcp_servers.codegraph.args '["serve"]'

    # each review: hand over the facts about the changed code up front
    tools/codegraph/review.sh origin/main HEAD

Use both. The context file compares the code before and after the change, so it sees a renamed activity or signal. The
MCP server only knows the new code, but lets the model look further. OCR uses MCP servers for `ocr review` with
`--commit` or `--from/--to`, and not for `ocr scan`.

The MCP server reads the files on disk, so check out the version under review, or add `--ref`.

## Use it alone

    codegraph impact MergeActivities.UpdateStatus     # also: a file and line, handler/x.go:120
    codegraph links withdrawal_requested              # activity, workflow, signal or query name
    codegraph table customer_identity
    codegraph check                                   # broken links in the whole module
    codegraph background --from origin/main           # context for a diff

## MCP tools

| Tool | Input | Answer |
| --- | --- | --- |
| `impact_of` | `name` | callers, workflows, routes and tables behind a declaration |
| `workflow_links` | `name` | both sides of an activity, workflow, signal or query name |
| `table_users` | `table` | functions that read and write a table |
| `http_routes` | `path` (optional) | HTTP routes with their handler functions |

## Limits

- One module. Links to other services are unknown: "nobody receives it" means nobody in this repository.
- Private dependencies are not needed, and calls inside them are not followed.
- Names built at run time (`"Prefix" + kind`), reflection and SQL assembled from variables are not seen.
- `_test.go` files are left out.
