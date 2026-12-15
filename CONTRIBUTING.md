# Contributing

Thanks for helping. Fork the repo, make your change on a branch, and open a pull request. Only the maintainer merges to `main`.

## Setup

    make test

You need Go 1.22 or newer; the MCP example's tests need Go 1.25 and are skipped on older versions. `make test` runs the tests with `-race`, which needs cgo on some platforms. The tests run `go list` and need no network: the chat and healthy examples use only the standard library, and the MCP example has its dependencies vendored. `make lint` also needs Node and Claude Code. The dev container in `.devcontainer/` sets up all three.

## Pull requests
- PRs go through an automatic check before a person reads them: changes over 30 lines need a linked open issue (`Closes #<number>`), code changes need tests, `make test` must pass, and a PR can have at most 800 changed lines.
- Keep each one to a single change, with tests.
- A new finding needs a test in an example module that starts the real server with a short WriteTimeout and shows the cut, a correct version in `examples/healthy` that stays quiet, and a run on a few real projects with every new finding checked by hand.
- A new input needs tests that its empty, garbage, cut-off and build-log versions exit 3.
- Code in `examples/` is made up or comes from open-source projects with the license kept, never from private code.
- Update `ROADMAP.md` and docs when relevant.
- Releases are automatic: a merge that changes what users install becomes a new version with its changelog line taken from the PR title, so write a title that says what changed for users. Edit `CHANGELOG.md` yourself only if you want different wording. Docs and CI changes wait for the next one.

## Working with AI agents
Agents are welcome. `CLAUDE.md` and `AGENTS.md` have the project's instructions, and `.claude/commands/` has common tasks. Say in your PR that an agent helped, and review the result yourself before submitting. You're responsible for what you submit.

By contributing, you agree that your work is licensed under the MIT License.
