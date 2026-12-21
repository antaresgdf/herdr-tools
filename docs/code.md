# The code mod

**English** | [Русский](code.ru.md)

Viewing and editing code in Herdr, modeled on VS Code: the space's file tree, editor tabs, syntax colors,
search, code navigation through language servers (LSP), Markdown preview with Mermaid diagrams, image preview.

- `mods/code/` — the `code` mod (installed into `~/.config/herdr-app/mods/code`).
- `lspd/` — the language-server daemon (see [lspd/README.md](../lspd/README.md),
  protocol — [lspd/PROTOCOL.md](../lspd/PROTOCOL.md)). `herdr-tools lsp ensure` starts it.
- [keys.json](../keys.json) holds editor, global and [layout keys](bots.md#home-chat-and-tabs).

## Install

Installed with the whole environment: see [README](../README.md#install). The `herdr-ws` layout holds the `code`
panel and the **Files** button in the tab row.

## What you see

- **Files button** in the tab row (next to Repos), ⇧⌘E — the side panel:
  - *Files* — the tree of the shown space's working folder: a ws task or project, otherwise a git repository,
    otherwise the folder. Folders first, names in natural order (`file2` before `file10`), a chain of single
    folders on one row (`src/main/java`). Color is the git status (a dot for a folder); files from `.gitignore`
    are dimmed (the eye in the header hides them). A dot marks an unsaved file, a red number LSP errors, a number of another color
    warnings. The editor's active file is expanded and selected. Click — a preview tab, double click or Enter — a
    regular tab. Arrows, Home, End, Enter, Space, F2, ⌘⌫ or Delete. Right click: open, new file or folder (the
    name `a/b.go` creates folders), find in folder, open a terminal, reveal in Finder (on Linux — open the folder;
    only in a space on this computer), copy path, copy relative path, rename, move to Trash (with confirmation).
  - *Search* — project search through ripgrep: `.gitignore` is respected, dotfiles are searched, `.git` is not.
    Match case (Aa), whole word (ab), regex (.*), include/exclude filters. Searches as you type.
  - *Problems* — errors and warnings of the language servers for open files.
  - *References* — results of "Find all references" and of several definitions.
- **A project file is a Herdr tab**, like an editor tab in VS Code: beside the space's terminals and agents, and Herdr
  switches them with its own keys (⇧⌘[ / ⇧⌘]). The pane title is the file's path in the project, the tab name is
  the file name (`● ` before it — unsaved edits). You can split a terminal next to it.
  - Preview: a file opened with one click replaces the previous preview. An edit, a second click, Enter or
    ⌘K Enter keeps it. An open file does not open twice: its tab is
    shown. Opening gives the file the keyboard.
  - The toolbar above the file: Go Back and Go Forward, word wrap (source text only), the Markdown preview's
    width (preview only), the Markdown preview toggle.
  - Banners, the status bar under the file: errors and warnings (a click opens Problems), the message under the
    cursor (the most severe one), Ln/Col, indentation, line ending, language, language server state. A narrow bar
    hides the line ending first, then indentation, language, Ln/Col. A Markdown preview shows no Ln/Col,
    indentation or line ending.
  - Closing a space tab with Herdr's cross skips the prompt. Backed-up edits return with a notification
    when you reopen the file. For a bot file, this requires a known bot UUID. ⌘W in the editor asks.
  - Markdown opens as a preview (links to files open in the editor). ⇧⌘V, the button in the toolbar, the
    context menu or the palette command "Code: Toggle Markdown Preview" switch between the preview and the source.
    The preview is a centered page (up to 900 px) or the pane's full width: the toolbar button, the context menu
    or "Code: Toggle Markdown Full Width" switch every preview, and the choice is kept.
    A ` ```mermaid ` block shows as its diagram, in the theme's light or dark look. The renderer (merman) is a
    package installed on demand: until it is there, the block shows its code and an **Install merman** button.
    A diagram with an error shows the error above its code.
  - A diagram under the pointer shows two buttons: **Full Screen** (or a double click) and **Open in Browser**.
    Full screen fits the diagram to the window. The wheel and the trackpad move it, a drag moves it, ⌘ with the
    wheel or a pinch zooms around the pointer, up to 800%; ⌘= / ⌘- zoom, ⌘0 fits, ⌘1 shows 100%, a double click
    switches between fit and 100%. Esc closes. While it moves the diagram may look soft; a moment after it
    stops, the part on screen is drawn sharp. The browser gets an HTML page with the diagram's
    text as text: select and find it, zoom without limit.
    Images (PNG, JPEG, GIF, WebP, BMP, ICO, SVG): size, fit or 100% on click.
    Binary and too large files do not open.
  - An agent or a script opens a file the same way:
    `herdr-app do tab.new '{"name":"main.go","mod":"code","props":{"view":"editor","id":"x1","path":"/abs/main.go","line":12}}'`.
- Files opened from a bot's settings use the [bot tabs](bots.md#home-chat-and-tabs). The editor asks
  about unsaved changes before you leave a bot file. Files keeps the space's folder and machine.
  **Find in Files** keeps selections from bot files local, even after you edit the query.
  Switching to a remote workspace clears that query.
- **Quick Open** (⌘P in the editor, palette "Code: Go to File…"): fuzzy file search (`main.go:12` — to a line),
  `:` — line, `@` — symbol in the file, `#` — symbol in the project. An empty query lists recent files.
- **Links in the terminal**: ⌘-click on `path:line:col` opens the file in its space. Folders and binary files
  other than images (PDF, archives) open in the system, as before.

## Keys (in the editor)

| Key | Action |
|---|---|
| ⌘S / ⌥⌘S | save / save all |
| ⌘W | close the file (asks about unsaved text) |
| ⌘K Enter | keep the preview open |
| ⌘P, ⌃G, ⇧⌘O, ⌘T | Quick Open: file, line, symbol in file, symbol in project |
| ⌘F / ⌥⌘F, ⌘G / ⇧⌘G | find / replace, next / previous |
| ⇧⌘F | project search (with the selected text; outside the editor too). Bot files use a separate local search field |
| F12, ⌘F12, ⇧F12 | definition, implementations, all references; ⌘-click — definition |
| F2 | rename symbol |
| ⌘K ⌘I | description of the symbol under the cursor |
| ⌘K ⌘Q | go to the last edit |
| ⇧⌥F, ⌘., ⌃⇧R, ⇧F10 | format document, quick fix, refactor, context menu |
| ⌃- / ⌃⇧- | back / forward through jumps |
| ⇧⌘V, ⌥Z | Markdown preview, word wrap |
| ⇧⌘E, ⇧⌘M | Files panel, Problems (outside the editor too) |

On install the agent adds them to `keys.json` (the `mod:code` section and three global keys). It does not
replace a key you already bound to something else without asking you.

## How it works

- Files here are read through `exec` and written with `writeTextFile`, atomically and only if the file has not
  changed since it was read. On another machine `herdr-tools fs` does both there: `fs read` gives the text and its
  stamp (size, modification time, inode and change time), `fs write -expect STAMP` writes a temporary file beside
  it, keeps its mode (the owner and other hard links do not carry over) and renames it over the file, so the
  file's folder must take a new file. A link is followed; one that names another file by the end of the write is a
  conflict. A read-only file is refused. A stamp that is no longer the one read is a
  conflict: it is checked before the text arrives and again right before the rename, one `fs write` at a time. A
  new file (`-new`) gets the mode the umask leaves and never replaces one that appeared meanwhile. hc sends the
  text there.
- Changes on this computer's disk show within about a second (`shared/watch.js`, over Herdr's `watchFolder`): the
  tree, its Git marks, and open files, images and files that did not exist yet included. A worktree's index and HEAD
  are in its repository's `.git`, so that folder is followed too. Workspaces and files opened through symbolic links
  are followed where they really are. A folder that cannot be followed is read again every 10 seconds. A home folder
  as the workspace is polled every 5 seconds.
- Changes on another machine are polled: the tree every 5 seconds, a shown file every 4 seconds, a file in a tab behind
  others every 30 seconds. A poll of a file is one `fs stat`; the file is read again only when its stamp changed.
- Conflict: the file changed outside the editor (for example, by an agent). A clean buffer just reloads. With
  unsaved edits the editor keeps your text and shows a banner: Compare…, Reload from Disk (gives up your
  text) or Keep Mine. Overwriting writes over the version the diff showed; a later change is a new conflict. A file that became binary, non-UTF-8, too large or a folder is not compared or
  overwritten: the banner says what it is now, and the editor keeps your text.
- Hot exit: one second after an edit, unsaved text is copied to `~/.config/herdr-app/data/code/backups/` and comes
  back the next time the file opens. Bot file drafts are tied to the bot's UUID. If the editor cannot
  read it from `bot.json` when opening the file, it skips draft backup and recovery and cannot save the file.
  Saving also requires the same UUID to be readable again. If verification fails, the editor explains why
  and keeps your edits on screen. Copy them before reopening the file.
  If the file changed since the backup, a banner lets you compare, restore or discard the draft.
  The text stays on offer until you answer, also when the file changes again. If the file
  is gone or cannot be edited now, the editor opens with your text.
- Line endings (LF/CRLF), BOM and encoding are kept. A non-UTF-8 file opens read-only.
  `.editorconfig`: indentation, `trim_trailing_whitespace`, `insert_final_newline`; without it the indentation is
  guessed from the file.
- Up to 2 MB — editing with syntax colors; up to 7 MB — read-only without colors; larger — does not open.
  An image over 5 MB is not shown, in its tab or in the preview.
- Herdr's `EditorState` gives the syntax colors. It has no TypeScript grammar: TS uses the JavaScript grammar.
- Herdr shows images only from its own folder: the mod copies them to `~/.config/herdr-app/data/code/images/`.
- Diagrams: Herdr's Markdown view shows no images, so the preview draws the text between diagrams as separate
  views and each diagram as an image. A line of nothing but images (`![alt](src)`) shows them the same way; an
  image by a web address is not fetched. `herdr-tools diagram` renders a block on this computer with
  [merman](https://github.com/Latias94/merman) (Mermaid without a browser) to SVG with the text as outlines.
  The SVGs (and the browser's pages) are cached in `~/.config/herdr-app/data/code/diagrams/` by source, look and renderer version (a new
  merman draws them anew); a diagram unused for 30 days leaves the cache. `herdr-tools diagram -out` writes each
  file whole (a temporary file and a rename), so copies of the mod never read half of one.

## Limits

- In a space on another machine the language servers run there: `herdr-tools lsp remote -on MACHINE` starts that
  machine's daemon in a terminal of hc there (`herdr-lspd-<version>`: each release keeps its own daemon) and forwards a port to it on hc's own ssh connection,
  with no sign-in of its own; the forward is checked by the daemon's `/id` (a hash of its token, so the token goes to no other machine). Their packages install there
  (`herdr-tools lsp install -on MACHINE`): from the release's https source, or, for a release installed here from a
  dist folder, sent from that folder, which must hold the machine's platform (`node tools/dist.mjs --all`). A machine reached with `--via` has
  no ssh connection, and no language servers.
- Language servers install on demand: a file without a server shows **LSP: install …** in the status bar
  (a click, or the palette command "Code: Install Language Server", `code.installLsp`).
- No inline error marks, no completion and no hover popups at the cursor: `EditorState` gives no decorations and
  no cursor coordinates. Errors are in the status bar and Problems; the symbol description is above the status bar.
- Find in file selects a match but does not highlight all of them at once. No project-wide replace.
- Diagrams: only ` ```mermaid ` (or `~~~mermaid`) blocks at the start of a line; one in a blockquote stays code.
  A block over 100 KB is not rendered. A selection does not run across a diagram. merman's look can differ from Mermaid's in a browser. Its Linux
  build needs glibc 2.39 (Ubuntu 24.04, Debian 13) and a system font (Fontconfig).
- Full screen draws PNGs, not the SVG: Herdr draws an SVG at its drawn size and draws nothing for a very large
  one (a 2423×7671 diagram at 100% on a Retina screen), while it scales a PNG. `herdr-tools diagram -png`
  draws a backdrop of the whole diagram (4096 px on its longer side) that every gesture moves and scales, and,
  once a gesture stops, the part on screen at the zoom (`-region`, about 0.1 s), from merman's SVG with real
  text. The PNGs are drawn for a Retina screen.
- Project search results arrive all at once when ripgrep finishes. It stops at 5000 matches, 500 per file, and
  skips files over 4 MB.
- A folder in the tree shows its first 3000 entries.
