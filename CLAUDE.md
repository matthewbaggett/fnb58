# The fnb58 working agreement

> This file explains how to work in this repository. It imports the shared rules of Grey.ooo, so
> the style and the Version Control System (VCS) rules match the other projects.

@.claude/agent-standards/CLAUDE.md
@.claude/agent-standards/languages/go/CLAUDE.md
@.claude/agent-standards/docs/Topics/VCS.md

**First action in any session: run `.claude/check-wiring.sh`.** Silence means the shared rules
loaded. Output means they didn't. Fix that first.

## What this project is

`fnb58` is one Go program for the FNIRSI FNB58 USB power meter. It records samples to SQLite,
queries them, finds power events, and shows a live window. See [README.md](README.md).

| | |
|---|---|
| Language | Go. The version in `go.mod`. The program needs cgo (Fyne draws with OpenGL, `go-hid` builds `hidapi`) |
| Entry point | `main.go`. One binary with the modes `daemon`, `query`, `events`, `mark`, `wait`, `gui`, `scan`, `inject`, `feeds` |
| Database | SQLite, in Write-Ahead Log (WAL) mode. The tables `samples` and `events` never change shape. New data goes in new tables |
| Bluetooth | The default macOS build leaves it out. Build with `-tags ble`, and see `scripts/macos-ble-app.sh` |

## Version control

- **Use the `vcs` binary for every write to git and to the tracker.** Run `vcs git commit`,
  `vcs git push`, `vcs git branch`, `vcs git merge`, `vcs pr create`, and `vcs pr merge`. Don't run
  a bare `git commit` or `git push`. Don't use `tea`. mise installs `vcs`.
- **Branches use the form `<type>/<short-description>`.** The types are `feature`, `fix`, `docs`,
  and `chore`. `scripts/lint-branch-name.sh` checks the name.
- **Add no AI-attribution line to a commit message or a pull request.**
- **The repository is on Forgejo at `git.grey.ooo`.** A push mirror copies it to GitHub, where `.github/workflows/pages.yaml` publishes `site/` to GitHub Pages. Push to Forgejo only, and never to the mirror. The release pipeline runs on Forgejo only.
- This repository declares no working agreement mode, so it runs in ask-permission mode. Ask
  before a commit, a push, and a pull request.

## Quality gate: Run before you commit

mise pins the tools and hk runs the steps. Install them once with `mise install` and
`mise run hooks`. `mise run check` runs every step on the whole tree.

| Check | Command | Runs on |
|---|---|---|
| Formatting | `gofmt -l .` | commit, push |
| Static checks | `go vet ./... && go vet -tags ble ./...` | commit, push |
| `golangci-lint` v2, new findings only | `golangci-lint run --new-from-merge-base=origin/main ./...` | commit, push |
| Unit tests | `go test ./...` | push |
| Shell scripts | `shellcheck scripts/*.sh` | commit, push |
| Workflows | `actionlint .github/workflows/*.y*ml` | commit, push |
| Prose, ASD-STE100, on the lines you change | `php bin/lint-prose-quality.php --base origin/main` | commit, push |
| Shared standards wired | `.claude/check-wiring.sh --ci` | push |
| No AI-attribution line | `scripts/lint-commit-attribution.sh` | push |
| Branch name | `scripts/lint-branch-name.sh` | commit, by `vcs git commit` |

Don't skip a hook. The guard refuses `--no-verify`. Fix the finding. Say which checks you
skipped, and why.

Two limits to know:

- The tests can't run with `-tags ble` on macOS from a process that has no Bluetooth permission
  text, because the library starts CoreBluetooth at program start.
- The older code has 16 `golangci-lint` findings. The hooks report only the findings that a change
  adds.
