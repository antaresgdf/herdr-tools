"""Replay reduced 0.177.4 frames from the offline chat.py provider.
The handshake, history, faults and permutations outside exchange/errors.jsonl are synthetic.
"""
import json
import os
from pathlib import Path
import subprocess
import sys
import time

case = os.environ["CASE"]
feature = "default_mode_request_user_input"
chat = ("HERDR_BOT_ID", "HERDR_CONVERSATION_ID", "HERDR_RUN_ID", "HERDR_ATTEMPT")
worker = ("HERDR_BOT_WORKER", "HERDR_BOT_WORK_ID")
project = case.startswith("approve")
keys = worker if case.startswith("worker") else ("HERDR_BOT_BG",) if project else () if case == "history" else chat
assert not any(k in os.environ for k in (*chat, *worker, "HC_TERMINAL_ID", "HERDR_BOT_BG") if k not in keys)
flags = [arg for k in sorted(keys) for arg in ("-c", f"shell_environment_policy.set.{k}={json.dumps(os.environ[k])}")]
memories = [] if project else ["--disable", "memories", "-c", "memories.generate_memories=false"]
assert sys.argv[1:] == [*memories, "-c", f"features.{feature}=true", "-c", "suppress_unstable_features_warning=true",
                        *flags, "app-server", "--listen", "stdio://"]


def frames(name):
    return [json.loads(row) for row in Path(__file__).with_name(name + ".jsonl").read_text().splitlines()]


def send(frame):
    print(json.dumps(frame), flush=True)


def receive(method):
    msg = json.loads(input())
    assert msg["method"] == method
    return msg


def reply(method, **value):
    request = receive(method)
    send(dict(id=request["id"], result=value))
    return request["params"]


assert reply("initialize", userAgent="test/0.177.4 (lab)")["capabilities"]["experimentalApi"]
receive("initialized")
if case == "probe":
    send(dict(method="configWarning", params=dict(summary="project settings disabled")))
reply("account/read", account=None, requiresOpenaiAuth=case == "login")
cfg = dict(model_provider="lab", features={feature: True}, model="model", model_reasoning_effort="high")
if case in ("manual_actual", "manual_null"):
    del cfg["model_reasoning_effort"]
if case == "login":
    cfg["model_provider"] = None
if case == "key":
    cfg["model_providers"] = dict(lab=dict(env_key="LAB_KEY"))
cfg["shell_environment_policy"] = dict(inherit="core")
if keys == worker:
    cfg["shell_environment_policy"]["include_only"] = ["HERDR_*", "HOME", "PATH"]
granular = dict(granular=dict(rules=True))
if case == "approve_own":
    cfg.update(approval_policy=granular, sandbox_mode="read-only")
if case == "probe":
    assert [os.environ[k] for k in chat] == ["probe", "probe", "probe", "1"]
reply("config/read", config=cfg)
if keys == worker:
    req = receive("command/exec")
    if case == "worker_rpc":
        send(dict(id=req["id"], error=dict(code=-32603, message="sandbox unavailable")))
        sys.exit()
    env = dict(os.environ)
    home = Path.home()
    if case == "worker_alias":
        alias = home / "alias"
        alias.symlink_to(home)
        env["HOME"] = str(alias)
        env["PATH"] = env["PATH"].replace(str(home), str(alias))
    if case == "worker_other_cli":
        other = home / "herdr-bots"
        other.write_text("#!/bin/sh\nexit 1\n")
        other.chmod(0o700)
    if case == "worker_other_home":
        env["HOME"] = str(home.parent)
    if case == "worker_wrong":
        env["HERDR_BOT_WORK_ID"] = "other"
    result = subprocess.run(req["params"]["command"], cwd=req["params"]["cwd"], env=env, capture_output=True)
    assert not result.stdout and not result.stderr
    send(dict(id=req["id"], result=dict(exitCode=result.returncode)))
    assert not sys.stdin.read()
    sys.exit()
if case in ("login", "key"):
    sys.exit()
if case == "feature_error":
    req = receive("experimentalFeature/list")
    send(dict(id=req["id"], error=dict(code=-32601, message="unknown method")))
else:
    reply("experimentalFeature/list", data=[] if case == "feature" else [dict(name=feature, enabled=True)])
reply("model/list", data=[], nextCursor="next")
model = dict(model="model", displayName="Lab Model", inputModalities=["text"], defaultReasoningEffort="low",
             supportedReasoningEfforts=[dict(reasoningEffort="high")])
assert reply("model/list", data=[model])["cursor"] == "next"
if case == "bad_effort":
    sys.exit()
reply("hooks/list", data=[dict(hooks=[dict(eventName="sessionStart",trustStatus="untrusted")])])
if case in ("probe", "unknown"):
    if sys.stdin.read():
        Path("opened").touch()
    sys.exit()
messages = {
    "several": ["final_answer", "final_answer", "commentary", None],
    "unphased": [None, None],
    "comments": ["commentary", "commentary"],
    "mixed": [None, "commentary", None],
}


def message_at(index):
    phase = messages[case][index]
    item = dict(type="agentMessage", id=str(index), text="answer " + str(index))
    if phase:
        item["phase"] = phase
    return item


resume = case in messages or case in ("resume", "history", "mismatch", "wrong_item", "lost", "effort")
req = receive("thread/resume" if resume else "thread/start")
p = req["params"]
expected_model = "manual" if case.startswith("manual") else "model"
expected_effort = "low" if case == "manual_profile" else cfg.get("model_reasoning_effort")
assert p["model"] == expected_model
assert p.get("config", {}).get("model_reasoning_effort") == expected_effort
actual_effort = "medium" if case == "manual_actual" else expected_effort
access = (p.get("sandbox"), p.get("approvalPolicy"))
assert access == {"approve": ("workspace-write", "on-request"), "approve_own": (None, None)}.get(case, ("danger-full-access", "never")), access
if resume:
    assert p["threadId"] == "thread" and p["excludeTurns"]
else:
    assert not p["ephemeral"]
opened = dict(thread=dict(id="thread", path="/lab/rollout"), cwd=p["cwd"], modelProvider="lab",
              model="other" if case == "mismatch" else expected_model,
              reasoningEffort="low" if case == "effort" else actual_effort,
              sandbox=dict(type="dangerFullAccess"), approvalPolicy="never")
if project:
    opened.update(sandbox=dict(type="workspaceWrite"), approvalPolicy=granular)
send(dict(id=req["id"], result=opened))
if case in ("mismatch", "effort"):
    sys.exit()
assert reply("hooks/list", data=[])["threadId"] == "thread"
while resume:
    query = json.loads(input())
    if query["method"] == "turn/start":
        break
    args = query["params"]
    cursor = args.get("cursor")
    if case in messages:
        if query["method"] == "thread/turns/list":
            page = dict(data=[dict(id="new", status="completed")])
        else:
            index = int(cursor or 0)
            page = dict(data=[dict(turnId="new", item=message_at(index))])
            if index + 1 < len(messages[case]):
                page["nextCursor"] = str(index + 1)
    elif query["method"] == "thread/turns/list":
        page = dict(data=[dict(id="old" if cursor else "new", status="completed" if cursor else "interrupted")],
                    nextCursor=None if cursor else "older")
    else:
        assert query["method"] == "thread/items/list"
        item = dict(type="agentMessage", id="a", phase="final_answer" if cursor else "commentary", text="same")
        page = dict(data=[dict(turnId="foreign" if case == "wrong_item" else args["turnId"], item=item)],
                    nextCursor=None if cursor else "more")
        if not cursor:
            page["data"].insert(0, dict(turnId=page["data"][0]["turnId"], item=dict(type="userMessage", id="u", clientId="id", content=[])))
    send(dict(id=query["id"], result=page))
if not resume:
    query = receive("turn/start")
assert project or [os.environ[k] for k in ("HERDR_BOT_ID","HERDR_CONVERSATION_ID","HERDR_RUN_ID","HERDR_ATTEMPT")] == ["bot","chat","run","2"]
expected = dict(threadId="thread", model=expected_model,
                input=[dict(type="text", text="context"), dict(type="text", text="message")])
if actual_effort:
    expected["effort"] = actual_effort
assert query["params"] == expected
if case == "reject":
    send(dict(id=query["id"], error=dict(code=-32600, message="refused")))
    sys.exit()
rows = frames("exchange")
ack = rows.pop(0)
ack["id"] = query["id"]
question, resolved = rows[5:7]
final, done = rows[-3:-1]
if case == "exchange":
    rows[-1]["id"] = receive("command/exec")["id"]
if case == "early_question":
    question["id"] = resolved["params"]["requestId"] = "0"
    send(question)
    assert json.loads(input()) == dict(id="0",result=dict(answers=dict(color=dict(answers=["custom"]))))
    send(resolved)
if case != "early":
    send(ack)
if case == "exchange":
    for row in rows:
        send(row)
        if row is question:
            assert json.loads(input()) == dict(id=0,result=dict(answers=dict(color=dict(answers=["custom"]))))
    sys.exit()
if case == "manual_refused":
    refused = frames("errors")[0]
    error = refused["params"]["turn"]["error"]
    error["codexErrorInfo"]["httpConnectionFailed"]["httpStatusCode"] = 404
    error["message"] = "Model not found"
    send(refused)
    sys.exit()
if case == "disconnect":
    sys.exit()
if case in ("limit","undated","401"):
    send(frames("errors")[int(case!="401")])
    sys.exit()
if case == "unknown_rpc":
    send(dict(method="future/approve", id=0, params={}))
    response=json.loads(input())
    assert response["id"] == 0 and "error" in response and "result" not in response
    sys.exit()
if case == "other_turn":
    rows[0]["params"]["turn"]["id"]="foreign"
send(rows[0])


def approve(rid, method, **fields):
    send(dict(id=rid, method=method, params=dict(threadId="thread", turnId="turn", itemId="edit", **fields)))
    r = json.loads(input())
    assert r["id"] == rid, r
    send(dict(method="serverRequest/resolved", params=dict(threadId="thread", requestId=rid)))
    return r["result"]


if project:
    amendment = ["npm", "test"]
    network = dict(host="lab.test", protocol="https")
    run = "item/commandExecution/requestApproval"
    assert approve(1, run, command="npm test", cwd="/other", reason="It needs the network.", proposedExecpolicyAmendment=amendment) == \
        dict(decision=dict(acceptWithExecpolicyAmendment=dict(execpolicy_amendment=amendment)))
    assert approve(2, run, command="curl", networkApprovalContext=network, proposedExecpolicyAmendment=amendment,
                   availableDecisions=["accept", "decline"]) == dict(decision="accept")
    send(dict(method="item/started", params=dict(threadId="thread", turnId="turn", item=dict(type="fileChange", id="edit", status="inProgress", changes=[dict(path="/a.go", diff="+b")]))))
    assert approve(3, "item/fileChange/requestApproval") == dict(decision="acceptForSession")
    wanted = dict(network=dict(enabled=True))
    assert approve(4, "item/permissions/requestApproval", permissions=wanted) == dict(permissions=wanted, scope="turn")
    assert approve(5, "item/permissions/requestApproval", permissions=wanted) == dict(permissions={}, scope="turn")
    form = dict(type="object", properties={})
    assert approve(6, "mcpServer/elicitation/request", serverName="lab", message="Delete it?", requestedSchema=form)["action"] == "accept"
    form["properties"]["name"] = dict(type="string")
    assert approve(7, "mcpServer/elicitation/request", serverName="lab", message="Who?", requestedSchema=form)["action"] == "decline"
if case.startswith("add"):
    steer = receive("turn/steer")
    assert steer["params"] == dict(threadId="thread", expectedTurnId="turn", clientUserMessageId="id", input=[dict(type="text", text="more")])
    if case == "add_refused":
        send(dict(id=steer["id"], error=dict(code=-32600, message="no active turn to steer")))
    else:
        send(dict(id=steer["id"], result=dict(turnId="turn")))
    if case == "add":
        for method in ("item/started", "item/completed"):
            send(dict(method=method, params=dict(threadId="thread", turnId="turn", item=dict(type="userMessage", id="u", clientId="id", content=[]))))
if case in ("stop","race","hang"):
    send(question)
    stop=receive("turn/interrupt")
    assert stop["params"] == dict(threadId="thread",turnId="turn")
    send(dict(id=stop["id"], result={}))
    send(resolved)
    if case == "hang":
        time.sleep(30)
    if case == "stop":
        done["params"]["turn"]["status"]="interrupted"
if case == "slow":
    for _ in range(3000):
        send(rows[2])
    Path("drained").touch()
    time.sleep(30)
if case == "compaction":
    for method in ("thread/compacted","item/commandExecution/outputDelta","item/reasoning/textDelta"):
        send(dict(method=method,params=dict(threadId="thread",turnId="turn",itemId="cmd",delta="part")))
if case in ("silent","space"):
    final["params"]["item"]["text"]="NO_REPLY" if case=="silent" else "NO_REPLY "
if case in messages:
    for index in range(len(messages[case])):
        final["params"]["item"] = message_at(index)
        send(final)
elif case != "empty":
    send(final)
final["params"]["item"]["text"]="foreign"
final["params"]["threadId"]="child"
send(final)
send(done)
if case=="early":
    send(ack)
if case=="held" and os.fork()==0:
    time.sleep(30)
if case=="stall":
    time.sleep(30)
