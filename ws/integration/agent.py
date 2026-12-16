"""Interactive fixture for hc workers."""
import json
import os
from pathlib import Path
import select
import subprocess
import sys
import time
import tty

if "--help" in sys.argv:
    print("--print --model --effort --tools --no-session-persistence --output-format --system-prompt",
          "--permission-mode --json-schema --settings --resume",
          "--config --no-daemon --dangerously-bypass-approvals-and-sandbox --disable resume",
          "--ephemeral --sandbox --skip-git-repo-check --color --output-last-message --output-schema")
    sys.exit()

app = Path(sys.argv[0]).name
home = Path.home()
if os.getenv("HERDR_BOT_BG") == "tidy":
    prompt = sys.stdin.read()
    material = Path("input.txt").read_text()
    assert "QUOTED_DIFF" not in material
    review = "--output-schema" in sys.argv
    path = Path("MEMORY.md")
    if "owner undo:" in material:
        assert "undone by owner: night edit" in material and "night edit" not in path.read_text()
        assert "remember this" not in material and "edit-memory" in material
        (home / "undo-seen").touch()
    elif review:
        assert "+night edit" in prompt
        (home / "reviewing").touch()
        while not (home / "continue-review").exists():
            time.sleep(.05)
    else:
        assert "remember this" in material
        path.write_text(path.read_text().replace("old line", "night edit"))
    reply = json.dumps(dict(verdict="keep", summary="Reviewed", soul="Proposal")) if review else "Done"
    Path(sys.argv[sys.argv.index("-o") + 1]).write_text(reply)
    sys.exit()

address = os.environ["HC_TERMINAL_ID"]
pipe = home / address
os.mkfifo(pipe)
control = os.open(pipe, os.O_RDWR)
tty.setraw(0)
os.write(1, b"\033[?2004h")
log = (home / (address + ".log")).open("a", buffering=1)


def status(state):
    name = "claude-code" if app == "claude" else "codex"
    print(f"\033]7501;state={state}:app={name}\007", end="", flush=True)
    print(state, file=log)


def submit(message):
    status("working")
    print(json.dumps(message, ensure_ascii=False), file=log)
    if "HERDR_BOT_WORKER" in os.environ:
        assert "HERDR_BOT_ID" not in os.environ and not Path("bot.json").exists()
        assert message.startswith("[herdr-bots job: work ") and "Run checks" in message
        Path("received").write_text(message)
        return
    status("done")


status("idle")
buf = b""
while True:
    for fd in select.select([0, control], [], [])[0]:
        raw = os.read(fd, 65536)
        if not raw:
            sys.exit()
        if fd == control:
            for word in raw.decode().splitlines():
                if word == "report":
                    command = Path("received").read_text().splitlines()[-1].split()
                    assert command[-2:] == ["-text-file", "FILE"]
                    Path("report.txt").write_text("Checks passed")
                    Path("checks.log").write_text("PASS")
                    command[-1:] = ["report.txt", "-file", "checks.log"]
                    key = subprocess.check_output(command, text=True).strip()
                    Path("checks.log").unlink()
                    Path("report.txt").unlink()
                    Path("submitted").write_text(key)
                    sys.exit()
                else:
                    status(word)
        else:
            buf += raw
            if buf.endswith(b"\r"):
                submit(buf[:-1].replace(b"\033[200~", b"").replace(b"\033[201~", b"").decode().replace("\r", "\n"))
                buf = b""
