# Improved OCR

`source` holds the complete code of [alibaba/open-code-review](https://github.com/alibaba/open-code-review) (Apache-2.0)
at commit `f1cdcb96`, with the changes below. The original code was committed first, so the history of `source` shows
every changed line. It is a Go module of its own.

Build it with `sh tools/ocr/build.sh`, or `cd tools/ocr/source && go build -o ocr ./cmd/opencodereview`.
Run its tests with `go test ./...` in `source`.

## What changed

| # | Before | Now |
| --- | --- | --- |
| 1 | Only the `reasoning_content` field was read | `reasoning`, which current vLLM sends, is read too |
| 2 | A reply cut off at the output limit was repeated unchanged, then the file was dropped | The limit is doubled if there is room, the model is asked for a short reply, and it gets a last round to submit findings |
| 3 | A failed file stayed failed | Failed files get a second pass at the end, with half the workers |
| 4 | Failed files counted as reviewed | `coverage` in the JSON and a line in the text output; `--fail-on-incomplete` |
| 5 | The history summary lost the findings already submitted | Tool calls are part of the history |
| 6 | A finding that was cut off vanished without a word | The model is asked for one finding per call; if that fails, there is a warning and the file is tried again |
| 7 | An unreadable rule file meant OCR's own rules, with a warning | The run stops |
| 8 | A scan had no check of its findings | Findings that the file itself disproves are removed; `--no-filter` turns this off |
| 9 | A panic in one file ended the scan | It fails that file only |
| 10 | Each batch waited for its slowest file | One queue; finished files are saved at once for `--resume` |
| 11 | The line finder got an empty diff in a scan | It gets the file |
| 12 | A review that stopped early counted as done on resume | It is reviewed again, with a `partial_review` warning |
| 13 | A lookup that the model repeated was run and paid for each time, up to 60 rounds | The model is told that it has the answer; after three such rounds it submits its findings and finishes |
| 14 | A regex such as `func (h \*Handler) Pay` matched nothing | The same text is then searched literally |
| 15 | "No matches" did not say why | It says that code of external modules is not in the repository |
| 16 | Every skipped file was logged as "filtered by path/extension rules" | The log and `coverage.excluded` give the real reason |
| 17 | A finding whose own text takes it back was reported | It is removed (scan) |
| 18 | A file stopped by change 13 or by the 60-round limit had one reply to finish, and most used it up on a finding | It has three, and a file that kept repeating itself is tried again at the end |
| 19 | The model could send the same finding again and again | An identical one is refused, and three rounds of only rewording end the review of that file |
| 20 | Reading lines again with a slightly different range counted as new | It counts as a repeat |
| 21 | A finding sent as one object instead of a list was lost | It is accepted |
| 22 | The log left out search texts of more than 50 characters | It shows the first 50 |
| 23 | A finding that ends with "No issue here" was reported | It is removed (scan), like those of change 17 |
| 24 | The model could search for one text again and again, each time with a different file list or option | After five such searches it gets a warning with each further result, and three such rounds end the review of that group |
| 25 | The log left out file lists of more than 50 characters, so different searches looked the same | It shows the first 50 |
| 26 | `ocr review` logged every skipped file as "filtered by path/extension rules" | It gives the real reason, as the scan does |
| 27 | `exclude` in `rule.json` keeps files out of the review, but the model could still search and read them | `"hide": ["docs/**"]` in `rule.json` blocks that too. It does not change which files are reviewed |
| 28 | `ocr review` reported findings whose own text ends with "this is not a finding" or "let me withdraw this" | They are removed, as in a scan (changes 17 and 23) |
| 29 | A regex with an open bracket, such as `AuthorizePayment(sctx`, failed with an error | OCR searches again with the brackets taken literally, also when a valid regex matches nothing (extends change 14) |
| 30 | Qwen alternated between a search it kept repeating and one it changed slightly, up to the 100-round limit | Eight repeating rounds among the last 16 also end the lookups, and the model is asked for its findings (extends changes 13 and 24) |
| 31 | A search in a folder that does not exist was counted as a failed call | It answers "no matches" and names the missing folder |
| 32 | In `ocr review`, two groups could report the same problem in the same file | The copy from the group that does not review that file is removed when its lines and category match |

Changes 13 to 17 come from the first scan with Qwen, 18 to 22 from the second and third.
With 18 to 22, a scan with Qwen finished all 105 files for the first time. 23 comes from that scan.
24 to 29 come from the first runs of `ocr review` with the codegraph MCP server.

`scan-background.txt` can be passed as `--background "$(cat scan-background.txt)"`. The one Qwen scan with an earlier,
longer version of it finished fewer files and used more tokens than the one without it, so leave it out for now.

Also new: `--rules-only` (scan and review) reports only what breaks your own rules, `--skip-generated` (scan) leaves out
generated files, and long messages are counted in tokens once instead of every round.

## Suggested scan

    ocr scan --rules-only --skip-generated --no-plan --no-summary --fail-on-incomplete \
      --concurrency 2 --max-tokens 160000 --format json --output result.json

The finding check adds one request for each file that has findings.
