"""make check-chat. Real bot binary, private hc and Codex, no external provider."""
from concurrent.futures import ThreadPoolExecutor
from contextlib import contextmanager
import hashlib
import json
import os
import shlex
import signal
import subprocess as sp

from bots import journal, read, until
from chat import Codex, command, lab, message, question, scripted


@contextmanager
def stand(client=Codex):
    with lab(client, "chat-cli") as b:
        b.isolate_limits()
        b.install("0.9.1")
        # pathx.Canonical checks spelling by reading each ancestor directory.
        b.guard[-1] += '\n(allow file-read-data (literal "/private/tmp"))'
        codex = b.bin / "codex"
        codex.write_text("#!/bin/sh\nexec " + shlex.join([*b.guard, Codex.exe]) + ' "$@"\n')
        # command/exec cannot nest a second macOS sandbox inside b.guard.
        b.config.write_text('sandbox_mode="danger-full-access"\ntui.animations=false\n' +
                            b.config.read_text().replace("gpt-5.4", "gpt-6.3-astra"))
        with b.config.open("a") as config:
            config.write('[shell_environment_policy]\ninherit="core"\nset.KEEP_PROBE="kept"\n')
            # Route the worker's CLI to this lab's private core.
            for key in ("HC_SESSION", "XDG_RUNTIME_DIR", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME"):
                print(f'set.{key}="{b.env[key]}"', file=config)
        version = b.raw(codex, "--version")
        print(version)
        assert version.endswith("0.177.4")
        core = b.hc("server", "start")
        assert core["live"] == core["finished"] == 0
        try:
            assert b.raw("hc", "exec", "--", "/bin/sh", "-c", 'echo "$HOME $HC_SESSION"') == f"{b.home} {b.home.name}"
            yield b
        except Exception:
            print("Provider errors", b.errors)
            b.dump()
            raise
        finally:
            b.release.set()
            assert b.hc("server", "status")["core"]["id"] == core["core"]["id"]
            for t in b.hc("ls")["terminals"]:
                b.hc("kill", t["address"])
            b.hc("server", "stop")


def select(b, bot):
    b.bot = b.root / "bots" / bot["slug"]
    b.private = b.state / "bots" / bot["id"]
    b.address = ["-bot", bot["id"]]
    info = b.bots("chat", *b.address)
    assert info["bot"] == bot["id"] and b.bots("chat", *b.address) == info
    b.address += ["-conversation", info["conversation"]]
    b.snapshot = b.pub.parent / f'chat-{bot["id"]}-{info["conversation"]}.json'


def wait(b, state, run=None):
    def ready():
        v = read(b.snapshot)
        if v.get("state") in state.split() and (not run or v["run"] == run):
            return v
    v = until(ready, 35)
    print(v["state"], v.get("status"), v.get("reason", ""))
    return v


def tools(b):
    project = b.home / "project"
    project.mkdir()
    (project / "spec").write_text("Run checks")
    (project / "report.md").write_text("Checks passed")
    b.commands = [
        ["item", "add", "-title", "Checks", "-done-means", "Ready"],
        ["reply", "-file", str(project / "report.md")],
        ["work", "start", "-item", "1", "-cwd", str(project), "-agent", "claude", "-spec-file", str(project / "spec")],
        ["set", "-setup", "done"],
    ]
    script = " && ".join(shlex.join(["herdr-bots", *args]) for args in b.commands)
    return command(f"""set -e
test "$(command -v herdr-bots)" = "{b.bin}/herdr-bots"
test "$KEEP_PROBE" = kept && test "$TMPDIR" = "{b.home}" && test "$LANG" = en_US.UTF-8 || exit 1
test -z "$HERDR_BOT_WORKER$HERDR_BOT_WORK_ID$HC_TERMINAL_ID"
herdr-bots item list
code=0
HERDR_CONVERSATION_ID=foreign herdr-bots set -setup done || code=$?
test "$code" = 6
for action in rm new connect undo; do
    code=0
    herdr-bots "$action" 2>owner.log || code=$?
    test "$code" = 6
    grep -q 'requires the owner' owner.log
done
{script} && touch verified""", yield_time_ms=10000)


def verify_tools(b, v):
    bot = b.address[:2]
    assert (b.bot / "verified").exists(), "Codex tool checks failed"
    assert b.bots("show", *bot)["setup"] == "done"
    items = b.bots("item list", *bot)
    assert len(items) == 1 and items[0]["chat"]["conversation"] == b.address[-1]
    until(lambda: (b.home / "project/received").exists(), 30)
    r = read(b.state / "runs" / (v["run"] + ".json"))
    files = b.state / "runs" / r["id"] / "files"
    assert len(r["result"]["files"]) == 1
    assert (files / r["result"]["files"][0]).read_text() == "Checks passed"
    verify_refused(b, v)


def verify_refused(b, v):
    files = b.state / "runs" / v["run"] / "files"
    bot = b.address[:2]
    env = dict(b.env, HERDR_BOT_ID=bot[1], HERDR_CONVERSATION_ID=v["conversation"],
               HERDR_RUN_ID=v["run"], HERDR_ATTEMPT=str(v["attempt"]))

    def effects():
        return (b.bot.joinpath("bot.json").read_bytes(), b.bots("item show", *bot, "1"),
                sorted(r["id"] for r in b.runs()), sorted(files.rglob("*")))
    before = effects()
    for args in b.commands:
        result = sp.run(["herdr-bots", *args], env=env, cwd=b.bot, capture_output=True, timeout=10)
        assert result.returncode == 6, (args, result)
    assert effects() == before
    print("Four writes refused without changes", v["run"])


def crash(b, send):
    def hold(body):
        b.waiting.set()
        assert b.release.wait(20)
        return [message("AFTER-CRASH")]
    b.script = hold
    send()
    assert b.waiting.wait(20)
    v = wait(b, "running")
    until(lambda: any(e.get("run") == v["run"] and e["event"] == "accepted" for e in journal(b)))
    requests = len(b.requests)
    assert b.hc("get", b.daemon)["pid"] == b.pid
    os.kill(b.pid, signal.SIGKILL)
    until(lambda: b.hc("get", b.daemon)["state"] == "finished")
    b.release.set()
    b.start()
    until(lambda: read(b.snapshot).get("status") in ("done", "error", "canceled") and
          read(b.snapshot).get("run") == v["run"], 35)
    end = read(b.snapshot)
    assert end.get("status") != "canceled" or end.get("reason") == "interrupted", end
    assert len(b.requests) == requests


def doctor_start(b, bot):
    args = ["-bot", bot["id"]]
    before = b.bots("doctor", *args)
    assert {"daemon_stopped", "trust"} <= {f["code"] for f in before["findings"]}
    with ThreadPoolExecutor(2) as pool:
        reports = list(pool.map(lambda _: b.bots("doctor", "-fix", *args), range(2)))
    assert sum(r["outcome"] == "fixed" for d in reports for r in d["repairs"]) == 1, reports
    assert all(any(f["code"] == "trust" for f in d["findings"]) for d in reports)
    terms = [t for t in b.hc("ls", "--all")["terminals"] if t.get("name") == "herdr-bots"]
    assert len(terms) == 1 and terms[0]["state"] == "live", terms
    b.daemon = terms[0]["address"]
    b.pid = b.hc("get", b.daemon)["pid"]
    assert read(b.pub)["daemon"]["pid"] == b.pid
    print("Concurrent Fix started one shared daemon, trust still required")


def doctor_restart(b):
    for code in ("daemon_mismatch", "daemon_hung"):
        status = read(b.pub)
        if code == "daemon_mismatch":
            status["daemon"]["api"] -= 1
        else:
            status["daemon"]["tickAt"] = "2000-01-01T00:00:00Z"
            b.pub.write_text(json.dumps(status))
            d = b.bots("doctor", "-fix")
            assert not d["repairs"] and any(f["code"] == "daemon_tick" for f in d["findings"]), d
            (b.state / "daemon.sock").unlink()
        b.pub.write_text(json.dumps(status))
        if code == "daemon_hung":
            wrapper = b.bin / "hc"
            original = wrapper.read_text()
            wrapper.write_text('#!/bin/sh\n[ "$1" = run ] && exit 1\n' + original)
            failed = b.bots("doctor", "-fix")
            wrapper.write_text(original)
            assert any(r["code"] == code and r["outcome"] == "failed" for r in failed["repairs"]), failed
            assert any(f["code"] == "daemon_stopped" for f in failed["findings"])
            code = "daemon_stopped"
            print("Restart interrupted after stopping hung daemon, retrying")
        d = b.bots("doctor", "-fix")
        assert any(r["code"] == code and r["outcome"] == "fixed" for r in d["repairs"]), d
        assert b.hc("get", b.daemon)["state"] == "finished"
        b.daemon = b.hc("get", "herdr-bots")["address"]
        b.pid = b.hc("get", b.daemon)["pid"]
        assert read(b.pub)["daemon"]["pid"] == b.pid and not d["findings"], d
        print("Restarted", code, b.daemon)


def legacy(b):
    bot = b.bots("new", "-trust", "-agent", "codex", "-tidy=false", "-name", "Legacy", "legacy")
    home = b.root / "bots" / bot["slug"]
    data = read(home / "bot.json")
    del data["trust"]
    (home / "bot.json").write_text(json.dumps(data))
    old_id = "r_" + hashlib.sha256((bot["id"] + "\0start").encode()).hexdigest()
    old = dict(id=old_id, bot=bot["id"], agent=bot["agent"], source="job", runsIn="chat", resultsTo="none",
               prompt="start\nStart the introduction now. Follow the first-run instructions in your session context.",
               number=1, createdAt=data["tidy"]["since"], endedAt=data["tidy"]["since"],
               status="error", reason="delivery_unknown")
    (b.state / "runs").mkdir(exist_ok=True)
    (b.state / "runs" / (old_id + ".json")).write_text(json.dumps(old))
    hooks = {
        ".codex/hooks.json": '''{
  "hooks": {
    "SessionStart": [{"hooks":[{"type":"command","command":"'$HOME/.local/bin/herdr-bots' hook codex","timeout":2}]}],
    "UserPromptSubmit": [{"hooks":[{"type":"command","command":"'$HOME/.local/bin/herdr-bots' hook codex","timeout":2}]}],
    "Stop": [{"hooks":[{"type":"command","command":"'$HOME/.local/bin/herdr-bots' hook codex","timeout":2}]}],
    "SessionEnd": [{"hooks":[{"type":"command","command":"'$HOME/.local/bin/herdr-bots' hook codex","timeout":2}]}]
  }
}
''',
        ".claude/settings.json": '''{
  "autoMemoryEnabled": false,
  "hooks": {
    "SessionStart": [{"hooks":[{"type":"command","command":"'$HOME/.local/bin/herdr-bots' hook claude","timeout":2}]}],
    "UserPromptSubmit": [{"hooks":[{"type":"command","command":"'$HOME/.local/bin/herdr-bots' hook claude","timeout":2}]}],
    "Stop": [{"hooks":[{"type":"command","command":"'$HOME/.local/bin/herdr-bots' hook claude","timeout":2}]}],
    "StopFailure": [{"matcher":"rate_limit","hooks":[{"type":"command","command":"'$HOME/.local/bin/herdr-bots' hook claude","timeout":2}]}],
    "SessionEnd": [{"hooks":[{"type":"command","command":"'$HOME/.local/bin/herdr-bots' hook claude","timeout":2}]}]
  }
}
''',
    }
    for name, text in hooks.items():
        (home / name).parent.mkdir(exist_ok=True)
        (home / name).write_text(text.replace("$HOME", str(b.home)))
    card = dict(id=old_id, bot=bot["id"], kind="error", body=old["reason"], at=old["endedAt"], run=old_id)
    (b.state / "inbox.jsonl").write_text(json.dumps(card) + "\n")
    doctor_start(b, bot)
    select(b, bot)
    assert wait(b, "error")["diagnosis"]["code"] == "trust" and not b.requests
    assert all((home / name).exists() for name in hooks)
    b.tag = "Start the introduction"
    scripted(b, [message("Legacy home is ready.")])
    assert b.bots("chat", *b.address[:2], "-trust")["conversation"] == b.address[-1]
    until(lambda: read(b.snapshot).get("status") == "done", 35)
    assert read(b.snapshot)["run"] != old_id and old in b.runs()
    assert len(b.requests) == 1 and all(not (home / name).exists() for name in hooks)
    until(lambda: not read(b.private / "state.json").get("groups"))
    for name, text in hooks.items():
        (home / name).write_text(text.replace("$HOME", str(b.home)))
    (home / "AGENTS.md").write_text("Owner instructions")
    preserved = {p: p.read_bytes() for p in home.rglob("*") if p.is_file() and str(p.relative_to(home)) not in hooks}
    report = b.bots("doctor", "-fix", *b.address[:2])
    assert {r["code"] for r in report["repairs"] if r["outcome"] == "fixed"} == {"generated_hooks", "stale_inbox"}, report
    assert all(not (home / name).exists() for name in hooks)
    assert all(p.read_bytes() == data for p, data in preserved.items())
    foreign = home / ".codex/hooks.json"
    content = hooks[".codex/hooks.json"].replace("$HOME", str(b.home))
    foreign.write_text(content + " ")
    linked = home / ".claude/settings.json"
    target = home / "owner.json"
    target.write_text(hooks[".claude/settings.json"].replace("$HOME", str(b.home)))
    linked.symlink_to("../owner.json")
    assert not b.bots("doctor", "-fix")["repairs"]
    assert foreign.read_text() == content + " " and linked.is_symlink() and target.exists()
    assert b.bots("inbox", *b.address[:2])[0]["read"] and len(b.requests) == 1
    assert b.bots("rm", *b.address[:2], "-yes")["ok"]
    doctor_restart(b)
    print("Legacy home blocked until consent, generated hooks removed")
    return hooks


def check_workers(b, send):
    project = b.home / "project"
    blocked = b.home / "blocked"
    blocked.mkdir()
    (blocked / ".git").mkdir()
    (blocked / ".codex").mkdir()
    (blocked / ".codex/config.toml").write_text('[shell_environment_policy]\ninclude_only=["HOME","PATH"]\n')
    with b.config.open("a") as config:
        for folder in (project, blocked):
            print(f'[projects."{folder}"]\ntrust_level="trusted"', file=config)
    (project / "spec").write_text("LAB-worker")
    start = f"herdr-bots work start -item 1 -agent codex -spec-file {project}/spec -cwd "
    report = f"""test "$HC_SESSION" = "{b.home.name}" && test -z "$HERDR_RUN_ID" &&
herdr-bots send -bot scout -item 1 -text-file report.md >submitted-codex"""

    def respond(body):
        data = json.dumps(body["input"])
        if "[herdr-bots job: work " in data:
            if not any(x["type"] == "function_call_output" for x in body["input"]):
                return [command(report)]
        elif body["input"][-1].get("role") == "user" and "LAB-assign" in str(body["input"][-1]):
            return [command(start + str(blocked) + " && " + start + str(project))]
        return [message("NO_REPLY")]

    b.script = respond
    wait(b, "idle", send("assign"))

    def assignment(folder):
        return next((r for r in b.runs() if r.get("cwd") == str(folder) and r["agent"]["agent"] == "codex"), {})

    until(lambda: assignment(blocked).get("status") == "error", 20)
    refused = assignment(blocked)
    assert not refused.get("worker") and "shell_environment_policy" in refused["reason"], refused
    until(lambda: any(i.get("run") == refused["id"] and refused["reason"] in i["preview"] for i in read(b.pub)["inbox"]["items"]))
    submitted = project / "submitted-codex"
    until(lambda: submitted.exists() and submitted.stat().st_size, 25)
    claude = next(r for r in b.runs() if r.get("cwd") == str(project) and r["agent"]["agent"] == "claude")
    (b.home / claude["worker"]).write_text("report\n")
    until(lambda: (project / "submitted").exists(), 15)
    for work, name in ((assignment(project), "submitted-codex"), (claude, "submitted")):
        key = (project / name).read_text().strip()
        assert key.startswith("r_"), work
        result = b.state / "runs" / (key + ".json")
        until(lambda: read(result).get("status") == "done", 35)
        assert read(result)["workID"] == work["id"] and read(result)["worker"] == work["worker"]
        events = b.bots("item show", *b.address[:2], "1")["events"]
        assert sum(e.get("run") == key and e.get("by") == "worker" for e in events) == 1
    print("Two workers reported once each, project filter blocked a third")


def check_policies(b, send):
    original = b.config.read_text()
    prefix = original.split("[shell_environment_policy]")[0] + "[shell_environment_policy]\n"
    for name, policy in (("missing", 'include_only=["HOME","PATH"]'), ("filter", 'filters.KEEP_PROBE="include"'),
                         ("none", 'inherit="none"'), ("path", 'set.PATH="/usr/bin:/bin"')):
        b.config.write_text(prefix + policy + "\n")
        before = len(b.requests)
        report = b.bots("doctor", *b.address[:2])
        finding = next(f for f in report["findings"] if f["code"] == "shell_environment_policy")
        run = send(name)
        v = wait(b, "error", run)
        assert "HERDR_*" in v["diagnosis"]["message"] and v["diagnosis"]["message"] in finding["message"]
        assert before == len(b.requests) and not any(e.get("run") == run and e["event"] == "accepted" for e in journal(b))
    b.config.write_text(prefix + 'inherit="core"\ninclude_only=["HOME","PATH","HERDR_*"]\n')
    scripted(b, [command("herdr-bots item list && touch permitted")], [message("OK")])
    assert wait(b, "idle", send("allowed"))["status"] == "done"
    assert (b.bot / "permitted").exists()
    b.config.write_text(original)
    print("Codex policy refusals matched doctor, allowed list passed")


def check(b):
    hooks = legacy(b)
    b.tag = "Start the introduction"
    scripted(b, [message("Hello, I’m Scout.")])
    bot = b.bots("new", "-trust", "-agent", "codex", "-tidy=false", "-name", "Scout", "scout")
    select(b, bot)
    until(lambda: read(b.snapshot).get("status") == "done", 35)
    actual = read(b.snapshot)["actualProfile"]
    assert actual["model"] == "gpt-6.3-astra" and actual["effort"] == "medium", actual
    assert not any(e["event"] == "warning" for e in journal(b))
    trust = read(b.bot / "bot.json")["trust"]
    assert trust["bot"] == bot["id"] and trust["home"] == str(b.bot) and trust["at"] and len(b.requests) == 2
    assert b.bots("doctor", "-agent", "codex")["status"] == "not_required"
    assert "not_required" in b.raw("herdr-bots", "doctor", *b.address[:2])
    b.tag = "LAB-"

    def send(key):
        args = [*b.address, "-message-id", key, "-via", "panel", "-text", "LAB-" + key]
        receipt = b.bots("send", *args)
        assert receipt["conversation"] == b.address[-1] and receipt["messageId"] == key
        assert b.bots("send", *args) == receipt
        return receipt["id"]

    scripted(b, [message("Running checks", "commentary"), tools(b)], [question()], [message("Blue selected")])
    v = wait(b, "question", send("tools"))
    target = [*b.address, "-run", v["run"], "-attempt", str(v["attempt"])]
    answer = [*target, "-question", v["questions"][0]["questionId"]]
    data = b.home / "answers"
    data.write_text(json.dumps({"color": ["blue"]}))
    assert b.bots("answer", *answer, "-answers-file", data)["ok"]
    b.raw("herdr-bots", "answer", *answer, "-answers", data.read_text(), code=4)
    assert wait(b, "idle", v["run"])["status"] == "done"
    assert "blue" in json.dumps(b.requests[-1]["input"])
    verify_tools(b, v)

    scripted(b, [question()])
    v = wait(b, "question", send("stop"))
    hook = b.bot / ".codex/hooks.json"
    hook.parent.mkdir(exist_ok=True)
    hook.write_text(hooks[".codex/hooks.json"].replace("$HOME", str(b.home)))
    before = {p: p.read_bytes() for p in b.bot.rglob("*") if p.is_file()}
    status = read(b.pub)
    status["daemon"]["api"] -= 1
    b.pub.write_text(json.dumps(status))
    report = b.bots("doctor", "-fix")
    assert not report["repairs"] and any("turn is in progress" in f["message"] for f in report["findings"]), report
    assert b.hc("get", b.daemon)["pid"] == b.pid
    assert before == {p: p.read_bytes() for p in b.bot.rglob("*") if p.is_file()}
    assert any(f["code"] == "generated_hooks" and not f["fixable"] for f in report["findings"])
    target = [*b.address, "-run", v["run"], "-attempt", str(v["attempt"])]
    assert b.bots("stop", *target)["ok"]
    assert wait(b, "idle", v["run"])["status"] == "canceled"
    verify_refused(b, v)
    b.raw("herdr-bots", "stop", *target, code=4)
    assert b.bots("chat", *b.address[:2])["conversation"] == b.address[-1]
    assert any(e["event"].get("text") == "Blue selected" for e in b.bots("chats show", *b.address)["events"])
    scripted(b, [message("Inbox result")])
    direct = b.bots("send", *b.address[:2], "-text", "LAB-inbox")
    assert wait(b, "idle", direct["id"])["status"] == "done"
    until(lambda: any(i.get("run") == direct["id"] for i in b.bots("inbox", *b.address[:2])))
    crash(b, lambda: send("restart"))
    assert len(b.requests) == 8 and not b.errors
    events = list(journal(b))
    for kind in ("message", "intent", "final"):
        runs = [e["run"] for e in events if e["event"] == kind]
        assert len(runs) == len(set(runs)) == 5, (kind, runs)
    assert sum(e["event"] == "question_answered" for e in events) == 1
    assert sum(e["event"] == "tool_finished" for e in events) >= 1
    assert sum(i.get("run") == direct["id"] for i in b.bots("inbox", *b.address[:2])) == 1
    check_policies(b, send)
    check_workers(b, send)
    assert not (b.home / "security.calls").exists()
    assert b.bots("rm", *b.address[:2], "-yes")["ok"]
    assert not any(p.exists() for p in (b.snapshot, b.bot, b.private))
    print("PASS", len(b.requests), "local requests, removed")


if __name__ == "__main__":
    with stand() as test:
        check(test)
