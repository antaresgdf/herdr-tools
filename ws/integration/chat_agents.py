"""make check-chat. One conversation with real Codex and Claude Code, queue edits and files. No external provider."""
import base64
import json
import os
from pathlib import Path
import shlex
import signal

from bots import journal, read, until
from chat import Claude, Client, Codex, call, command, message, scripted
from chat_cli import select, stand, wait

PNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="


class Both(Client):
    """Each CLI finds its own provider route on one local server."""

    @staticmethod
    def configure(b, port):
        Claude.configure(b, port)
        Codex.configure(b, port)
        claude = b.bin / "claude"
        claude.unlink()
        claude.write_text("#!/bin/sh\nexec " + shlex.join([*b.guard, str(b.bin / Claude.exe)]) + ' "$@"\n')
        claude.chmod(0o700)

    @staticmethod
    def respond(http, b, body):
        (Codex if http.path == "/v1/responses" else Claude).respond(http, b, body)


def check(b):
    b.start()
    b.tag = "Start the introduction"
    scripted(b, [message("Hello, I am Scout.")])
    bot = b.bots("new", "-trust", "-agent", "codex", "-tidy=false", "-name", "Scout", "scout")
    select(b, bot)
    until(lambda: read(b.snapshot).get("status") == "done", 35)
    b.tag = "LAB-"

    def send(key, *flags, code=0):
        args = [*b.address, "-message-id", key, "-via", "panel", "-text", "LAB-" + key, *flags]
        return b.bots("send", *args)["id"]

    def done(run):
        v = wait(b, "idle error", run)
        assert v["status"] == "done", (v, b.errors)
        return v

    def sent(i=-1):
        body = b.requests[i]
        return json.dumps(body.get("input", body.get("messages")))

    def event(kind):
        return [e for e in journal(b) if e["event"] == kind]

    # Files travel by path, pictures also inside the message.
    note, picture = b.home / "note.md", b.home / "dot.png"
    note.write_text("Plan")
    picture.write_bytes(base64.b64decode(PNG))
    scripted(b, [message("Read both")])
    files = ["-file", str(note), "-file", str(picture)]
    run = send("files", *files)
    assert send("files", *files) == run
    done(run)
    stored = b.state / "runs" / run / "input"
    assert (stored / "1/note.md").read_text() == "Plan" and str(stored / "2/dot.png") in sent()
    assert "input_image" in sent()
    assert event("message")[-1]["files"] == ["1/note.md", "2/dot.png"]

    # The queue can change until the agent takes a message.
    def hold(body):
        b.waiting.set()
        assert b.release.wait(20)
        return [message("First done")]
    b.script = hold
    first = send("first")
    assert b.waiting.wait(20)
    second, third = send("second"), send("third")
    queue = until(lambda: len(read(b.snapshot)["queue"]) == 2 and read(b.snapshot)["queue"])
    assert [q["text"] for q in queue] == ["LAB-second", "LAB-third"] and all(q["editable"] for q in queue)
    assert b.bots("queue edit", *b.address, "-message-id", "second", "-text", "LAB-edited")["ok"]
    assert b.bots("queue rm", *b.address, "-message-id", "third")["ok"]
    b.raw("herdr-bots", "queue", "rm", *b.address, "-message-id", "third", code=4)
    b.raw("herdr-bots", "queue", "edit", *b.address, "-message-id", "first", "-text", "late", code=4)
    until(lambda: [q["text"] for q in read(b.snapshot)["queue"]] == ["LAB-edited"])
    b.script = lambda body: [message("Edited done")]
    b.release.set()
    done(second)
    assert "LAB-edited" in sent() and "LAB-second" not in sent() and "LAB-third" not in sent()
    assert [e["text"] for e in event("message")][-2:] == ["LAB-first", "LAB-edited"]
    print("Files and queue passed")

    # The next message moves the conversation to Claude Code.
    ask = dict(header="Color", question="Color?", multiSelect=True, options=[dict(label=x, description=x) for x in ("blue", "red")])
    (b.bot / "notes.txt").write_text("one\ntwo\n")
    scripted(b, [message("Running checks"), command('test "$HERDR_BOT_ID" = "%s" && herdr-bots item list && echo checked' % bot["id"])],
             [call("Read", file_path=str(b.bot / "notes.txt"))],
             [call("Edit", file_path=str(b.bot / "notes.txt"), old_string="two", new_string="three")],
             [call("AskUserQuestion", questions=[ask])], [message("**Blue** and red")])
    before = len(b.requests)
    v = wait(b, "question error", send("switch", "-agent", "claude", "-model", "claude-sonnet-4-6", "-effort", "medium"))
    assert v["state"] == "question", (v, b.errors)
    first = sent(before)
    assert "claude-sonnet-4-6" == b.requests[before]["model"]
    for text in ("LAB-files", "Read both", "note.md", "LAB-edited", "Edited done", "Codex answered"):
        assert text in first, text
    assert first.count("LAB-switch") == 1 and "LAB-third" not in first
    field = v["questions"][0]["fields"][0]
    assert field["question"] == "Color?" and field["multiSelect"] and field["free"]
    answer = [*b.address, "-run", v["run"], "-attempt", str(v["attempt"]), "-question", v["questions"][0]["questionId"]]
    assert b.bots("answer", *answer, "-answers", json.dumps({field["id"]: ["blue", "red"]}))["ok"]
    v = done(v["run"])
    assert "blue, red" in sent() and v["actualProfile"] == dict(agent="claude", model="claude-sonnet-4-6", effort="medium"), v["actualProfile"]
    assert read(b.bot / "bot.json")["agent"] == dict(agent="claude", model="claude-sonnet-4-6", effort="medium")
    start, accepted = event("segment_started")[-1], event("accepted")[-1]
    assert start["agent"] == "claude" and accepted["handoff"] == dict(**{"from": "codex"}, messages=7), accepted
    tools = {e["name"]: e for e in event("tool_finished")[-3:]}
    assert "checked" in tools["commandExecution"]["output"] and tools["Read"]["input"].endswith("notes.txt")
    assert "-two" in tools["fileChange"]["output"] and "+three" in tools["fileChange"]["output"], tools
    final = event("final")[-1]
    assert final["text"] == "**Blue** and red" and any(e["itemId"] == final["itemId"] for e in event("text"))
    assert not event("warning"), event("warning")

    # Claude Code resumes its own session without a second excerpt.
    scripted(b, [message("Second")])
    done(send("again", "-file", str(picture)))
    assert "Earlier" not in sent() and sent().count("Start of the earlier conversation") == 1 and "**Blue**" in sent() and "image/png" in sent()
    assert b.requests[-1]["model"] == "claude-sonnet-4-6" and len(event("segment_started")) == 2

    scripted(b, [call("AskUserQuestion", questions=[ask])])
    v = wait(b, "question error", send("stop"))
    assert b.bots("stop", *b.address, "-run", v["run"], "-attempt", str(v["attempt"]))["ok"]
    assert wait(b, "idle error", v["run"])["status"] == "canceled"

    # A crash mid-turn never repeats the request.
    b.waiting.clear()
    b.release.clear()
    b.script = hold
    run = send("crash")
    assert b.waiting.wait(20)
    until(lambda: any(e["run"] == run for e in event("accepted")))
    count = len(b.requests)
    os.kill(b.pid, signal.SIGKILL)
    until(lambda: b.hc("get", b.daemon)["state"] == "finished")
    b.release.set()
    b.start()
    end = until(lambda: read(b.snapshot).get("run") == run and read(b.snapshot).get("status") in ("done", "error", "canceled") and read(b.snapshot), 35)
    print("After crash", end["status"], end.get("reason"))
    assert len(b.requests) == count
    scripted(b, [message("Recovered")])
    v = wait(b, "idle error", send("after"))

    # A lost session is continued only on request.
    for path in (Path(b.env["CLAUDE_CONFIG_DIR"]) / "projects").glob("*/*.jsonl"):
        path.unlink()
    count = len(b.requests)
    v = wait(b, "error", send("lost"))
    assert v["reason"] == "session_lost" and len(b.requests) == count, v
    scripted(b, [message("Fresh start")])
    done(send("fresh", "-fresh"))
    assert "**Blue** and red" in sent() and "LAB-lost" not in sent() and event("segment_started")[-1]["reason"] == "fresh"

    # Back to Codex: its old session does not know Claude's answers.
    scripted(b, [message("Codex again")])
    done(send("back", "-agent", "codex"))
    assert "Fresh start" in sent() and "Claude Code answered" in sent() and "input" in b.requests[-1]
    assert read(b.bot / "bot.json")["agent"] == dict(agent="codex")
    assert not b.errors, b.errors
    assert not event("warning"), event("warning")
    assert b.bots("rm", *b.address[:2], "-yes")["ok"]
    print("PASS both agents", len(b.requests), "local requests")


if __name__ == "__main__":
    with stand(Both) as test:
        check(test)
