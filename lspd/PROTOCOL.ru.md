# lspd: протокол мода и демона

[English](PROTOCOL.md) | **Русский**

> Перевод. Основная версия — английская; при расхождении верна она.

Демон `lspd` держит языковые серверы (LSP) этого компьютера. Мод `code` говорит с ним
по WebSocket JSON. Позиции везде: строка и символ с нуля, символ в UTF-16 (как в LSP по умолчанию
и как в `EditorState`). Пути: абсолютные пути файловой системы, не URI.

## Запуск

`herdr-tools lsp ensure` печатает одну строку JSON `{"port": N, "token": "..."}` и выходит.
Если демон не запущен, `ensure` запускает его отдельным процессом (detached) и ждёт, пока он
начнёт слушать (до 10 с). Один экземпляр на пользователя и релиз: файл состояния
`$XDG_STATE_HOME/herdr-tools/lspd-<версия>.json` (по умолчанию `~/.local/state/herdr-tools/lspd-<версия>.json`;
herdr-tools задаёт `HERDR_TOOLS_LSPD_NAME`) с `{port, token, pid}`; живость проверяется подключением. `connect`
печатает `{"running": true, "port", "token"}` работающего демона или `{"running": false}`, не запуская нового;
`serve` — сам демон (на другой машине — в терминале hc). `herdr-tools lsp stop` останавливает,
`herdr-tools lsp status` печатает состояние серверов JSON. Без Node (пакет `node`) `ensure` выходит с кодом 3.

Для другой машины мод запускает на этом компьютере `herdr-tools lsp remote -on МАШИНА`: он запускает там демон,
если тот не работает, пробрасывает к нему локальный порт через ssh-соединение hc и печатает `{"port", "token"}`
для этого порта. Код 5 — у hc нет ssh-соединения с машиной (она через `--via`): языковых серверов там нет;
код 6 — релиза, который используется здесь, нет на машине.

Демон слушает только `127.0.0.1`. Подключение: `ws://127.0.0.1:<port>/?token=<token>`;
без верного токена — отказ (HTTP 401). Демон выходит через 10 минут без клиентов.

## Сообщения клиента

Запрос: `{"id": 7, "method": "...", "params": {...}}` → ответ `{"id": 7, "result": ...}` или
`{"id": 7, "error": {"code": -32800, "message": "..."}}`.
Уведомление: без `id`, ответа нет.

| method | вид | params | result |
|---|---|---|---|
| `open` | запрос | `{path, languageId, text}` | `{server, root}` или `null`, если для языка нет сервера |
| `change` | уведомление | `{path, text}` | — |
| `save` | уведомление | `{path, text?}` | — |
| `close` | уведомление | `{path}` | — |
| `definition`, `typeDefinition`, `implementation` | запрос | `{path, line, character}` | `Location[]` |
| `references` | запрос | `{path, line, character, includeDeclaration}` | `Location[]` |
| `hover` | запрос | `{path, line, character}` | `{markdown}` или `null` |
| `documentSymbol` | запрос | `{path}` | `Symbol[]` (с `children`) |
| `workspaceSymbol` | запрос | `{path, query}` (`path` выбирает сервер) | `Symbol[]` |
| `rename` | запрос | `{path, line, character, newName}` | `{changes: [{path, edits: [{range, newText}]}]}` |
| `formatting` | запрос | `{path, tabSize, insertSpaces}` | `[{range, newText}]` |
| `codeActions` | запрос | `{path, range, only?: string[]}` | `[{id, title, kind?, isPreferred?, disabled?: {reason}}]` |
| `applyCodeAction` | запрос | `{id}` | `{changes: [{path, edits: [{range, newText}]}]}` |
| `cancel` | уведомление | `{id}` | — |
| `rescan` | уведомление | `{}` | — (запустить серверы в состоянии `missing`: клиент поставил пакеты) |

- `Location`: `{path, range}`; `range`: `{start: {line, character}, end: {line, character}}`.
- `Symbol`: `{name, kind, detail?, path, range, selectionRange, container?, children?}`;
  `kind` — число SymbolKind из LSP.
- Версии документов ведёт демон: `didOpen` с версией 1, каждый `change` увеличивает её на 1.
  Текст передаётся целиком (full sync); это допустимо и для серверов с incremental sync.
- Файл открыт один раз на демон, даже если его открыли несколько клиентов (счётчик ссылок):
  `didClose` уходит, когда его закрыл последний клиент. `change` от любого клиента обновляет общий текст.
- Новый запрос того же метода к тому же файлу от того же клиента отменяет предыдущий
  (`$/cancelRequest`); отменённый получает ошибку `-32800`. Ответ сервера с `ContentModified`
  (`-32801`) передаётся клиенту как ошибка с тем же кодом.
- Таймаут запроса — 15 с (ошибка `-32803`, `RequestFailed`).
- Неизвестный метод — ошибка `-32601`; неверные параметры — `-32602`.
- `changes` (`rename`, `applyCodeAction`) применяются по порядку. Путь может встретиться несколько
  раз: правки каждой записи относятся к тексту после предыдущих. Внутри записи правки относятся
  к одному тексту и не пересекаются, как `TextEdit[]` в LSP. Создание, переименование и удаление
  файлов не поддерживаются: такой ответ сервера — ошибка `-32803`.
- `formatting` — `textDocument/formatting` с `{tabSize, insertSpaces}`. Сервер без
  `documentFormattingProvider` — ошибка `-32601`.
- `codeActions` — `textDocument/codeAction` для `range`. В `context.diagnostics` уходят текущие
  диагностики файла, пересекающие `range` (в том виде, в каком их прислал сервер), в `context.only` —
  `only`, если задан. Демон запоминает действия ответа для этого клиента под их `id`; каждый новый
  `codeActions` клиента заменяет прежний набор. Сервер без `codeActionProvider` — `-32601`.
- `applyCodeAction` — правки действия из последнего `codeActions` клиента. Действие без `edit`
  сначала уточняется через `codeAction/resolve`, если сервер это умеет. Затем берётся его `edit`;
  если у действия есть команда (или это голая `Command`), демон выполняет `workspace/executeCommand`
  и добавляет после `edit` все `workspace/applyEdit`, присланные сервером во время команды
  (сервер получает `{applied: true}`). Команда у сервера без `executeCommandProvider` — `-32601`. Мод применяет результат к открытым редакторам или на диск и
  дальше шлёт `change`/`save` как обычно. Неизвестный `id` — `-32602`, выключенное действие
  (`disabled`) — `-32803`. `workspace/applyEdit` вне `applyCodeAction` получает
  `{applied: false, failureReason}`.

## Сообщения демона

- `{"method": "diagnostics", "params": {"path", "items": [{range, severity, message, source?, code?}]}}` —
  каждому клиенту, при каждом `publishDiagnostics`. Подключившийся клиент сразу получает все
  текущие диагностики.
  Серверы с `diagnosticProvider` (TypeScript 7 отвечает только на `textDocument/diagnostic`) демон
  ещё и опрашивает сам: после `open` и `change` (пауза 200 мс) и по `workspace/diagnostic/refresh`. Клиент получает
  те же сообщения `diagnostics`; закрытый файл такого сервера получает пустой список.
- `{"method": "status", "params": {"servers": [{name, root, state, message?, package?}]}}` — при смене
  состояния сервера и сразу после подключения, если у демона есть серверы; `state`: `starting`, `ready`, `restarting`, `failed`, `stopped`,
  `missing` (пакет сервера не установлен; поле `package` — что ставить).

## Серверы

Серверы — пакеты LSP релиза, ставятся по требованию (`herdr-tools lsp install <package>`). PATH пользователя не нужен.

| Сервер | Языки (`languageId`) | Команда | Корень проекта (ближайший вверх) |
|---|---|---|---|
| gopls | `go` | пакет `gopls`: `gopls` | самый верхний `go.work`, иначе `go.mod` |
| typescript (TS 7, нативный) | `typescript`, `typescriptreact`, `javascript`, `javascriptreact` | пакет `typescript`: `tsc --lsp --stdio` | `tsconfig.json`, `jsconfig.json`, `package.json` |
| basedpyright | `python` | `basedpyright-langserver --stdio` | `pyproject.toml`, `pyrightconfig.json`, `setup.py`, `setup.cfg`, `requirements.txt` |
| vscode-json | `json`, `jsonc` | `vscode-json-language-server --stdio` | `.git`, иначе папка файла |
| vscode-css | `css`, `scss`, `less` | `vscode-css-language-server --stdio` | `.git`, иначе папка файла |
| vscode-html | `html` | `vscode-html-language-server --stdio` | `.git`, иначе папка файла |
| yaml | `yaml` | `yaml-language-server --stdio` | `.git`, иначе папка файла |
| bash | `shellscript` | `bash-language-server start` | `.git`, иначе папка файла |

Корень не найден — папка файла. Один процесс сервера на пару (сервер, корень).

Жизненный цикл сервера: `initialize` (rootUri, workspaceFolders, клиентские capabilities с
`positionEncodings: ["utf-16"]`, `publishDiagnostics`, `hierarchicalDocumentSymbolSupport`,
`formatting`, `codeAction` с `codeActionLiteralSupport` (`quickfix`, `refactor`, `refactor.extract`,
`refactor.inline`, `refactor.rewrite`, `source`, `source.organizeImports`, `source.fixAll`),
`isPreferredSupport`, `disabledSupport`, `dataSupport`, `resolveSupport: {properties: ["edit"]}`,
`workspace.applyEdit`, `workspaceEdit.documentChanges` без `resourceOperations`,
`workspace.diagnostics.refreshSupport`), `initialized`, затем документы. Падение: перезапуск с паузой 1, 2,
4 или 8 с (по числу падений за последние 3 минуты) и повторным открытием документов; пять падений за 3 минуты —
`failed`. Сервер без открытых документов 15 минут — `shutdown` + `exit`. Запросы сервера к клиенту
(`workspace/configuration`, `client/registerCapability`, `client/unregisterCapability`,
`window/workDoneProgress/create`) получают пустые корректные ответы; `workspace/workspaceFolders` получает
папку корня; любой другой запрос — `-32601`.
