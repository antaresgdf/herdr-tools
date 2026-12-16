# Glossary / Глоссарий

The terms of the documentation, in English and Russian. Use them the same way in both languages; keep the
words in the last column untranslated. Термины документации на английском и русском. Используйте их одинаково
в обоих языках; слова из последней колонки не переводите.

| English | Русский | Meaning |
|---|---|---|
| project | проект | a folder with `.ws.json`: a monorepo or a multi-repo |
| monorepo | монорепо | a project whose root is the main checkout of its only repository |
| multi-repo | мультирепо | a project whose root is not git and holds clones of its repositories |
| project root | корень проекта | the project's folder, where `.ws.json` is |
| clone, main clone | клон, основной клон | a repository's main checkout in the project root |
| task | задача | a branch with the task's name in every repository of the project, each in its own worktree |
| task root | корень задачи | `<project>.tasks/<task>/`, the task's folder |
| worktree | worktree | a git checkout of a repository that shares its history with the clone |
| base | база | the ref a task branches from: `origin/HEAD` or `--base` |
| setup | setup | the command run in a new worktree (`npm ci`) |
| link / copy | ссылка / копия | how a task gets a root file: a symbolic link to it, or its own copy |
| finding | находка | a difference that `ws check` reports between `.ws.json`, the tasks and the disk |
| fix | исправление | the repair of a finding that loses no work (`ws fix`) |
| unborn | без коммитов (`unborn`) | a repository without commits |
| origin | origin | the repository's remote |
| upstream | upstream | the remote branch a local branch tracks |
| space | space, пространство | Herdr's unit of work: tabs and panes in one folder on one machine |
| tab, pane | вкладка, pane | Herdr's tabs and the panes inside them |
| layout | layout | Herdr's window arrangement; this repository ships `herdr-ws` |
| mod | мод | a Herdr extension: `code`, `ws-git`, `herdr-agents`… |
| shipped mod | встроенный мод | a mod that comes with Herdr (`sheet-side`, `sheet-tabs`, `new-menu`) |
| clone (of a mod) | клон (мода) | a copy of a shipped mod with only its `herdr` import changed |
| fork (of a mod) | форк (мода) | a clone that herdr-tools changes further |
| shared key | shared-ключ | a value mods share through Herdr's `shared` (`ws.spaces`) |
| release | релиз | the archive of the CLIs that the mods install, named in `release.js` |
| API | API | the version of the contract between the mods and the CLIs |
| agent | агент | a coding agent in Herdr: Claude Code, Codex… |
| default agent | агент по умолчанию | the agent marked with a star in Agents settings |
| bot | бот | a local Claude Code or Codex agent with its own home, memory and skills |
| bot home | дом бота | the folder the agent starts in, under `~/.local/share/herdr-bots/bots/` |
| slug | короткое имя папки (slug) | the bot's folder name, used with `-bot` in the CLI |
| Home Chat | Home Chat | the bot's main conversation, shared across spaces |
| automation, rule | автоматизация, правило | a request triggered by a schedule, event or one-time wait |
| run | запуск | one attempt to carry out a queued request |
| item | дело | a numbered commitment with a completion criterion and a record of progress |
| worker | воркер | an agent the bot starts for an item in a separate terminal outside the bot home |
| bot template | шаблон бота | instructions, a skill and an automation to try in a new bot |
| Needs you | Needs you | item questions and terminals waiting for input |
| Inbox | входящие (Inbox) | results, errors and memory summaries from all bots |
| hook | хук | an agent callback that reports a session, prompt or answer |
| journal | журнал | a bot's record of sessions, prompts and answers |
| tidy-up, reviewer | уборка памяти, ревьюер | a two-pass memory review and the agent that checks and corrects the draft |
| Undo | отмена (Undo) | reversing one entry in a bot's file history |
| task agent, commit agent | агент задач, агент коммитов | the project's profiles in `.ws.json` `agents` |
| effort | effort | the agent's reasoning level (`low`, `high`…) |
| plan limits | лимиты плана | the session and weekly windows of an agent's plan: Claude, ChatGPT (Codex), OpenCode Go, GLM Coding Plan |
| language server (LSP) | языковой сервер (LSP) | a program that gives code navigation and problems for a language |
| machine | машина | a computer from `hc machine ls` where a space can run |
