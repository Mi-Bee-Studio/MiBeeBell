## What & why

<!-- One concern per PR. Link the issue it closes, if any: Closes #123 -->

## How it was verified

<!-- Commands / outputs / screenshots. For UI changes, include a screenshot. -->

- [ ] `golangci-lint run` and `gofmt -l .` are clean
- [ ] Tests pass on Linux/WSL (`go test ./...`), coverage gate holds
- [ ] Docs updated in **both** `docs/` and `docs/en/` (if behavior changed)
- [ ] ADR added/updated in `docs/decisions.md` (if design changed)
- [ ] `cd web && npm run build && npm test` (if `web/src/` changed)
- [ ] No secrets, tokens, private hostnames or internal IPs in code, tests, logs, or screenshots

## Notes for reviewers

<!-- Trade-offs, alternatives considered, known gaps. -->

- [ ] This PR was AI-assisted (say how; the human opening it owns every line)
