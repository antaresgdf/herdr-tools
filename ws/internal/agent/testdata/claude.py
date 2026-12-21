"""Claude Code 2.1.347 frames, reduced from the offline chat.py provider."""
import json
import os
from pathlib import Path
import sys

case = os.environ["CASE"]
args = sys.argv[1:]
stream = ["-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose"]
assert args[:6] == stream, args
inspect = "--safe-mode" in args
project = case == "permissions"
assert os.environ["CLAUDE_CODE_DISABLE_BACKGROUND_TASKS"] == "1"
assert os.environ.get("CLAUDE_CODE_DISABLE_AUTO_MEMORY") == (None if project else "1")


def flag(name):
    return args[args.index(name) + 1] if name in args else None


def send(**frame):
    print(json.dumps(frame), flush=True)


def receive():
    return json.loads(input())


def reply(subtype, **value):
    r = receive()
    assert r["type"] == "control_request" and r["request"]["subtype"] == subtype, r
    send(type="control_response", response=dict(subtype="success", request_id=r["request_id"], response=value))


model, effort = flag("--model") or "claude-lab-1", flag("--effort") or "high"
if model == "lab":
    model = "claude-lab-1"
if inspect:
    assert "--no-session-persistence" in args and "--strict-mcp-config" in args and "HERDR_RUN_ID" not in os.environ
    Path("inspected").write_text("yes")
else:
    assert os.environ.get("HERDR_RUN_ID") == (None if project else "run")
    assert os.environ.get("HERDR_BOT_BG") == ("chat" if project else None)
    assert flag("--permission-mode") == (None if project else "bypassPermissions")
    assert flag("--permission-prompt-tool") == "stdio" and "--include-partial-messages" in args
    # A resumed session would keep its old model without both flags.
    assert flag("--model") == "claude-lab-1" and flag("--effort") == "high"
    if case == "gone":
        sys.exit(1)
account = dict(tokenSource="none" if case == "login" else "claude.ai", apiProvider="firstParty")
send(type="system", subtype="ui_invalidate")
reply("initialize", claude_code_version="2.1.347", account=account, models=[
    dict(value="default", resolvedModel=model, displayName="Default"), dict(value="lab", resolvedModel=model, displayName="Lab 1")])
reply("get_settings", applied=dict(model=model, effort=effort, apiProvider="firstParty"))
if inspect:
    sys.stdin.read()
    sys.exit()

sid = flag("--session-id") or flag("--resume")
if case == "late":
    send(type="result", subtype="success", is_error=False, result="LATE", session_id=sid, user_message_uuids=["old"])
user = receive()
assert user["type"] == "user" and user["session_id"] == sid
assert [p["type"] for p in user["message"]["content"]] == (["text", "text", "image"] if case == "exchange" else ["text", "text"])
uid = user["uuid"]


def frame(kind, **fields):
    send(type=kind, session_id=sid, parent_tool_use_id=None, **fields)


def stream_text(mid, index, text):
    frame("stream_event", event=dict(type="message_start", message=dict(id=mid)))
    frame("stream_event", event=dict(type="content_block_start", index=index, content_block=dict(type="text")))
    for part in (text[:2], text[2:]):
        frame("stream_event", event=dict(type="content_block_delta", index=index, delta=dict(type="text_delta", text=part)))
    frame("assistant", message=dict(id=mid, content=[dict(type="text", text=text)]))


def use(uid, name, output, error=False, result=None, **given):
    frame("assistant", message=dict(id="m", content=[dict(type="tool_use", id=uid, name=name, input=given)]))
    frame("user", message=dict(role="user", content=[dict(type="tool_result", tool_use_id=uid, is_error=error, content=output)]),
          tool_use_result=result or "text")


def result(text="", subtype="success", error=False, ids=None, **fields):
    frame("result", subtype=subtype, is_error=error, result=text, user_message_uuids=ids or [uid], **fields)


def ask(rid, **request):
    send(type="control_request", request_id=rid, request=request)
    r = receive()
    assert r["type"] == "control_response" and r["response"]["request_id"] == rid, r
    return r["response"]


frame("command_lifecycle", command_uuid=uid, state="queued")
frame("command_lifecycle", command_uuid=uid, state="started")
if case in ("exchange", "late"):
    stream_text("m1", 0, "Checking")
    use("t1", "Bash", [dict(type="text", text="done")], command="make test")
    use("t2", "Edit", "ok", file_path="/a.go", result=dict(structuredPatch=[dict(lines=["-a", "+b"]), dict(lines=["+c"])]))
    use("t3", "Read", "denied", error=True, file_path="/b.go")
    # A subagent must not reach the chat.
    send(type="assistant", session_id=sid, parent_tool_use_id="t4", message=dict(id="c", content=[dict(type="text", text="CHILD")]))
    stream_text("m2", 1, "Answer")
    result("Answer")
if case == "question":
    questions = [dict(header="Color", question="Color?", multiSelect=True, options=[dict(label="blue", description="b"), dict(label="red", description="r")])]
    r = ask("r1", subtype="can_use_tool", tool_name="AskUserQuestion", input=dict(questions=questions))
    assert r["response"] == dict(behavior="allow", updatedInput=dict(questions=questions, answers={"Color?": "blue, red"})), r
    r = ask("r2", subtype="can_use_tool", tool_name="Bash", input=dict(command="rm x"))
    assert r["response"]["behavior"] == "deny", r
    schema = dict(properties=dict(n=dict(type="integer"), ok=dict(type="boolean")))
    r = ask("r3", subtype="elicitation", mcp_server_name="lab", message="Fill", requested_schema=schema)
    assert r["response"] == dict(action="accept", content=dict(n=3, ok=True)), r
    assert ask("r4", subtype="elicitation", mode="url", mcp_server_name="lab", message="Open it")["response"] == dict(action="cancel")
    assert ask("r5", subtype="hook_callback")["subtype"] == "error"
    result("NO_REPLY")
if case == "permissions":
    rule = dict(type="addRules", rules=[dict(toolName="Bash", ruleContent="npm test:*")], behavior="allow", destination="localSettings")
    edits = dict(type="setMode", mode="acceptEdits", destination="session")
    given = dict(command="npm test")
    r = ask("r1", subtype="can_use_tool", tool_name="Bash", input=given, permission_suggestions=[rule])
    assert r["response"] == dict(behavior="allow", updatedInput=given, updatedPermissions=[rule]), r
    given = dict(file_path="/a.go", old_string="a\nb\n", new_string="c")
    r = ask("r2", subtype="can_use_tool", tool_name="Edit", input=given, permission_suggestions=[edits])
    assert r["response"] == dict(behavior="allow", updatedInput=given, updatedPermissions=[edits]), r
    r = ask("r3", subtype="can_use_tool", tool_name="Edit", input=given, permission_suggestions=[edits, dict(type="future")])
    assert r["response"] == dict(behavior="allow", updatedInput=given), r
    result("Done")
if case.startswith("add"):
    use("t1", "Bash", "done", command="make test")
    more = receive()
    assert more["type"] == "user" and more["priority"] == "next" and more["message"]["content"] == [dict(type="text", text="more")], more
    new = more["uuid"]
    frame("command_lifecycle", command_uuid=new, state="queued")
    if case == "add_step":
        frame("command_lifecycle", command_uuid=new, state="started")
        stream_text("m1", 0, "Both")
        result("Both", ids=[uid, new])
    if case == "add_answer":
        # The message came during the final answer, so it gets a second one.
        stream_text("m1", 0, "First")
        result("First")
        frame("command_lifecycle", command_uuid=new, state="started")
        stream_text("m2", 0, "Second")
        result("Second", ids=[new])
    if case == "add_failed":
        frame("assistant", error="unknown", message=dict(id="e", content=[dict(type="text", text="Broken")]))
        result("Broken", error=True)
        # A CLI that goes on with the message must not get that far.
        import time
        time.sleep(3)
        Path("went on").touch()
    if case == "add_stop":
        r = receive()
        assert r["request"] == dict(subtype="cancel_async_message", message_uuid=new), r
        send(type="control_response", response=dict(subtype="success", request_id=r["request_id"], response=dict(cancelled=True)))
        r = receive()
        assert r["request"]["subtype"] == "interrupt", r
        result(subtype="error_during_execution", error=True)
if case == "stop":
    send(type="control_request", request_id="r1", request=dict(subtype="can_use_tool", tool_name="AskUserQuestion", input=dict(questions=[dict(question="?")])))
    r = receive()
    assert r["request"]["subtype"] == "interrupt", r
    send(type="control_cancel_request", request_id="r1")
    send(type="control_response", response=dict(subtype="success", request_id=r["request_id"], response={}))
    result(subtype="error_during_execution", error=True)
if case in ("limit", "undated", "refused"):
    if case == "limit":
        frame("rate_limit_event", rate_limit_info=dict(status="rejected", resetsAt=2000000000))
    code = "authentication_failed" if case == "refused" else "rate_limit"
    frame("assistant", error=code, message=dict(id="e", content=[dict(type="text", text="You have hit your limit")]))
    result("You have hit your limit", error=True)
sys.stdin.read()
sys.exit(case in ("stop", "limit", "undated", "refused"))
