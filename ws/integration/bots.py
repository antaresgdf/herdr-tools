"""Bot integration tests. Run with make check-bots."""
from contextlib import contextmanager
from datetime import datetime
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
from pathlib import Path
import shutil
import subprocess as sp
import sys
import tempfile
from threading import Thread
import time

WS = Path(__file__).resolve().parents[1]
SLUG = "a1234567890123456789"


def read(path):
    return json.loads(path.read_text()) if path.exists() else {}


def until(fn, seconds=15):
    end = time.monotonic() + seconds
    while time.monotonic() < end:
        result = fn()
        if result:
            return result
        time.sleep(.05)
    raise AssertionError(f"timeout at {fn.__code__.co_filename}:{fn.__code__.co_firstlineno}")


class Lab:
    def __init__(self, home):
        self.home = home
        self.bin = home / ".local/bin"
        self.bin.mkdir(parents=True)
        self.root = home / ".local/share/herdr-bots"
        self.state = self.root / "state"
        self.pub = self.state / "pub/status.json"
        self.env = dict(HOME=str(home), HC_SESSION=home.name, HERDR_APP_HOME=str(home / ".config/herdr-app"),
                        SHELL="/bin/zsh" if sys.platform == "darwin" else "/bin/sh",
                        PATH=f"{self.bin}:/usr/bin:/bin:/usr/sbin:/sbin", LANG="en_US.UTF-8",
                        CLAUDE_CONFIG_DIR=str(home / ".claude-test"), CODEX_HOME=str(home / ".codex-test"),
                        USER=home.name, TMPDIR=str(home))
        for key in ["CONFIG_HOME", "RUNTIME_DIR", "STATE_HOME", "DATA_HOME", "CACHE_HOME"]:
            path = home / key.lower()
            path.mkdir(mode=0o700)
            self.env["XDG_" + key] = str(path)
        config = home / "config_home/herdr-core"
        config.mkdir()
        (config / "config.toml").write_text('notes = false\n')
        (home / ".zprofile").write_text('export PATH="$HOME/.local/bin:/usr/bin:/bin:/usr/sbin:/sbin"\n')
        (home / "hc").symlink_to(shutil.which("hc"))
        # Hold a single send between the daemon's get and the real hc condition check.
        wrapper = self.bin / "hc"
        wrapper.write_text("""#!/bin/sh
if [ "$1" = connect ] && [ -f "$HOME/pause" ]; then
    request="$HOME/request.$$"
    cat > "$request"
    if grep -q '"method":"terminal.send"' "$request"; then
        mv "$HOME/pause" "$HOME/sending"
        while [ -f "$HOME/sending" ]; do sleep .05; done
    fi
    exec < "$request"
    rm "$request"
fi
exec "$HOME/hc" "$@"
""")
        wrapper.chmod(0o700)
        (self.bin / "caffeinate").symlink_to("/usr/bin/true")
        gh = self.bin / "gh"
        gh.write_text("""#!/bin/sh
echo "$*" >> "$HOME/gh.calls"
test "$*" = "pr view 87 --repo acme/api --json state,mergeable,headRefOid,statusCheckRollup" || exit 1
echo '{"state":"OPEN","mergeable":"MERGEABLE","headRefOid":"abc","statusCheckRollup":[{"__typename":"StatusContext","context":"ci","state":"SUCCESS"}]}'
""")
        gh.chmod(0o700)
        for agent in ["codex", "claude"]:
            path = self.bin / agent
            path.write_text(f"#!{sys.executable}\n" + (WS / "integration/agent.py").read_text())
            path.chmod(0o700)
        self.overlay = home / "overlay.json"
        self.overlay.write_text(json.dumps({"Replace": {"internal/trash/trash.go": "cmd/herdr-bots/testdata/trash.go"}}))

    def isolate_limits(self):
        # Keep plan checks away from the system Keychain, even with a private HOME.
        source = "internal/daemon/serve.go"
        serve = (WS / source).read_text()
        assert "return p.Fetch(ctx)" in serve
        serve = serve.replace("return p.Fetch(ctx)", "return limits.Report{Provider: p.Name(), Code: limits.CodeSignedOut}")
        (self.home / "serve.go").write_text(serve)
        overlay = read(self.overlay)
        overlay["Replace"][source] = str(self.home / "serve.go")
        self.overlay.write_text(json.dumps(overlay))

    def install(self, version, flags=""):
        release = self.home / version
        dest = release / "bin"
        dest.mkdir(parents=True)
        sp.run(["go", "build", "-overlay", self.overlay, "-ldflags",
                f"-X herdr-tools/ws/internal/version.Version={version} {flags}", "-o", dest,
                "./cmd/herdr-bots", "./cmd/herdr-tools", "./cmd/ws", "./cmd/herdr-agents"], cwd=WS, check=True)
        (dest / "rg").symlink_to("/usr/bin/false")
        info = json.loads(self.raw(dest / "herdr-bots", "version"))
        platform, arch = sp.check_output(["go", "env", "GOOS", "GOARCH"], cwd=WS, text=True).split()
        (release / "release.json").write_text(json.dumps(dict(info, os=platform, arch=arch)))
        print(self.raw(dest / "herdr-tools", "install", "-from", release))

    def raw(self, *args, code=0):
        p = sp.run(args, env=self.env, cwd=self.home, text=True, capture_output=True, timeout=25)
        assert p.returncode == code, (args, p.returncode, p.stdout, p.stderr)
        return (p.stderr if code else p.stdout).strip()

    def hc(self, *args):
        return json.loads(self.raw("hc", *args))

    def bots(self, command, *args):
        return json.loads(self.raw("herdr-bots", *command.split(), "-json", *args))

    def launch(self, name, *args):
        return self.hc("run", "--bg", "--no-notify", "--no-parent", "--name", name, *args)["address"]

    def start(self, name="herdr-bots"):
        self.daemon = self.launch(name, "--label", "herdr.bots=daemon", self.bin / "herdr-bots", "serve")
        self.pid = self.hc("get", self.daemon)["pid"]
        until(lambda: read(self.pub).get("daemon", {}).get("pid") == self.pid)
        print("serve", self.daemon, self.pid)

    def runs(self):
        return [read(p) for p in (self.state / "runs").glob("*.json")]

    def dump(self):
        print("status", read(self.pub))
        print("runs", [(r["prompt"][:60], r["status"], r.get("reason"), r.get("terminal")) for r in self.runs()])
        for path in [*(self.state / "log").glob("*.log"), *self.home.glob("t*.log")]:
            print(path.name, path.read_text()[-700:])
        for t in self.hc("ls", "--all")["terminals"]:
            print(t.get("name"), t["address"], t["state"], t.get("status"))
            print(self.raw("hc", "read", "--lines", "0", t["address"])[-700:])


@contextmanager
def lab(telegram=None):
    with tempfile.TemporaryDirectory(prefix="bots-", dir="/tmp") as scratch:
        b = Lab(Path(scratch).resolve())
        b.isolate_limits()
        flags = ""
        if telegram:
            security = b.home / "security"
            security.write_text('#!/bin/sh\ncat "$HOME/.local/share/herdr-bots/state/bots/"*/telegram.token\n')
            security.chmod(0o700)
            flags = f"-X herdr-tools/ws/internal/keychain.security={security} -X herdr-tools/ws/internal/source/telegram.api={telegram}"
        b.install("0.9.1", flags)
        core = b.hc("server", "start")
        print(core)
        assert core["live"] == core["finished"] == 0
        try:
            assert not b.hc("machine", "ls")["machines"]
            check = b.raw("hc", "exec", "--", "/bin/sh", "-c",
                          'echo "$HOME" "$HC_SESSION"; command -v claude; command -v codex; command -v gh')
            assert check.splitlines() == [f"{b.home} {b.home.name}", *[str(b.bin / s) for s in ("claude", "codex", "gh")]], check
            yield b
        except Exception:
            b.dump()
            raise
        finally:
            assert b.hc("server", "status")["core"]["id"] == core["core"]["id"]
            for t in b.hc("ls")["terminals"]:
                assert Path(t["cwd"]).is_relative_to(b.home), t
                b.hc("kill", t["address"])
            print(b.hc("server", "stop"))


def telegram():
    updates, messages, signals = [], [], []

    class API(BaseHTTPRequestHandler):
        def log_message(self, *args):
            pass  # The URL contains the token.

        def do_POST(self):
            method = self.path.rsplit("/", 1)[1]
            body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
            if method == "getUpdates":
                while updates and updates[0]["update_id"] < body.get("offset", 0):
                    updates.pop(0)
                time.sleep(.3)
                result = updates[:]
            elif method == "sendMessage":
                messages.append(body)
                result = dict(message_id=100 + len(messages))
            else:
                signals.append((method, body))
                result = True
            self.send_response(200)
            self.end_headers()
            try:
                self.wfile.write(json.dumps(dict(ok=True, result=result)).encode())
            except (BrokenPipeError, ConnectionResetError):
                pass

    with ThreadingHTTPServer(("127.0.0.1", 0), API) as server:
        Thread(target=server.serve_forever, daemon=True).start()
        try:
            with lab(telegram=f"http://127.0.0.1:{server.server_port}") as b:
                bot = b.bots("new", "-trust", "-agent", "codex", "-tidy=false", "-name", "Ada", SLUG)
                b.private = b.state / "bots" / bot["id"]
                config = b.root / "bots" / SLUG / "bot.json"
                channel = dict(binding="test", since=datetime.now().astimezone().isoformat(), id=88, name="AdaBot")
                config.write_text(json.dumps(dict(read(config), telegram=channel)))
                token = "88:private-test-token"
                (b.private / "telegram.token").write_text(token)
                b.start()
                chat = dict(type="private", id=19)
                owner = {"from": {"id": 12}}
                updates.append(dict(update_id=10, message=dict(owner, chat=chat, message_id=3, text="/start", date=int(time.time()))))
                until(lambda: read(b.pub)["bots"][0]["telegram"].get("request") and not updates)
                b.bots("connect telegram", "-bot", SLUG, "-owner", "12")
                assert token not in json.dumps([b.runs(), read(b.pub), messages, signals, list(journal(b))])
                assert all(token not in p.read_text() for p in (b.state / "log").glob("*.log"))
        finally:
            server.shutdown()


def check(b):
    b.start()
    assert f"pid {b.pid}" in b.raw("herdr-bots", "serve", code=1)
    b.bots("new", "-trust", "-agent", "codex", "-tidy=false", "-name", "Ada", SLUG)


def journal(b):
    for p in sorted((b.private / "journal").glob("*.jsonl")):
        for line in p.read_bytes().split(b"\n")[:-1]:
            yield json.loads(line)


def release(b):
    old = b.bin.joinpath("herdr-bots").resolve()
    b.install("0.9.2")
    assert b.hc("get", b.daemon)["state"] == "finished"
    assert "not the current release" in b.raw(old, "serve", code=1)
    other = b.launch("herdr-bots", "/bin/cat")
    b.start("renamed")
    assert read(b.pub)["daemon"]["version"] == "0.9.2"
    out = b.raw("herdr-tools", "uninstall")
    assert str(b.root) in out and "chats" in out and not (b.bin / "herdr-bots").exists()
    assert b.hc("get", b.daemon)["state"] == "finished"
    assert b.hc("get", other)["state"] == "live"
    assert (b.root / "bots" / SLUG / "bot.json").exists()


if __name__ == "__main__":
    sp.run(["node", "--test", WS / "integration/pi.test.mjs"], check=True)
    telegram()
    with lab() as test:
        check(test)
        release(test)
