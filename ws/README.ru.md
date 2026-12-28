# ws

[English](README.md) | **Русский**

> Перевод. Основная версия — английская; при расхождении верна она.

Задачи в git-проекте: у задачи есть корень и ветка с именем задачи в каждом репозитории проекта.
Эта страница — справочник; почему всё устроено так — в [docs/concepts.ru.md](../docs/concepts.ru.md).
Проект бывает двух видов.

Мультирепо — корень не git, в нём клоны репозиториев:

```
~/Work/DRAIK/              корень проекта, .ws.json, клоны репозиториев
~/Work/DRAIK.tasks/<TASK>/ корень задачи: worktree всех репозиториев, ссылки и копии файлов корня
```

Монорепо — корень и есть основной checkout единственного репозитория:

```
~/Work/app/                корень проекта: клон, .ws.json
~/Work/app.tasks/<TASK>/   корень задачи: worktree репозитория на ветке <TASK>
```

В монорепо `.ws.json` и `.ws-task.json` скрыты через `$GIT_COMMON_DIR/info/exclude` (его читают все
worktree): `git status` их не показывает. Чтобы делиться конфигом с командой, уберите строку
`/.ws.json` из exclude и закоммитьте файл. Флаг `-r` в монорепо можно не указывать.

## Установка

`ws` приходит в релизе herdr-tools, который ставят моды (см. [README](../README.ru.md#установка)): он лежит в
`${XDG_DATA_HOME:-~/.local/share}/herdr-tools/current/bin/`, ссылка — в `~/.local/bin/ws`.

## Конфиг проекта `.ws.json`

```json
{
  "link": ["AGENTS.md", ".claude"],
  "copy": ["go.work", "go.work.sum"],
  "repos": {
    "drai-controller": {"url": "git@gitlab.example:draik/drai-controller.git"},
    "drai-front": {"url": "https://gitlab.example/draik/drai-front.git", "copy": [".env"], "setup": ["npm", "ci"]}
  }
}
```

- `link`: файлы и папки корня, на которые корень задачи ссылается (общие инструкции, скиллы).
- `copy`: файлы корня, которые задача получает своей копией (их меняют инструменты).
- `repos`: явный список репозиториев проекта, ключ — имя папки клона в корне. Клон в корне, которого
  нет в списке, в проект не входит: `ws repo ls` показывает его как «not in the project».
- `repos.<repo>.url`: origin репозитория. По нему `ws check` клонирует пропавший клон и узнаёт переименованный.
- `repos.<repo>.copy`: игнорируемые git файлы репозитория, которые нужны worktree.
- `repos.<repo>.setup`: команда для нового worktree (установка зависимостей, генерация кода).

Конфиг монорепо — один ключ `root` с теми же полями, что у `repos.<repo>`; `repos`, `link` и `copy` с ним не
сочетаются. `copy` — пути внутри репозитория, в том числе вложенные (`apps/web/.env.local`):

```json
{"root": {"url": "git@github.com:acme/app.git", "setup": ["pnpm", "install", "--frozen-lockfile"], "copy": [".env", "apps/web/.env.local"]}}
```

- `agents`: агенты проекта — `task` (стартует в space новой задачи) и `commit` (пишет сообщения коммитов).
  Профиль: `agent` (ключ, как в Herdr: `claude`, `codex`…), `model`, `effort`; пустые — дефолт самого агента.
  Указывать модель и effort можно у агентов с `modelFlags` в `ws agent ls -json`. В новой задаче можно
  также запустить команду Herdr вне реестра без дополнительных флагов.

```json
"agents": {
  "task":   {"agent": "claude", "model": "opus", "effort": "high"},
  "commit": {"agent": "claude", "model": "sonnet", "effort": "low"}
}
```

Пишут конфиг `ws init` и `ws repo`: атомарно и под блокировкой корня, так что две правки не затирают друг друга.

## Новый проект

`ws -C DIR init -dry-run` только смотрит и сообщает, что за папка:

| `kind` | Что это | Что сделает `ws init` |
|---|---|---|
| `project` | уже проект или задача | ничего |
| `repo` | git-клон; `mono` — его репозиторий, если папка — верх основного checkout | монорепо-проект; иначе `note` объясняет отказ (папка внутри клона, linked worktree, submodule) |
| `repos` | папка с клонами без `.ws.json` | мультирепо-проект |
| `folder` | ничего из этого | — (`-create`) |
| `missing` | папки нет | — (`-create` её создаст) |

Для каждого репозитория отчёт предлагает `setup` по lock-файлу (`package-lock.json` → `npm ci`,
`pnpm-lock.yaml`, `yarn.lock`, `bun.lock`, `uv.lock`) и `copy` — игнорируемые git `.env`, `.env.*`, `.envrc`
в любой не игнорируемой папке (`node_modules/` не обходится). Для `repos` ещё кандидаты в `link` (`AGENTS.md`,
`CLAUDE.md`, `.claude`, `.agents`, `.codex`, `.cursor`, `.mcp.json`) и `copy` корня (`go.work`, `go.work.sum`).

`ws -C DIR init` пишет `.ws.json` со всем найденным; `-config JSON` — с выбранным. Отказывает, если конфиг уже есть.

Новый проект в папке без git (или в несуществующей):

```sh
ws -C ~/Work/app init -create mono -first-commit                  # git init
ws -C ~/Work/app init -create mono -clone git@host:g/app.git      # клон в саму папку
ws -C ~/Work/prj init -create multi -clone URL -clone URL -new tools -first-commit
```

`-first-commit` даёт новым репозиториям без коммитов пустой первый коммит (`Initial commit`): задачи
ветвятся от коммита. `init -create` — всё или ничего: при сбое он удаляет то, что успел сделать.

## Репозиторий без коммитов и без origin

- Без коммитов — обычное начальное состояние, не ошибка: `ws check` о нём молчит, `ws repo ls` и `ws status`
  помечают `unborn`. `status`, `changes`, `stage`, `unstage`, `commit`, `branches`, `log` работают (история
  пустая, первый коммит делается как обычно). Новая задача отказывает с проблемой `unborn`: ветки параллельных
  задач без общего коммита не слить. Лучше закоммитить свои файлы; `ws repo first-commit NAME` делает пустой
  первый коммит на текущей ветке (`git commit-tree` + `update-ref`): индекс и рабочие файлы не меняются.
- Без origin или с пустым origin: база задач — текущая ветка основного клона. `fetch`, `pull` и `push`
  пропускают репо без origin (`no origin`). С пустым origin первый `ws push` отправляет все коммиты, ставит upstream
  и спрашивает у origin ветку по умолчанию (`git remote set-head origin --auto`). Если origin её не знает (первой
  отправили не основную ветку), push сообщает: у новых задач нет базы, пока не отправлена основная ветка.
- Origin добавляет или меняет `ws repo origin NAME URL`.

## Состав проекта

| Команда | Что делает |
|---|---|
| `ws repo ls` | Репозитории проекта (URL, в JSON и `origin` клона, setup, задачи с их worktree, `missing` — клона нет) и клоны вне проекта |
| `ws repo add NAME` | Добавляет клон корня в проект, URL берёт из origin. `-setup '["npm","ci"]'`, `-copy '[".env"]'` |
| `ws repo clone URL [NAME]` | Клонирует в корень и добавляет. Настройки проверяет до клонирования |
| `ws repo new NAME` | Новое пустое репо в корне (`git init`) и добавляет. `-first-commit` — пустой первый коммит |
| `ws repo first-commit NAME` | Пустой первый коммит репо без коммитов; индекс и файлы не меняются |
| `ws repo agents` | Показывает агентов проекта; `-task JSON`, `-commit JSON` меняют профиль, `null` — убирает |
| `ws repo origin NAME URL` | Ставит origin (`git remote add` или `set-url`) и пишет URL в `.ws.json`. Сначала `git ls-remote URL`: недоступный URL ничего не меняет. Ветки старого origin удаляются; если у нового есть ветки — `fetch` и `remote set-head origin --auto`. Задачи видят новый origin сразу: remote общий у всех worktree |
| `ws repo set NAME` | Меняет `-setup` (`[]` — убрать) и `-copy` |
| `ws repo rm NAME` | Убирает из проекта; папка остаётся. `-dry-run`, `-json` |

В монорепо работают только `ls`, `set`, `origin`, `first-commit` и `agents`: состав проекта — сам корень.

`ws repo rm` не выбирает за человека, что делать с задачами, у которых есть worktree репозитория:
без `-tasks` отказывает с `needs_choice: true`.

- `-tasks keep` — задачи хранят worktree до своего удаления; `ws check` показывает их как `retired`.
- `-tasks remove` — worktree удаляются сейчас; отказ, если хоть в одном есть изменения или незапушенные
  коммиты. Ветка задачи с коммитами остаётся в клоне.
- `-trash` — папка клона уходит в Корзину (macOS — через Foundation, как Finder; Linux — по спецификации freedesktop.org, как файловые менеджеры). Отказ, пока
  задачи хранят worktree, в клоне есть изменения, stash или коммиты локальных веток, которых нет ни на одном remote.

## Агенты и сообщения коммитов

| Команда | Что делает |
|---|---|
| `ws agent ls [-json]` | Ключ, имя и программа каждого агента в реестре. В JSON также есть app из hc, роли и возможности |
| `ws agent models -agent KEY [-json]` | Запросить у Claude Code (`claude`), Codex (`codex`) или Pi (`pi`) модели и уровни effort каждой модели |
| `ws agent argv -agent K [-model M] [-effort E] -- RUN...` | `RUN` (команда запуска агента от Herdr) с флагами модели и effort, JSON |
| `ws message -r REPO [-hint TEXT] [-json]` | Сообщение коммита staged-изменений от агента проекта. Ничего не коммитит |

`ws agent ls -json` возвращает роли агента в `roles` и причину для каждой недоступной роли в `unavailable`.
`bot` разрешает Home Chat и автоматизации, `worker` — поручения бота, `writer` и `reviewer` — два прохода
уборки памяти. `task` и `commit` отвечают за новые задачи проекта и сообщения коммитов.
`hasLimits` и `autoContinue` показывают поддержку проверки лимитов плана и автоматического продолжения по отдельности.

`ws agent models` запускает выбранного агента в текущей папке (или в папке из `ws -C DIR`) без хода
модели. У app-server Codex команда запрашивает `model/list`, у Claude Code — `initialize` в безопасном
режиме, у Pi — `get_available_models` по RPC. В лимит 15 секунд входит завершение процесса.
С флагом `-json` список `models` идёт в порядке
агента. В `-model` передайте `id` модели, в `-effort` — одно из её значений `efforts[].id`. Для настроек по
умолчанию опустите оба флага. Строка `default` Claude Code в список не входит. При сбое запроса списка команда
возвращает пустой список, сообщение `error` и поле `code` (`not_installed`, `signed_out`, `agent_error`,
`format` или `timeout`). Код выхода — 0.

В необязательном поле `agentDefault` указаны модель запуска (`model`) и настроенный `effort`, если он известен.
В том же процессе ws запрашивает `config/read` для папки у Codex, `get_settings` у Claude или исходный
`get_state` у Pi. Сопоставьте `model` с `id` или с `resolved` у Claude. Уровни совпавшей строки `default`
Claude могут прийти в `agentDefault.efforts`. Ошибка запроса настроек сохраняет доступ к каталогу.
Можно указать только `-effort`, оставив выбор модели агенту.

Для Pi в `--model` передаётся `provider/id`, в `--thinking` — уровень effort. Во временной сессии ws
выбирает каждую модель и запрашивает её уровни. Если доступен только `off`, настройки effort нет.
При пустом списке может понадобиться вход через `/login` в Pi. Для запроса списка, сообщений коммитов
и уборки памяти отключены автозагрузка расширений и MCP. Провайдеры из пользовательских расширений
там недоступны. Каталог допускает `~` после первого символа и пропускает ID, которые нельзя сохранить в профиле.

При явном выборе модели ws загружает через `--extension` сторожа на машине запуска Pi. На старте
он сверяет точное значение `provider/id`, в том числе при ручном вводе. Если Pi выбрал другую модель
или поставщика, процесс завершится до отправки запроса. В открытой сессии модель можно менять.

`ws message` берёт `-agent` (с `-model` и `-effort`), затем `agents.commit`, затем только агента и модель
из `agents.task`, оставляя выбор уровня агенту. Последним идёт `-default-agent` из Agents settings.
Если у выбранного агента нет роли `commit`, выберите отдельного агента Commit в настройках Agents проекта.
Агент видит правила
(тема в повелительном наклонении, пустая строка, тело «что и почему»), ветку, подсказку автора,
20 последних тем коммитов (формат повторяется: `feat:`, номер задачи, язык), `.gitmessage`, `commitlint` и
`commit.template`, список staged-файлов и staged-diff до 60 КБ. Агент запускается в login-shell человека (как
Herdr), без инструментов и без сохранения сессии: Claude Code — `claude -p --tools "" --no-session-persistence
--output-format json --system-prompt …`, Codex — `codex exec --ephemeral --sandbox read-only -o FILE`,
Pi — `pi --mode json --no-session --no-extensions --no-mcp --no-context-files --no-tools --no-skills --system-prompt …`. Таймаут —
`-timeout` (2 минуты). Diff уходит провайдеру выбранного агента.

`herdr-tools doctor` проверяет по справке установленных агентов флаги, которые передают `ws` и `herdr-bots`.

## Проверка и исправление

`ws check` сравнивает три слоя: желаемое (`.ws.json`), записанное (`.ws-task.json` задач) и фактическое
(папки и `git worktree list`). Только читает и в сеть не ходит. У находки есть `id` и, если её можно
исправить без потери работы, `fix`. Исправления, которые удалили бы работу, не предлагаются.

| Находка | Когда | Исправление |
|---|---|---|
| `missing-clone` | клона из `.ws.json` нет на диске | клон с тем же URL под другим именем → переименовать в проекте и задачах (`git worktree repair` + `move`); иначе клонировать по `url`; без `url` — вручную |
| `moved-project` | задача помнит старый корень проекта | записать новый корень, `git worktree repair` |
| `incomplete` | задаче не хватает worktree, ссылок или копий из конфига | `ws up TASK` |
| `unregistered` | git не знает worktree задачи (папку переносили вручную) | `git worktree repair` |
| `retired` | задача хранит репозиторий, которого нет в проекте | удалить worktree, если в нём нет работы; ветка остаётся |
| `stale-link` | ссылка задачи на корень, которой больше нет в `link` | удалить ссылку |
| `stale-record` | git помнит worktree в папке задач, которой нет | `git worktree prune` |
| `setup-changed` | в worktree последним отработал не тот `setup`, что сейчас в `.ws.json` (или никакой: `ws up --no-setup`, сбой) | запустить текущий `setup`; если его убрали из конфига — только забыть старый |
| `origin-differs` | origin основного клона не совпадает с `url` в `.ws.json` (`.git` и `/` в конце не важны) | origin есть — записать его URL в `.ws.json` (fetch и push идут в него); origin нет — `ws repo origin` с URL из `.ws.json` |
| `task-problem`, `invalid-task` | остальное, что мешает `ws up` | вручную |

`.ws-task.json` (версия 2) хранит для каждого worktree `setup`, который последним отработал без ошибки:
его пишут `ws up` и исправление `setup-changed`. Упавший `setup` не записывается. Файлы версии 1 `ws` не читает.

`ws fix ID...` применяет исправления по порядку, каждый раз перепроверяя проект, и останавливается на
первой ошибке. `ws fix -all` — все предложенные.

## Команды

| Команда | Что делает |
|---|---|
| `ws up [TASK]` | Создаёт задачу или проверяет и дополняет существующую. Сначала проверяет всё; при любой проблеме ничего не меняет. При сбое откатывает то, что сделал этот запуск. `--dry-run`, `--base REF`, `--setup`, `--no-setup`, `--no-fetch`, `--json` |
| `ws rm TASK` | Удаляет корень задачи и worktree. Если папка `<проект>.tasks` опустела, удаляет и её. Отказывает при изменениях, untracked-файлах, незапушенных коммитах и чужих файлах (`--force`). `--delete-branches` удаляет только ветки, смерженные в базу; `--no-fetch` проверяет слияние без fetch. `--dry-run` только проверяет; `--json` печатает проверку и результат, в проблемах `forceable: true` — то, что снимает `--force` |
| `ws ls` | Задачи проекта и их состояние |
| `ws where` | Проект и задача, в которых лежит папка. Читает только файлы `ws`, git не запускает. `--json`: `{project, root, task, dir}`, вне проекта — `null` с кодом 0 |
| `ws status` | Ветка, отставание от базы и upstream, незапушенные коммиты, изменения по каждому репо |
| `ws fetch` / `ws pull` | `fetch origin` / `pull --ff-only` во всех репо |
| `ws push` | Пушит только репо с новыми коммитами; первый push ставит upstream. `--dry-run` |
| `ws exec -- CMD` | Команда в каждом репо |
| `ws log` | Коммиты всех репо одной лентой по времени коммита или одного репо (`-r REPO`). `-range all\|task\|incoming`, `-n 100`, `--json`. `more: true` — есть ещё, повторите с большим `-n` |
| `ws show -r REPO COMMIT` | Автор, сообщение и файлы коммита с `+/-`; merge — относительно первого родителя. `--json` |
| `ws diff -r REPO COMMIT PATH` | Diff файла в коммите: не больше 1500 строк по 4000 байт. `-staged PATH` / `-worktree PATH` — незакоммиченное изменение. `--json` |
| `ws changes -r REPO` | Staged, unstaged и untracked файлы репо. `--json` |
| `ws stage` / `ws unstage -r REPO PATH...` | Stage и unstage файлов; `-all` — всех. Пути буквальные: `*.go` — это файл, не шаблон |
| `ws discard -r REPO PATH...` | Откатывает unstaged-изменения к индексу; untracked-файлы удаляются. Staged остаётся |
| `ws commit -r REPO -m MSG` | Коммит staged-изменений |
| `ws branches -r REPO` | Origin и ветки, локальные и удалённые: upstream, ↑/↓, где checkout. `--json`: `{repo, origin, branches}` |
| `ws switch -r REPO BRANCH` | Переключает основной клон проекта; `origin/x` создаёт локальную `x` с upstream. Отказывает при изменениях в tracked-файлах и в задаче: задача — одна ветка во всех репо |
| `ws tags -r REPO` | Теги, новые первыми. `--json` |
| `ws trash PATH...` | Переносит пути в Корзину системы (macOS — Foundation через `osascript`, Linux — спецификация freedesktop.org, без `gio`) |
| `ws version [-json]` | Версия и API, которое `ws` даёт модам |
| `ws tag -r REPO -m MSG NAME [COMMIT]` | Аннотированный тег. `-push NAME` — отправить один тег на origin; `-d [-remote] NAME` — удалить (с `-remote` сначала на origin) |

Флаги стоят до аргументов: `ws up --base main PRJ-1` работает, `ws up PRJ-1 --base main` — нет.

`status`, `fetch`, `pull`, `push`, `exec`, `log`, `show`, `diff` работают с текущей задачей, с задачей из `-t TASK`
или с основными клонами, если запущены в корне проекта. Ветки новой задачи создаются от
`origin/HEAD` без upstream: первый `ws push` создаёт ветку на origin. Если у origin нет веток (его нет или он
пуст), база — текущая ветка основного клона; если ветки есть, а `origin/HEAD` не задан, `ws up` отказывает с
подсказкой `git remote set-head origin --auto`, а `ws status` в корне показывает это в `base_error`.

Незапушенные коммиты (`unpushed`, `↑` в `ws log`) — коммиты HEAD, которых нет в upstream, а без upstream —
ни в одной ветке origin. В `ws status --json` есть `unborn` (нет коммитов) и `local` (нет origin).

`ws log -r REPO -graph` добавляет к каждому коммиту строку графа (колонки веток и линии к
родителям), `-branches` — все ветки, удалённые ветки и теги, а не только HEAD.

Диапазоны `ws log`: `all` — всё из HEAD; `task` — коммиты сверх базы; `incoming` — коммиты upstream
и базы, которых нет в HEAD. Пометка `unpushed` — то, что отправит `ws push`. Чтение истории
не берёт блокировок git (`--no-optional-locks`) и не зависит от настроек вывода пользователя.

## herdr-agents

Вторая команда модуля — для мода [`herdr-agents`](../docs/agents.ru.md). Печатает JSON.

| Команда | Что делает |
|---|---|
| `herdr-agents limits detect` | Агенты, которых он умеет спрашивать (`claude`, `codex`, `opencode`), и есть ли у каждого здесь вход с лимитами плана; без сети |
| `herdr-agents limits -providers LIST` | Окна лимитов плана (`5h`, `7d`…), процент и время сброса. При истечении токена Claude запрашивает `get_usage` у Claude Code для продления доступа. Ошибки провайдера попадают в поле `code` отчёта |
| `herdr-agents tokens [-days 90] [-cost=false]` | Токены Claude Code и Codex по дням, моделям и папкам из транскриптов, с инкрементальным кэшем; стоимость по ценам LiteLLM |
| `herdr-agents sessions list [-limit 50]` | Разговоры с Claude Code и Codex, новые сверху: открыт в терминале (`open`), может быть открыт (`maybe`), закрыт (`closed`); и включён ли хук |
| `herdr-agents sessions hook -agent KEY on\|off` | Добавляет [хук сессии](../docs/agents.ru.md#откуда-данные) в настройки `claude` или `codex` либо убирает его; остальное в файле не меняется |
| `herdr-agents skills status -agents claude,codex` | Папки скиллов агентов и состояние `herdr-app`, `herdr-core` в них |
| `herdr-agents skills install -skill NAME -target ID [-force]` | Своя копия в папке `ID` (`agents` — `~/.agents/skills`, иначе папка агента); другие папки не меняются. Старая копия Herdr уходит в Корзину; чужое (и любая ссылка) заменяется только с `-force` |
| `herdr-agents skills remove -skill NAME -target ID` | Копия Herdr в папке `ID` уходит в Корзину; чужое не трогается |

## herdr-bots

Ссылка на локальный CLI [панели Bots](../docs/bots.ru.md) — `~/.local/bin/herdr-bots`.
`herdr-bots -h` перечисляет команды. `herdr-bots doctor -bot scout` проверяет демон, `hc`, хуки,
требования шаблона, недавние ошибки предварительных проверок и флаги агентов бота, ревьюера и правил.
Уберите `-bot scout` вне терминала бота для проверки всех ботов. Читайте строки `FAIL` даже при успешном коде выхода.

`herdr-bots doctor -agent KEY -json` проверяет вход выбранного агента из реестра. Команда завершается с
кодом 0 и возвращает `agent` и `status`. Возможные значения — `not_installed`, `signed_in`, `signed_out`
(с командой входа в `login`) и `error` (с причиной в `error`). Без проверки входа статус — `unavailable`.
Pi возвращает `unavailable` и `/login` в поле `login`. У Pi нет роли `bot`: Home Chat и автоматизации
он не ведёт. Он может быть воркером или ревьюером памяти; первый черновик пишет агент бота. У Pi нет
проверки лимитов и автоматического продолжения. Для воркера Pi подтвердите доверие к проекту в его
терминале, если Pi спросит.

`herdr-bots project open -dir DIR -agent claude` создаёт [чат в папке проекта](../docs/bots.ru.md#чат-в-папке-проекта)
без бота и печатает UUID владельца и самого чата. У проекта нет чата по умолчанию. Для отправки укажите оба UUID
в `herdr-bots send -bot OWNER -conversation CHAT -message-id KEY -text TEXT`.
Чтобы открыть тот же чат снова, передайте `-conversation CHAT` в `project open`.
`herdr-bots project set -bot UUID -permissions ask` или `full` меняет, что агенты могут делать без вопроса.

При создании ревьюер наследует агента и модель бота, если агент умеет проверять память.
Если опустить effort, уровень выберет агент.
Передайте `-review-model "" -review-effort ""`, чтобы оставить агенту оба выбора. В `set` (включая флаги
ревьюера), `automations add`, `automations edit` и `work start` смена агента очищает модель и уровень,
смена модели — уровень. Явные значения в той же команде сохраняются.

`new` по умолчанию включает ночную уборку, если бот умеет править память и есть проверяющий.
Явный `-tidy=true` требует обеих ролей. При смене агента бота на агента без `writer` команда `set`
той же записью выключает расписание, сообщает об этом в ответе (`notice` в JSON) и сохраняет профиль проверки.

Для [Telegram](../docs/bots.ru.md#telegram) выполните `herdr-bots connect telegram -bot scout` и введите токен
по запросу. После `/start` сверьте свой ID в **Channels** и подтвердите его командой
`herdr-bots connect telegram -bot scout -owner USER_ID`. Для ночных сводок выполните
`herdr-bots set -bot scout -telegram-tidy=true`, для повтора доставки — `herdr-bots retry -bot scout RUN`
с ID исходного запуска, для отключения — `herdr-bots disconnect telegram -bot scout`.

## Разработка

```sh
make lint   # gofmt, go vet
make test   # go test -race
make build  # ws, herdr-agents, herdr-bots и herdr-tools в bin/ для этого компьютера
```

Релизы собирает `make dist` в корне репозитория (`tools/dist.mjs`): `CGO_ENABLED=0`, версия — из `VERSION`
через `-ldflags -X herdr-tools/ws/internal/version.Version=…`.

## herdr-tools

Установщик релиза и запуск языковых серверов мода `code`. Коды выхода: 0, 1 — ошибка, 2 — использование,
3 — пакет LSP не установлен, 4 — `fs write`: файл изменился, 5 — `lsp remote`: нет ssh-соединения,
6 — `lsp remote`, `lsp install -on`: релиза нет на машине. `doctor -on` и `uninstall -on` передают код
запуска там (97 — этого релиза там нет).

| Команда | Что делает |
|---|---|
| `herdr-tools install -from DIR [-source DIST\|URL]` | Ставит релиз из папки (так делает скрипт установки модов, `shared/bootstrap.js`): ссылки в `~/.local/bin`, `git` на Mac без своего, `~/.local/bin` в `PATH` login shell, если его там нет. Чужой файл с тем же именем в `~/.local/bin` — отказ без изменений |
| `herdr-tools install -on MACHINE` | Релиз в работе на машину из `hc machine ls`: архив её платформы из источника релиза, сверка по его `SHA256SUMS` здесь и там, передача частями через `hc exec` в свою папку, там — `install -keep-newer`. Машине, где эта сборка уже есть (`versions/V/.archive-sha256`), ничего не отправляется; отсюда — одна установка на машину за раз |
| `herdr-tools install -from DIR -keep-newer` | Как `-from`, но более новый релиз остаётся в работе: этот ставится рядом и помечается использованным (`versions/V/.used`) |
| `herdr-tools update -check -on MACHINE` | Сравнивает машину из `hc machine ls` с этим компьютером, в JSON (`{machine, parts}`). Части: Herdr core (`hc`), herdr-tools (релиз, который работает здесь, по SHA-256 архива), моды и layout `herdr-ws` в домашней папке Herdr там (по суммам файлов и `ws-git/release.js`), каждый установленный агент (версия, недостающие флаги, работает ли). Состояние части — `current`, `behind`, `differs`, `newer`, `absent` или `blocked`; `update` говорит, можно ли выполнить шаг |
| `herdr-tools update -on MACHINE -step PART` | Подтягивает одну часть до этого компьютера: `core` (`hc machine update`, затем ждёт, пока машина подключится с этим hc), `tools` (`install -on`), `mods` (моды и layout Herdr этого компьютера, без `jsconfig.json`, `*.d.ts` и тестов; файлы там сначала уходят в `~/.local/share/herdr-tools/backups/mods-*.tar.gz`, остаются последние три) или ключ агента (`claude`, `codex`: его собственный `update` там, отказ, пока агент работает). Часть, которая там новее, не трогается. На машину — одно обновление за раз |
| `herdr-tools update -agents`, `update -agent KEY` | Агенты этой машины в JSON и собственная команда обновления агента здесь; отказ, пока агент работает |
| `herdr-tools doctor [-json] [-on MACHINE]` | Проверка установки, включая версию и API `ws`, `herdr-agents` и `herdr-bots`, здесь или на машине релизом, который там используют моды. Код 1 при проблеме |
| `herdr-tools uninstall [-version V] [-on MACHINE]` | Убирает свои ссылки, свои строки в профиле login shell и папку данных; моды и layout удаляют в Herdr. `-version`: только этот релиз, не тот, что в работе. `-on`: на машине, релизом, который в работе там (`-version` нужен релиз, который его знает: этот или новее) |
| `herdr-tools session-hook` | Его запускает хук сессии внутри Claude Code и Codex: называет сессию на её терминале Herdr. В разговор ничего не печатает |
| `herdr-tools lsp ensure\|stop\|status` | Демон языковых серверов на Node из пакетов |
| `herdr-tools lsp install [-source S] NAME...` | Пакеты LSP из источника релиза (или S — папки либо https-адреса) со сверкой SHA-256; Node приходит с первым. `-missing` — какие архивы понадобятся (JSON) |
| `herdr-tools lsp install -on MACHINE NAME...` | Пакеты на машине для релиза, который работает здесь: из https-источника машина берёт их сама, из папки этот компьютер присылает недостающие архивы (в папке должна быть платформа машины). Код 6 — релиза, который работает здесь, нет на машине |
| `herdr-tools lsp ls` | Пакеты релиза и установлены ли они |
| `herdr-tools lsp remote -on MACHINE` | Демон языковых серверов машины: запускается там в терминале hc (`herdr-lspd-<версия>`, релизом, который работает здесь), если не работает, доступен через порт, проброшенный по ssh-соединению hc (`ssh -S … -O forward`, проверка по `/id` демона, хешу его токена); печатает локальный порт и токен. Коды: 3 — Node или серверы не установлены там, 5 — нет ssh-соединения (`--via`), 6 — релиза, который работает здесь, нет на машине |
| `herdr-tools unlock [KEY]`, `unlock -on MACHINE [KEY]` | Добавляет SSH-ключ в агент: пароль со stdin, а с `-on` — через одно соединение на loopback, порт и токен которого команда печатает (для диалога модов). В файлы и аргументы пароль не попадает |
| `herdr-tools login -check MACHINE` | Подключает машину из `hc machine ls`, если ключей здесь достаточно; иначе печатает, чем можно войти: способы сервера и SSH-ключи здесь (JSON) |
| `herdr-tools login [-key FILE [-keychain]] MACHINE` | Входит по ключу, который попадает в SSH-агент здесь (`-keychain` сохраняет его пароль и в macOS Keychain), или по паролю, которым отвечает на вопрос ssh в `hc machine login`. Секрет принимает так же, как `unlock -on`. Незнакомый ключ сервера не принимает никогда |
| `herdr-tools fs read\|stat\|ls\|write` | Доступ редактора к файлам на другой машине: текстовый файл с отметкой (размер, mtime, inode, ctime), отметки, подпапки папки, запись целиком, только поверх файла, прочитанного последним (иначе код 4), и только если пришло `-size N` байт. `read -limit N` — самый большой текстовый файл, который он печатает (7 МиБ), больший — `large`; `write -expect STAMP` — отметка файла, прочитанного последним, `-new` — файла ещё не должно быть |
| `herdr-tools diagram [-appearance light\|dark] [-browser] [-out FILE] [--] SOURCE` | Диаграмма Mermaid в SVG (пакет merman) для мода `code`: в stdout или целиком в `FILE` (абсолютный путь). `-browser` — HTML-страница, текст остаётся текстом |
| `herdr-tools diagram -png [-region X,Y,W,H] (-px WxH\|-max N) -out FILE [--] SOURCE` | Чёткий PNG диаграммы или её части; печатает её viewBox (JSON) |
| `herdr-tools version` | Версия и API, JSON |
