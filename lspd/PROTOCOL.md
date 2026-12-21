# lspd: the protocol between the mod and the daemon

**English** | [Русский](PROTOCOL.ru.md)

The `lspd` daemon holds this computer's language servers (LSP). The `code` mod talks to it over WebSocket JSON.
Positions everywhere: line and character from zero, the character in UTF-16 (the LSP default, and as in
`EditorState`). Paths: absolute file system paths, not URIs.

## Start

`herdr-tools lsp ensure` prints one JSON line `{"port": N, "token": "..."}` and exits.
If the daemon is not running, `ensure` starts it as a separate (detached) process and waits until it listens
(up to 10 s). One instance per user and release: the state file `$XDG_STATE_HOME/herdr-tools/lspd-<version>.json`
(by default `~/.local/state/herdr-tools/lspd-<version>.json`; herdr-tools sets `HERDR_TOOLS_LSPD_NAME`) with
`{port, token, pid}`; liveness is checked by connecting. `connect` prints `{"running": true, "port", "token"}`
of the running daemon, or `{"running": false}`, without starting one; `serve` is the daemon itself (on another
machine it runs in a terminal of hc).
`herdr-tools lsp stop` stops it, `herdr-tools lsp status` prints the servers' state as JSON. Without Node
(the `node` package) `ensure` exits with code 3.

For another machine the mod runs `herdr-tools lsp remote -on MACHINE` on this computer: it starts the daemon
there when none runs, forwards a local port to it over hc's ssh connection and prints `{"port", "token"}` for
that port. Code 5 — hc has no ssh connection to the machine (reached with `--via`): no language servers there;
code 6 — the release in use here is not on the machine.

The daemon listens only on `127.0.0.1`. Connection: `ws://127.0.0.1:<port>/?token=<token>`;
without the right token — refusal (HTTP 401). The daemon exits after 10 minutes without clients.

## Client messages

Request: `{"id": 7, "method": "...", "params": {...}}` → answer `{"id": 7, "result": ...}` or
`{"id": 7, "error": {"code": -32800, "message": "..."}}`.
Notification: no `id`, no answer.

| method | kind | params | result |
|---|---|---|---|
| `open` | request | `{path, languageId, text}` | `{server, root}`, or `null` when the language has no server |
| `change` | notification | `{path, text}` | — |
| `save` | notification | `{path, text?}` | — |
| `close` | notification | `{path}` | — |
| `definition`, `typeDefinition`, `implementation` | request | `{path, line, character}` | `Location[]` |
| `references` | request | `{path, line, character, includeDeclaration}` | `Location[]` |
| `hover` | request | `{path, line, character}` | `{markdown}` or `null` |
| `documentSymbol` | request | `{path}` | `Symbol[]` (with `children`) |
| `workspaceSymbol` | request | `{path, query}` (`path` picks the server) | `Symbol[]` |
| `rename` | request | `{path, line, character, newName}` | `{changes: [{path, edits: [{range, newText}]}]}` |
| `formatting` | request | `{path, tabSize, insertSpaces}` | `[{range, newText}]` |
| `codeActions` | request | `{path, range, only?: string[]}` | `[{id, title, kind?, isPreferred?, disabled?: {reason}}]` |
| `applyCodeAction` | request | `{id}` | `{changes: [{path, edits: [{range, newText}]}]}` |
| `cancel` | notification | `{id}` | — |
| `rescan` | notification | `{}` | — (start servers in the `missing` state: the client installed packages) |

- `Location`: `{path, range}`; `range`: `{start: {line, character}, end: {line, character}}`.
- `Symbol`: `{name, kind, detail?, path, range, selectionRange, container?, children?}`;
  `kind` is the LSP SymbolKind number.
- The daemon keeps the document versions: `didOpen` with version 1, each `change` adds 1.
  The text is sent whole (full sync); this is fine for servers with incremental sync too.
- A file is open once per daemon, even when several clients opened it (reference count):
  `didClose` goes out when the last client closes it. A `change` from any client updates the shared text.
- A new request of the same method for the same file from the same client cancels the previous one
  (`$/cancelRequest`); the cancelled one gets error `-32800`. A server answer with `ContentModified`
  (`-32801`) reaches the client as an error with the same code.
- Request timeout — 15 s (error `-32803`, `RequestFailed`).
- An unknown method — error `-32601`; wrong params — `-32602`.
- `changes` (`rename`, `applyCodeAction`) apply in order. A path can appear several times: the edits of each
  entry refer to the text after the previous entries. Within an entry the edits refer to one text and do not
  overlap, as `TextEdit[]` in LSP. Creating, renaming and deleting files is not supported: such a server answer
  is error `-32803`.
- `formatting` — `textDocument/formatting` with `{tabSize, insertSpaces}`. A server without
  `documentFormattingProvider` — error `-32601`.
- `codeActions` — `textDocument/codeAction` for `range`. `context.diagnostics` gets the file's current
  diagnostics that intersect `range` (as the server sent them), `context.only` gets `only` when given. The
  daemon remembers the answer's actions for this client under their `id`; each new `codeActions` of the client
  replaces the previous set. A server without `codeActionProvider` — `-32601`.
- `applyCodeAction` — the edits of an action from the client's last `codeActions`. An action without `edit` is
  first resolved through `codeAction/resolve` when the server supports it. Then its `edit` is taken; if the action
  has a command (or is a bare `Command`), the daemon runs `workspace/executeCommand` and appends after `edit` all
  `workspace/applyEdit` the server sent during the command (the server gets `{applied: true}`). A command on a
  server without `executeCommandProvider` — `-32601`. The mod applies
  the result to open editors or to disk and then sends `change`/`save` as usual. An unknown `id` — `-32602`, a
  disabled action (`disabled`) — `-32803`. A `workspace/applyEdit` outside `applyCodeAction` gets
  `{applied: false, failureReason}`.

## Daemon messages

- `{"method": "diagnostics", "params": {"path", "items": [{range, severity, message, source?, code?}]}}` —
  to each client, on each `publishDiagnostics`. A client that connects gets all current diagnostics at once.
  The daemon also polls servers that offer `diagnosticProvider` (TypeScript 7 answers only
  `textDocument/diagnostic`): after `open` and `change` (a 200 ms pause) and on `workspace/diagnostic/refresh`.
  The client gets the same `diagnostics` messages; a closed file of such a server gets an empty list.
- `{"method": "status", "params": {"servers": [{name, root, state, message?, package?}]}}` — when a server's state
  changes and right after connecting, when the daemon has servers; `state`: `starting`, `ready`, `restarting`, `failed`, `stopped`,
  `missing` (the server's package is not installed; the `package` field says what to install).

## Servers

The servers are the release's LSP packages, installed on demand (`herdr-tools lsp install <package>`). The user's
PATH is not needed.

| Server | Languages (`languageId`) | Command | Project root (nearest upward) |
|---|---|---|---|
| gopls | `go` | package `gopls`: `gopls` | the topmost `go.work`, otherwise `go.mod` |
| typescript (TS 7, native) | `typescript`, `typescriptreact`, `javascript`, `javascriptreact` | package `typescript`: `tsc --lsp --stdio` | `tsconfig.json`, `jsconfig.json`, `package.json` |
| basedpyright | `python` | `basedpyright-langserver --stdio` | `pyproject.toml`, `pyrightconfig.json`, `setup.py`, `setup.cfg`, `requirements.txt` |
| vscode-json | `json`, `jsonc` | `vscode-json-language-server --stdio` | `.git`, otherwise the file's folder |
| vscode-css | `css`, `scss`, `less` | `vscode-css-language-server --stdio` | `.git`, otherwise the file's folder |
| vscode-html | `html` | `vscode-html-language-server --stdio` | `.git`, otherwise the file's folder |
| yaml | `yaml` | `yaml-language-server --stdio` | `.git`, otherwise the file's folder |
| bash | `shellscript` | `bash-language-server start` | `.git`, otherwise the file's folder |

No root found — the file's folder. One server process per pair (server, root).

Server life cycle: `initialize` (rootUri, workspaceFolders, client capabilities with
`positionEncodings: ["utf-16"]`, `publishDiagnostics`, `hierarchicalDocumentSymbolSupport`,
`formatting`, `codeAction` with `codeActionLiteralSupport` (`quickfix`, `refactor`, `refactor.extract`,
`refactor.inline`, `refactor.rewrite`, `source`, `source.organizeImports`, `source.fixAll`),
`isPreferredSupport`, `disabledSupport`, `dataSupport`, `resolveSupport: {properties: ["edit"]}`,
`workspace.applyEdit`, `workspaceEdit.documentChanges` without `resourceOperations`,
`workspace.diagnostics.refreshSupport`), `initialized`, then the documents. Crash: restart with a pause of 1, 2,
4 or 8 s (by the crashes in the last 3 minutes) and the documents opened again; five crashes in 3 minutes —
`failed`. A server without open documents for 15 minutes — `shutdown` + `exit`.
The server's requests to the client (`workspace/configuration`, `client/registerCapability`,
`client/unregisterCapability`, `window/workDoneProgress/create`) get empty valid answers;
`workspace/workspaceFolders` gets the root folder; any other request — `-32601`.
