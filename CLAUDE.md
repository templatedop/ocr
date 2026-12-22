# Project notes for Claude

## Postman collections must track payloads
Scenario-wise Postman collections live in `docs/postman/` and are generated from
`docs/resolved_swagger.json` by `scripts/gen_postman.py`.

Whenever a request/response payload changes (handler request structs or validators in `handler/`,
new/removed/renamed endpoints, new required fields, multipart vs JSON changes):
1. Update `docs/resolved_swagger.json` for that endpoint if it isn't already updated.
2. Run `python3 scripts/gen_postman.py` and include the regenerated `docs/postman/*.json` in the same change.
3. Do not hand-edit the generated collection files; change the generator (`scripts/gen_postman.py`) instead
   (e.g. default values in `VARMAP`, scenario grouping in `SCENARIOS`).
