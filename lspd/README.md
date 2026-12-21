# lspd: the language-server daemon

**English** | [Русский](README.ru.md)

The language-server (LSP) daemon for the `code` mod. One daemon per user and release holds the servers of all projects.
The mod talks to it over WebSocket JSON. The protocol is in [PROTOCOL.md](PROTOCOL.md).

## What it does

- Starts a server per pair (server, project root), sends `initialize` and `initialized`.
- Tracks open files: one per daemon, reference-counted by client, versions counted by the daemon, full text.
- Forwards requests to the server and turns the answers into the protocol's shapes: paths instead of URIs,
  `Location`, `Symbol` with `children`, rename edits, hover in markdown.
- A new request of the same method for the same file cancels the previous one. Timeout — 15 s.
- Formatting and code actions: `codeActions` gives a list, `applyCodeAction` gives an action's edits.
  The daemon runs the actions' commands itself and collects the server's `workspace/applyEdit` into the answer.
- Sends diagnostics to all clients; a new client gets the current ones at once. For servers that give
  diagnostics on request (`diagnosticProvider`, as TypeScript 7), the daemon sends `textDocument/diagnostic`
  itself after a file opens or changes.
- Server crash: restart after 1, 2, 4 or 8 s (by the crashes in the last 3 minutes), the files open again.
  Five crashes in 3 minutes — `failed`.
  A server without files for 15 minutes — stop.
- A daemon without clients for 10 minutes exits.

## Layout

```
lspd/
  src/cli.mjs        ensure | connect | stop | status | serve (ensure starts serve)
  src/control.mjs    CLI: find, start, stop the daemon
  src/statefile.mjs  state file (atomic write, 0600) and the ensure lock file
  src/paths.mjs      state, log and package paths
  src/log.mjs        log file with one rotated copy
  src/daemon.mjs     HTTP + WebSocket on 127.0.0.1, clients, broadcast
  src/session.mjs    one client's messages, cancellation, timeouts
  src/documents.mjs  open files, counters, versions
  src/server.mjs     server process: start, restart, idle
  src/pull.mjs       pull diagnostics
  src/registry.mjs   server table, project root, commands
  src/normalize.mjs  LSP answers → protocol shapes
  test/              tests (node --test), fixtures/fake-server.mjs — a fake server
```

`packages/<name>/` holds the servers' npm packages (`package.json` and `package-lock.json`); `packages.json`
says which packages the release has: whether one is per platform, which files to lift to the top (the native
TypeScript 7 `tsc`), Go programs (`gopls`), programs downloaded as they are (`merman`, the code mod's diagram
renderer: `standalone`, it runs outside the daemon and needs no Node). `tools/dist.mjs` builds them.

After the release is installed:

```
…/herdr-tools/current/lspd/                  src/, node_modules/ (only ws and vscode-jsonrpc/protocol)
…/herdr-tools/lsp/node-<version>-<sum>/      Node that runs the daemon and the npm servers
…/herdr-tools/lsp/<package>-<version>-<sum>/ servers, one per package, on demand
…/herdr-tools/lsp/merman-<version>-<sum>/    the diagram renderer (herdr-tools diagram), on demand
```

`<sum>` is the first 12 hex digits of the package archive's SHA-256: a package rebuilt with the same version
installs anew.

`herdr-tools lsp ensure` runs `cli.mjs` on Node from the package and passes `HERDR_TOOLS_LSP_DIR`.
The user's PATH is not needed: the same node as the daemon runs the npm servers, native ones run by their path
in the package. A server whose package is not installed gets the `missing` state with a `package` field; the
mod offers to install it (`herdr-tools lsp install <package>`) and sends `rescan`.

## Commands

- `herdr-tools lsp ensure` — prints `{"port", "token"}`; starts the daemon if it is not running.
  Two simultaneous calls start one daemon (lock file). Without Node — code 3.
- `herdr-tools lsp status` — the state of the daemon and servers as JSON.
- `herdr-tools lsp stop` — stops the daemon and its servers. Installing a release does this itself.
- `herdr-tools lsp connect` — prints `{"running": true, "port", "token"}` of the running daemon, or
  `{"running": false}`; starts none.
- `herdr-tools lsp serve` — the daemon itself: `ensure` starts it, on another machine it runs in a terminal of hc.
- `herdr-tools lsp ls` — the release's packages; `herdr-tools lsp install <package>…` installs them
  (`-on MACHINE` there, for the release in use here).
- `herdr-tools lsp remote -on MACHINE` — starts the daemon on the machine when needed and forwards a port here
  over hc's ssh connection; prints `{"port", "token"}`. Code 5 — no ssh connection of hc (a machine reached with
  `--via`), code 6 — the release in use here is not on the machine.

The CLI talks to the daemon over HTTP on the same port with the same token: `GET /health`, `GET /status`,
`POST /shutdown`. `GET /id` needs no token and answers `{id}`, the first 16 hex digits of the token's SHA-256:
`herdr-tools lsp remote` tells by it which ssh connection reaches the daemon without sending the token.

Make: `make lint`, `make test` (`npm ci` when needed; the test with the real TS 7 takes it from devDependencies).

## A new server

1. An entry in `packages.json`: an npm server — `"npm": true` and a `packages/<name>/` folder with
   `package.json` (exact version) and `package-lock.json` (`npm install --package-lock-only`); not from npm —
   `go`, `files`, `platform`. `tools/dist.mjs` builds only the packages listed there.
2. A row in `SERVERS` in `src/registry.mjs`: `name`, `languages` (languageId), `command`
   (`{package, npm: '<bin>'}` or `{package, file: '<path in the package>'}`), `args`, `root`
   (`{kind: 'nearest', markers: [...]}` or `{kind: 'go'}`).
3. The table in `PROTOCOL.md` and a test in `test/registry.test.mjs`.

`HERDR_CODE_LSP_SERVERS` (a JSON array of table rows) replaces the table. For tests only.

## State and logs

- `$XDG_STATE_HOME/herdr-tools/lspd-<version>.json` (by default `~/.local/state/herdr-tools/`) — `{port, token, pid}`: herdr-tools names the files after the release (`HERDR_TOOLS_LSPD_NAME`), so each release keeps its own daemon; without it, `lspd.json`.
- `lspd-<version>.log` in the same folder: the daemon and the servers' stderr. Over 5 MB it moves to `….log.1`.
