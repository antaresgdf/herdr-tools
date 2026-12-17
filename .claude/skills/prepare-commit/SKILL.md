---
name: prepare-commit
description: >-
  Prepare the herdr-tools working tree for a commit: raise the version, write the changelog, build and pin the
  release, run every local check, and report. Use it whenever the user wants to get changes ready to commit,
  push or release, or asks to check everything first: "prepare a commit", "get this ready to push", "bump the
  version", «подготовь к коммиту», «подготовь релиз», «подними версию», «прогони всё перед коммитом».
  It does not commit, push or publish.
argument-hint: "[patch|minor]"
---

# Prepare a commit

Nothing runs on GitHub, so these checks are the only ones the changes get. The result is a tree the user can
commit as it is, and a `dist/` that `make publish` accepts.

The user commits, pushes and publishes. Leave Git's state alone (no `add`, `stash`, `commit`, `push`), and do not
run `make publish`, `install`, `herdr`, `check` or `sync-upstream`: the last four change the Herdr in use.

## 1. See what changed

```sh
git status --short
base=$(git log -1 --format=%h -- VERSION); git log --oneline "$base"..HEAD
git diff "$base" --stat
git diff HEAD -- VERSION
```

`git diff` leaves out new files: read those `git status` marks `??`. Files that look like secrets or leftovers go
into the report; do not delete them.

## 2. Version and changelog

The rules are in `CONTRIBUTING.md`: "Which part of the version to raise", "The API between the mods and the CLIs"
and "Documentation". Read them now, they are short and may have changed.

- **Does anything reach people?** Mods, layouts, keys, the programs, language servers and user documentation do.
  If only tests, build tools or developer notes changed, the version stays: say so, skip the rest of this step
  and step 3. An argument (`patch`, `minor`) overrides this.
- **Already raised?** If `VERSION` differs from `HEAD`, this release is being prepared: do not raise it again.
  Check that the part still fits all the changes, and add what its changelog section lacks.
- **API.** If the mods need something new from the CLIs, `API` must be raised in both `ws/internal/version` and
  `shared/tools.js`, and the version gets a minor raise. If it was not, stop and tell the user: this is a code change.
- **Changelog.** Read the diff, not just the commit subjects. One line for each change people notice, in their words,
  under Added, Changed, Fixed or Removed, like the sections below it. Then follow step 1 of "Steps" in
  `CONTRIBUTING.md`: the section with today's date, an empty `## [Unreleased]`, the links at the bottom, `VERSION`.
- **Documentation.** A changed page needs the same change in its `.ru.md` pair. Report a missing one.

## 3. Lint and build

```sh
make lint
make release
```

`make release` builds all four platforms into `dist/` and writes `shared/release.js` with its copies in the mods.
It comes before the tests so that they see the files as they will be committed.

When the version stays, run `make lint`, then check that the programs build, outside the tree:
`(cd ws && go build -o "$(mktemp -d)" ./cmd/...)`. Do not run
`make dist`, `make release` or `make check-linux`: a build carries the current commit's hash, so it would replace a
`dist/` the user may still have to publish with one `release.js` does not name.

## 4. Run every check

Run each one even if another failed, so the user gets the whole picture at once. `make ci` takes several minutes:
run it in the background. Run one check at a time: under a double load the tests with time limits can fail.

| Command | Needs |
|---|---|
| `make ci` | nothing more: all unit tests on a clean copy of the tree |
| `make check-bots` | `hc`, Python 3.9+ |
| `make check-chat` | macOS, `hc`, `codex` and `claude` installed |
| `make ci-linux` | docker running |
| `make check-linux` | docker running, and a version raised in step 2 |

If docker does not answer (`docker info`), do not start it: report the two Linux checks as not run. This matters,
because the releases for Linux are then built but untested.

`make eval-bots` spends the user's plan limits. Only if memory prompts or their models changed, suggest it in the
report.

## 5. When something fails

Fix what preparing caused: a changelog section, a stale copy (`make sync-shared`), formatting of the changed files.
Then repeat from step 3. For a failure in the code or a test, report the failing test and its output and ask: a fix
is the user's decision. Do not raise a limit, skip a test or rerun until it passes; a test that fails once and
passes the next time is a finding too.

## 6. Before the report

```sh
git status --short
shasum -a 256 dist/SHA256SUMS; grep '"sums"' shared/release.js
```

After a raised version the two hashes must be equal. Then report, in the user's language:

- the version, old and new, and why that part; or why it stayed;
- each check: passed, failed or not run, with the reason;
- a proposed commit message: `Release <version> with <what it brings>` for a release, as in `git log`;
- for a release, what is left: commit, `git push`, then `make publish` soon after. The pushed mods download this
  version from GitHub, so new installs fail until it is published. Nothing may rebuild `dist/` in between
  (`make install`, `check`, `dist`, `check-linux`, `release`).
