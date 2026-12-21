# Contributing to herdr-tools

**English** | [Русский](CONTRIBUTING.ru.md)

How the repository is built, tested and released. For what herdr-tools does, see the [README](README.md);
for the design behind it, see [docs/concepts.md](docs/concepts.md).

## Requirements

Go, Node ≥ 22, npm and make. `make herdr` also needs rsync, `make check-linux` and `make ci-linux` docker, `make publish` `gh`
signed in to GitHub. `make lint` type-checks the mods against the installed Herdr's API, so Herdr must be installed.

## Repository layout

```
layouts/herdr-ws.json   layout "Herdr + ws": puts the mods below into one window
keys.json               editor, global and layout keys (merge into Herdr's keys.json)
RECIPE.md, preview.png  Herdr gallery entry: description for the agent and a window snapshot
LICENSE                 MIT
mods/
  code/                 editor: files, tabs, search, LSP                      docs/code.md
  ws-git/               ws projects (mono- and multi-repo), Repos panel       docs/ws-git.md
  sheet-side-ws/        fork of the shipped sheet-side: spaces by ws project  docs/sidebar.md
  herdr-agents/         Agents settings, limits, activity                     docs/agents.md
  herdr-bots/           Bots panel, tabs, dialogs and notifications           docs/bots.md
  sheet-tabs-ws/        fork of the shipped sheet-tabs                        docs/agents.md#clones-of-shipped-mods
  new-menu-ws/          fork of the shipped new-menu (the "+" menu)           docs/agents.md#clones-of-shipped-mods
shared/                 modules several mods use; tools/sync-shared.mjs writes their copies into mods/
  contracts.js          names of mods, layout blocks and shared keys the mods rely on in each other
  tools.js, env.js      where the release's CLIs are and how to run them here and on other machines, API check
  release.js            the release the mods install: version, GitHub address, SHA-256 of its SHA256SUMS (written by make release)
  bootstrap.js          the release install script: the mods run it, and so does make install
upstream/               snapshots of the shipped mods the forks branched from
ws/                     Go: ws, herdr-agents, herdr-bots, herdr-tools (installer), herdr-git (bin/git on macOS),
                        herdr-pack (the release archives, not in a release)                          ws/README.md
lspd/                   language-server daemon and its packages (packages/)                          lspd/README.md
tools/                  dist.mjs (build), release.mjs (pin and publish), bootstrap.mjs (install dist/),
                        vendor.mjs (clones), sync-shared.mjs, deps.json (rg, Node, macOS git with SHA-256),
                        ci.mjs (make ci), measure-remote.mjs (make measure-remote)
```

Edit a shared module in `shared/`, then run `make sync-shared`. A copy in `mods/` starts with the line
`// Generated from shared/…`, and `make lint` fails when it differs from its source.

## Build and test

```sh
make lint            # shared/ copies, node --check, tsc against the installed Herdr's API, sh -n of the install script, gofmt and go vet
make test            # node --test, go test -race, lspd tests
make ci              # before a commit: every test on a clean copy of this checkout, in UTC, with an empty HOME
make ci-linux        # the same in an Ubuntu container, which also finds what differs on Linux
make check-bots      # bot integration tests with a private hc core, temporary HOME and fake agents
make check-chat      # macOS: bot chat with the real Codex and Claude Code programs and a local model server
make eval-bots       # live memory prompt checks with Codex by default, or make eval-bots AGENT=claude
make install         # the release for this computer and the machines of hc machine ls into dist/, installed here by the same script the mods use
make herdr           # this checkout's mods and layout into Herdr's home, over the old ones (development)
make herdr-check     # herdr-app check of each mod in Herdr's home
make check           # lint, test, install, herdr, check-upstream, herdr-check, herdr-tools doctor
make dist            # releases for darwin and linux, arm64 and amd64
make check-linux     # Linux releases in docker containers: remote install, CLIs, Node, language servers
make check-upstream  # exit 1 when Herdr changed the shipped mods the clones are made from
make sync-upstream   # after a Herdr update: clones again, forks by three-way merge
make measure-remote M=box [R=/path/to/repo]   # what a machine of hc machine ls costs the mods
make uninstall       # herdr-tools uninstall
```

`make install` and `make check` stop when a machine of `hc machine ls` is not connected: they cannot ask it for its
platform. Connect it, or run `make dist` and `node tools/bootstrap.mjs dist`.

Nothing runs on GitHub: every check is local. In Claude Code, `/prepare-commit` raises the version, writes the
changelog, builds the release and runs all the checks; the commit stays with you.

Run `make lint` before `make test`. A fix or a change in behavior comes with a test that shows it.

Run the bot targets separately from the repository root. `make check-bots` needs Python 3.9+
and `hc` (tested with 0.1.23). `make check-chat` needs the same on macOS, with `codex` and `claude` installed.
After changing a tidy-up prompt or model, run `make eval-bots` with the chosen agent signed in. Both passes
work on test copies with real tools and count against your plan. The test prints the path to the diffs.
Review both passes.

Where to look first:

- `ws` commands: `ws/cmd/ws`, `ws/internal/*`; see [ws/README.md](ws/README.md#development).
- For [Bots](docs/bots.md), start in `ws/cmd/herdr-bots`. Under `ws/internal/`, `daemon` schedules work
  with `automation`, `schedule` and `botrun`. `hcx` and `source/herdr` handle terminals and events.
  `bot`, `botjournal`, `bothist` and `botitem` manage homes, conversations, file history and items.
  `botrun/records` handles run and Inbox files. `agent` runs both passes for `tidyup`.
  `botevals` checks the prompts with live models.
- Logic of the mods without a `herdr` import lives in plain modules with `node --test` tests next to them
  (for example `mods/sheet-side-ws/group.js`, `shared/catalog.js`).
- A new language server: [lspd/README.md](lspd/README.md#a-new-server).
- After a Herdr update: [docs/agents.md](docs/agents.md#clones-of-shipped-mods).

## The API between the mods and the CLIs

Raise `API` in `ws/internal/version` and `shared/tools.js` together whenever a release's mods require
new CLI commands or flags, or an older mod would misread a command or its JSON. A mod that finds a CLI
with another API installs the release it names. Keep `mods/herdr-bots/fixtures/` in sync with the Go
command tests and the mod.

## Documentation

- English pages are the source of truth. Each has a Russian translation next to it, `<name>.ru.md`, with the
  language switcher on top. Change both in the same change; if you cannot translate, say so in the change.
- Use the terms of the [glossary](docs/glossary.md).
- `CHANGELOG.md` gets a line under `## [Unreleased]` for each change people notice.

## Release

### Which part of the version to raise

Versions follow [Semantic Versioning](https://semver.org/). Before 1.0 the major version stays 0, and the other
two parts take its roles:

- **Minor** (`0.Y.0`): something stops working as before, for people or between the mods and the CLIs: the
  `API` is raised (see above), a settings key, a `.ws.json` field or a file format is renamed or dropped and
  the old one is no longer read, a feature is removed or behaves differently, a newer Herdr is required.
- **Patch** (`0.y.Z`): everything that stays compatible: new features, fixes, interface, documentation.

1.0.0 comes when the commands, settings and file formats are declared stable.

### Steps

1. In `CHANGELOG.md`, rename `## [Unreleased]` to `## [<version>] - <date>`, add a new empty `## [Unreleased]`
   and update the links at the bottom. Set the same version in `VERSION`.
2. Build, pin, commit, publish:

   ```sh
   make release   # dist/ for four platforms; shared/release.js and its copies in the mods name this dist/
   git add -A && git commit -m "Release $(cat VERSION)" && git push
   make publish   # gh release create v<VERSION> with this dist/'s archives and SHA256SUMS, tag on this commit
   ```

`make release` and `make publish` refuse when `CHANGELOG.md` has no section for `VERSION`; the GitHub release
takes its notes from that section. `make publish` also refuses when `release.js` does not name the current
`dist/`, when something is uncommitted or the commit is not pushed. `make install` and `make check` rebuild
`dist/` only for this computer and the machines of `hc machine ls`: run `make release` again after them
(the build is reproducible, `release.js` does not change). The Herdr gallery finds the repository by the
`herdr-layout` topic (`gh repo edit antaresgdf/herdr-tools --add-topic herdr-layout`) and shows it within an hour.
