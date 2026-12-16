"""Offline protocol lab on macOS. Redirect stderr for the anonymized JSONL trace."""
import argparse
import base64
from contextlib import ExitStack, contextmanager
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
from queue import Queue
import select
import shutil
import signal
import socket
import subprocess as sp
import sys
import tempfile
from threading import Event, Thread
from time import monotonic, sleep, time
from uuid import uuid4

sys.dont_write_bytecode = True
from bots import Lab, WS, until


def record(event, **data):
    if not sys.stderr.isatty():
        print(json.dumps(dict(case=case, event=event, **data)), file=sys.stderr, flush=True)


def outcome(**data):
    record("outcome", **data)
    print(case, json.dumps(data), flush=True)


def isolate(b, port):
    home = b.home
    for key in ("HOME", "HERDR_APP_HOME", "CODEX_HOME", "CLAUDE_CONFIG_DIR", "TMPDIR",
                *(k for k in b.env if k.startswith("XDG_"))):
        path = Path(b.env[key]).resolve()
        if not path.is_relative_to(home) or path in (Path.home(), Path(os.getenv(key, "/"))):
            raise RuntimeError(f"unsafe {key}")
    if (home.parent != Path("/tmp").resolve() or b.env["HC_SESSION"] != home.name
            or not home.samefile(b.env["HOME"])):
        raise RuntimeError("unsafe core")
    security = b.bin / "security"
    security.write_text("#!/bin/sh\necho blocked >> \"$HOME/security.calls\"\nexit 1\n")
    security.chmod(0o700)
    profile = f"""(version 1)
(allow default)
(deny process-exec (literal "/usr/bin/security"))
(deny network*)
(allow network-outbound (remote tcp "localhost:{port}"))
(allow network* (subpath "{home}"))
(deny mach-lookup (global-name "com.apple.securityd") (global-name "com.apple.trustd")
                  (global-name "com.apple.SecurityServer"))
(deny file-read* (literal "/usr/bin/security") (subpath "/Users") (subpath "/Volumes") (subpath "/private/tmp")
                 (subpath "/private/var/folders") (subpath "/Library/Keychains"))
(allow file-read-metadata (literal "/private/tmp"))
(allow file-read* (subpath "{home}"))
(deny file-write*)
(allow file-write* (subpath "{home}") (subpath "/dev"))"""
    b.guard = ["/usr/bin/sandbox-exec", "-p", profile]
    with socket.socket() as other, tempfile.NamedTemporaryFile(dir="/tmp") as canary:
        other.bind(("127.0.0.1", 0))
        other.listen()
        probe = """
import os, shutil, socket, sys
assert os.getcwd() == os.environ['HOME'] == sys.argv[1]
assert os.environ['CODEX_HOME'] == sys.argv[1] + '/.codex-test'
assert os.environ['CLAUDE_CONFIG_DIR'] == sys.argv[1] + '/.claude-test'
assert shutil.which('security') == sys.argv[1] + '/.local/bin/security'
try: open('/usr/bin/security', 'rb')
except PermissionError: pass
else: raise RuntimeError('system security readable')
with socket.create_connection(('127.0.0.1', int(sys.argv[2])), 2): pass
try: socket.create_connection(('127.0.0.1', int(sys.argv[3])), 2)
except PermissionError: pass
else: raise RuntimeError('network open')
try: open(sys.argv[4], 'rb')
except PermissionError: pass
else: raise RuntimeError('foreign file readable')
"""
        b.raw(*b.guard, sys.executable, "-IS", "-c", probe, home, str(port),
              str(other.getsockname()[1]), Path(canary.name).resolve())
    record("isolation", local=True, otherPort="denied", foreignFile="denied", privateHome=True,
           privateClaudeConfig=True, security="stub", systemSecurity="denied")


@contextmanager
def lab(client, name):
    global case
    if not __debug__:
        raise RuntimeError("isolation checks require Python assertions")
    case = name
    with tempfile.TemporaryDirectory(prefix="ct", dir="/tmp") as scratch:
        b = Lab(Path(scratch).resolve())
        b.client = client
        b.bot = b.home / "bot"
        b.bot.mkdir()
        b.env.update(TERM="xterm-256color", NO_PROXY="127.0.0.1", **{
            key: "http://127.0.0.1:1" for key in ("HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY")})
        (b.bin / "node").symlink_to(shutil.which("node"))
        # hc lives under the real user's home, which children cannot read.
        binary = (b.home / "hc").resolve()
        (b.home / "hc").unlink()
        shutil.copyfile(binary, b.home / "hc")
        (b.home / "hc").chmod(0o700)
        b.requests = []
        b.errors = []
        b.release = Event()
        b.waiting = Event()
        with ThreadingHTTPServer(("127.0.0.1", 0), Provider) as server:
            server.lab = b
            server.respond = client.respond
            isolate(b, server.server_port)
            client.configure(b, server.server_port)
            thread = Thread(target=server.serve_forever, args=(.05,))
            thread.start()
            try:
                yield b
            finally:
                b.release.set()
                server.shutdown()
                thread.join()
            if b.errors:
                raise b.errors[0]
            if client is Claude:
                calls = b.home / "security.calls"
                record("keychain stub", calls=len(calls.read_text().splitlines()) if calls.exists() else 0)
            record("requests", count=len(b.requests))
    if Path(scratch).exists():
        raise RuntimeError("temporary home left behind")
    record("home removed")


class Provider(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_POST(self):
        b = self.server.lab
        try:
            body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
            b.requests.append(body)
            record("provider", n=len(b.requests), path=self.path, model=body.get("model"),
                   effort=body.get("reasoning", body.get("output_config", {})).get("effort"))
            self.server.respond(self, b, body)
        except (BrokenPipeError, ConnectionResetError):
            record("provider disconnected")
        except Exception as e:
            b.errors.append(e)
            self.send_error(500)

    def stream(self):
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()

    def event(self, name, **fields):
        data = json.dumps(dict(type=name, **fields))
        self.wfile.write(f"event: {name}\ndata: {data}\n\n".encode())


@contextmanager
def process(b, *cmd):
    with (b.home / "stderr").open("w") as log:
        start = monotonic()
        proc = sp.Popen([*b.guard, *getattr(b, "launcher", ()), *cmd], env=b.env, cwd=b.bot,
                        text=True, start_new_session=True, stdin=sp.PIPE, stdout=sp.PIPE, stderr=log)
        proc.start = start
        proc.inbox = Queue()
        proc.stop_read = Event()

        def read():
            fd = proc.stdout.fileno()
            pending = b""
            while not proc.stop_read.is_set():
                if not select.select([fd], [], [], .05)[0]:
                    continue
                chunk = os.read(fd, 65536)
                if not chunk:
                    break
                *lines, pending = (pending + chunk).split(b"\n")
                for line in lines:
                    proc.inbox.put((round((monotonic() - proc.start) * 1000), json.loads(line)))
            proc.inbox.put(None)

        proc.reader = Thread(target=read, daemon=True)
        proc.reader.start()
        try:
            yield proc
        finally:
            proc.stdin.close()
            try:
                proc.wait(timeout=5)
            except sp.TimeoutExpired:
                record("exit timeout")
            if proc.returncode != -signal.SIGKILL:
                try:
                    os.killpg(proc.pid, signal.SIGKILL)
                except ProcessLookupError:
                    pass
            proc.wait(timeout=3)

            def gone():
                try:
                    os.killpg(proc.pid, 0)
                except ProcessLookupError:
                    return True
                except PermissionError:
                    return False

            until(gone, 3)
            proc.stop_read.set()
            proc.reader.join(1)
            assert not proc.reader.is_alive()
            proc.stdout.close()
            record("exit", code=proc.returncode, groupGone=True)


def message(text, phase="final_answer"):
    return dict(type="message", role="assistant", phase=phase,
                content=[dict(type="output_text", text=text, annotations=[])])


def call(name, **args):
    return dict(type="function_call", name=name, arguments=json.dumps(args))


def command(cmd, **args):
    return call("exec_command", cmd=cmd, **args)


class Client:
    def __init__(self, b):
        self.b = b
        self.events = []
        self.serial = 0
        self.answer = "blue"
        self.pending = None

    def ms(self):
        return round((monotonic() - self.proc.start) * 1000)

    def write(self, obj):
        self.proc.stdin.write(json.dumps(obj) + "\n")
        self.proc.stdin.flush()


class Claude(Client):
    exe = "claude-lab"
    agent = "claude"
    input_key = "messages"
    flags = ["--print", "--input-format", "stream-json", "--output-format", "stream-json",
             "--verbose", "--include-partial-messages", "--permission-prompt-tool", "stdio",
             "--permission-mode", "bypassPermissions", "--replay-user-messages"]

    @staticmethod
    def configure(b, port):
        source = Path(shutil.which("claude")).resolve()
        # An executable from claude.app is killed at start outside its bundle, so the whole bundle is copied.
        root = next((p for p in source.parents if p.name == "claude.app"), source)
        copy = b.home / ("claude" if root == source else root.name)
        sp.run(["/bin/cp", "-cR", root, copy], check=True)
        (b.bin / Claude.exe).symlink_to(copy / source.relative_to(root))
        b.env.update(ANTHROPIC_BASE_URL=f"http://127.0.0.1:{port}", ANTHROPIC_API_KEY="sk-ant-lab",
                     CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC="1", DISABLE_AUTOUPDATER="1",
                     CLAUDE_CODE_TMPDIR=str(b.home), CLAUDE_CODE_MAX_RETRIES="0")
        b.config = Path(b.env["CLAUDE_CONFIG_DIR"]) / ".claude.json"
        b.config.parent.mkdir()
        (b.config.parent / "settings.json").write_text(json.dumps(dict(model="claude-sonnet-4-6", effortLevel="medium")))

    @staticmethod
    def respond(http, b, body):
        assert http.path.split("?")[0] in ("/v1/messages", "/other/v1/messages")
        n = len(b.requests)
        data = json.dumps(body["messages"])
        tags = [tag for tag in (b.tag, "LAB-child") if tag in data]
        record("markers", tags=tags, stream=body.get("stream"))
        assert tags
        items = b.script(body)
        if items == "disconnect":
            http.close_connection = True
            return
        if isinstance(items, int):
            http.send_response(items)
            http.send_header("Content-Type", "application/json")
            for key, value in getattr(b, "headers", {}).items():
                http.send_header(key, str(value))
            http.end_headers()
            kind = "authentication_error" if items == 401 else "rate_limit_error"
            http.wfile.write(json.dumps(dict(type="error", error=dict(type=kind, message="lab refused"))).encode())
            return
        http.stream()
        http.event("message_start", message=dict(type="message", id=f"msg_{n}", role="assistant",
                   model=body["model"], content=[], stop_reason=None, stop_sequence=None,
                   usage=dict(input_tokens=42, output_tokens=1)))
        for i, item in enumerate(items):
            if item["type"] == "message":
                block = dict(type="text", text="")
                text = item["content"][0]["text"]
                parts = [dict(type="text_delta", text=t) for t in (text[:3], text[3:])]
            else:
                name = item["name"]
                args = json.loads(item["arguments"])
                if name == "exec_command":
                    name, args = "Bash", dict(command=args["cmd"])
                block = dict(type="tool_use", id=f"toolu_{n}_{i}", name=name, input={})
                parts = [dict(type="input_json_delta", partial_json=json.dumps(args))]
            http.event("content_block_start", index=i, content_block=block)
            for delta in parts:
                http.event("content_block_delta", index=i, delta=delta)
            http.event("content_block_stop", index=i)
        reason = "tool_use" if block["type"] == "tool_use" else "end_turn"
        http.event("message_delta", delta=dict(stop_reason=reason, stop_sequence=None), usage=dict(output_tokens=8))
        http.event("message_stop")

    @contextmanager
    def session(self, *flags):
        with ExitStack() as stack:
            self.stack = stack
            self.flags = [*self.flags, *flags]
            yield self

    def open(self, tid=None):
        if tid:
            self.flags.extend(["--resume", tid])
        else:
            tid = str(uuid4())
            self.flags.extend(["--session-id", tid])
        self.tid = tid
        self.proc = self.stack.enter_context(process(self.b, self.exe, *self.flags))
        init = self.rpc("initialize")
        self.ready = self.ms()
        applied = self.rpc("get_settings")["applied"]
        record("opened", thread=tid, ready=self.ready, mode=init["current_permission_mode"],
               version=init["claude_code_version"], models=len(init["models"]),
               model=applied.get("model"), effort=applied.get("effort"), provider=applied.get("apiProvider"))

    def send(self, subtype):
        self.serial += 1
        uid = str(self.serial)
        record("send", method=subtype, id=uid)
        self.write(dict(type="control_request", request_id=uid, request=dict(subtype=subtype)))
        return uid

    def rpc(self, subtype):
        uid = self.send(subtype)
        while True:
            obj = self.receive("control_response")
            reply = obj["response"]
            if reply["request_id"] == uid:
                assert reply["subtype"] == "success", reply["subtype"]
                return reply["response"]

    def submit(self, tag, content=None):
        self.b.tag = "LAB-" + tag
        self.turn = str(uuid4())
        record("send", method="user", id=self.turn, thread=self.tid)
        self.write(dict(type="user", uuid=self.turn, session_id=self.tid, parent_tool_use_id=None,
                        message=dict(role="user", content=content or self.b.tag)))

    def start_turn(self, tag, content=None):
        self.submit(tag, content)
        queued = self.receive("command_lifecycle")
        while queued["command_uuid"] != self.turn:
            queued = self.receive("command_lifecycle")
        assert queued["state"] == "queued" and queued["session_id"] == self.tid
        record("accepted", turn=self.turn, thread=self.tid)

    def stop(self):
        self.stopped = True
        self.send("interrupt")

    def question(self, obj):
        req = obj["request"]
        self.pending = obj["request_id"]
        if self.answer == "blue":
            self.rpc("get_settings")
        if self.answer == "interrupt":
            self.stop()
        elif req["subtype"] == "elicitation":
            self.click(dict(action="accept", content=dict(color="green")))
        elif self.answer == "decline":
            self.click(dict(behavior="deny", message="lab denied"))
        else:
            args = req["input"].copy()
            if req["tool_name"] == "AskUserQuestion":
                args["answers"] = {"Color?": self.answer}
            self.click(dict(behavior="allow", updatedInput=args))

    def click(self, result):
        if self.pending is None or getattr(self, "stopped", False):
            record("late click rejected")
            return False
        record("answer", id=self.pending, behavior=result.get("behavior", result.get("action")))
        self.write(dict(type="control_response", response=dict(subtype="success", request_id=self.pending,
                                                               response=result)))
        self.pending = None
        return True

    def receive(self, target):
        while True:
            row = self.proc.inbox.get(timeout=20)
            if row is None:
                raise EOFError("Claude exited")
            ms, obj = row
            kind = obj["type"]
            data = {k: obj[k] for k in ("uuid", "session_id", "parent_tool_use_id", "subtype", "state",
                    "command_uuid", "user_message_uuids", "isReplay", "is_error", "stop_reason", "error",
                    "request_id", "rate_limit_info", "status", "model", "task_id", "tool_use_id") if k in obj}
            if kind == "stream_event":
                e = obj["event"]
                data.update(stream=e["type"], index=e.get("index"), message=obj.get("api_message_id"))
                if e.get("delta", {}).get("type") == "text_delta":
                    data["delta"] = e["delta"]["text"]
                    if not hasattr(self, "delta"):
                        self.delta = ms
            if kind in ("assistant", "user"):
                msg = obj["message"]
                data["message"] = msg.get("id")
                data["blocks"] = [{k: v for k, v in part.items() if k in ("type", "id", "name", "tool_use_id", "is_error")}
                                  for part in msg["content"] if isinstance(part, dict)]
                data["usage"] = msg.get("usage")
            if kind == "control_request":
                req = obj["request"]
                data.update(subtype=req["subtype"], tool=req.get("tool_name"), tool_use_id=req.get("tool_use_id"))
            if kind == "control_response":
                data.update(request_id=obj["response"]["request_id"], subtype=obj["response"]["subtype"])
            if kind == "result":
                data.update(usage={k: v for k, v in obj["usage"].items() if k.endswith("_tokens")},
                            windows={k: v.get("contextWindow") for k, v in obj["modelUsage"].items()})
                if obj.get("result") in ("FIRST", "SECOND", "MAIN", "NO_REPLY", "FINAL"):
                    data["text"] = obj["result"]
            record(kind, ms=ms, **data)
            self.events.append(obj)
            if kind == "control_request":
                self.question(obj)
            if kind == "control_cancel_request" and self.pending == obj["request_id"]:
                self.pending = None
            if kind == target:
                return obj

    def linked(self, result):
        return result["session_id"] == self.tid and self.turn in result.get("user_message_uuids", [])

    def finish(self):
        result = self.receive("result")
        while not self.linked(result):
            record("unlinked result", uuid=result["uuid"])
            result = self.receive("result")
        success = result["subtype"] == "success" and not result["is_error"]
        return dict(status="completed" if success else "failed", subtype=result["subtype"],
                    stop=result.get("stop_reason"), error=[e["error"] for e in self.events if e.get("error")])

    def finals(self):
        return [e.get("result") for e in self.events if e["type"] == "result" and self.linked(e)
                and e["subtype"] == "success" and not e["is_error"]]

    @classmethod
    def stop_question(cls, b):
        scripted(b, [cls.ask()])
        return {}

    def before(self):
        self.submit("before")

    def wait_text(self):
        self.receive("assistant")

    def recover(self, tid):
        self.tid = tid
        rows, items = self.history()
        try:
            self.open(tid)
        except EOFError:
            assert self.proc.wait(timeout=2) == 1 and not any(r["type"] == "user" for r in rows)
            record("resume failed", code=1)
        else:
            self.b.script = lambda body: [message("RESUMED")]
            self.start_turn("check")
            record("resume check", **self.finish(), finalCopies=json.dumps(self.b.requests[-1]["messages"]).count("FINAL"))
        return [r["type"] for r in rows if r["type"] in ("user", "assistant")], items

    def history(self):
        paths = list((self.b.config.parent / "projects").glob(f"*/{self.tid}.jsonl"))
        if not paths:
            record("history missing", thread=self.tid)
            return [], []
        path, = paths
        rows = [json.loads(line) for line in path.read_text().splitlines()]
        items = [block for row in rows for block in row.get("message", {}).get("content", []) if isinstance(block, dict)]
        record("history", thread=self.tid, rows=[[r["type"], r.get("uuid"), r.get("isApiErrorMessage"),
               r.get("error"), r.get("message", {}).get("stop_reason")] for r in rows if "message" in r],
               blocks=[[i["type"], i.get("tool_use_id", i.get("id"))] for i in items])
        return rows, items

    @staticmethod
    def trusted(b):
        config = json.loads(b.config.read_text()) if b.config.exists() else {}
        return config.get("projects", {}).get(str(b.bot), {}).get("hasTrustDialogAccepted", False)

    @staticmethod
    def mcp(b, script):
        server = dict(command=sys.executable, args=["-IS", str(script), str(b.home / "mcp")])
        (b.bot / ".mcp.json").write_text(json.dumps(dict(mcpServers=dict(lab=server))))

    @staticmethod
    def tui(b, tid):
        config = json.loads(b.config.read_text())
        config.update(hasCompletedOnboarding=True, bypassPermissionsModeAccepted=True,
                      customApiKeyResponses=dict(approved=[b.env["ANTHROPIC_API_KEY"]]))
        config.setdefault("projects", {}).setdefault(str(b.bot), {}).update(hasTrustDialogAccepted=True,
                                                                           enabledMcpjsonServers=["lab"])
        b.config.write_text(json.dumps(config))
        return [Claude.exe, "--resume", tid]

    @classmethod
    def inspect(cls):
        with lab(cls, "schema") as b:
            version = b.raw(*b.guard, cls.exe, "--version")
            help_text = b.raw(*b.guard, cls.exe, "--help")
            options = [x for x in cls.flags + ["--model", "--effort", "--resume", "--session-id"] if x.startswith("--")]
            assert all(x in help_text for x in options)
            record("help", present=options)
            with cls(b).session() as c:
                c.open()
            outcome(version=version, core=b.raw(*b.guard, "hc", "--version"))

    @classmethod
    def consent(cls):
        for trusted in (None, False, True):
            with lab(cls, "1.missing" if trusted is None else f"1.trusted={trusted}") as b:
                if trusted is None:
                    del b.env["ANTHROPIC_API_KEY"]
                else:
                    if trusted:
                        b.config.write_text(json.dumps(dict(projects={str(b.bot): dict(hasTrustDialogAccepted=True)})))
                    (b.bot / ".claude").mkdir()
                    hook = dict(type="command", command=f"touch {b.home}/hook")
                    settings = dict(hooks=dict(SessionStart=[dict(hooks=[hook])]))
                    (b.bot / ".claude/settings.json").write_text(json.dumps(settings))
                    mcp(b, project=True)
                before = snapshot(b, "before")
                record("consent refused", cliStarted=False)
                assert snapshot(b, "refused") == before
                record("consent given")
                b.script = lambda body: 401
                with cls(b).session() as c:
                    c.open()
                    snapshot(b, "diagnostic complete")
                    if trusted is not None:
                        until((b.home / "mcp").exists, 5)
                        snapshot(b, "before input")
                    c.start_turn("unauthorized")
                    result = c.finish()
                outcome(**result, **snapshot(b, "after"))

    @classmethod
    def mixed(cls):
        with lab(cls, "3.interleaved") as b:
            def respond(body):
                data = json.dumps(body["messages"])
                if "LAB-child" in data and "LAB-main" not in data:
                    if "tool_result" not in data:
                        return [message("CHILD"), command("echo child")]
                    return [message("OTHER")]
                assert "LAB-main" in data
                if "toolu_1_1" not in data:
                    return [message("PROGRESS"), command("echo effect >> mark; echo done")]
                if "LAB-child" not in data:
                    return [call("Agent", description="color", prompt="LAB-child",
                                 subagent_type="general-purpose", run_in_background=False)]
                return [message("MAIN")]

            b.script = respond
            with cls(b).session() as c:
                c.open()
                c.start_turn("main")
                result = c.finish()
                child = [e["parent_tool_use_id"] for e in c.events if e["type"] == "assistant" and e.get("parent_tool_use_id")]
                assert "toolu_2_0" in child and c.finals() == ["MAIN"] and (b.bot / "mark").read_text().splitlines() == ["effect"]
                outcome(**result, final=c.finals(), child=sorted(set(child)), effects=["effect"], requests=len(b.requests))

    @staticmethod
    def ask():
        q = dict(header="Color", question="Color?", multiSelect=False,
                 options=[dict(label=x, description=x) for x in ("blue", "red")])
        return call("AskUserQuestion", questions=[q])

    @classmethod
    def tools(cls):
        for mode in ("blue", "custom", "decline", "allow", "mcp"):
            with lab(cls, "3." + mode) as b:
                action = cls.ask()
                if mode == "mcp":
                    mcp(b)
                    action = call("mcp__lab__ask")
                if mode in ("allow", "decline"):
                    action = command("touch permitted")
                scripted(b, [message("DRAFT"), action], [message("NO_REPLY")])
                with cls(b).session() as c:
                    if mode in ("allow", "decline"):
                        c.flags[c.flags.index("bypassPermissions")] = "default"
                    c.open()
                    c.answer = mode
                    c.start_turn(mode)
                    result = c.finish()
                    methods = [e["request"]["subtype"] for e in c.events if e["type"] == "control_request"]
                    assert not c.click({})
                    outputs = [x for x in b.requests[-1]["messages"][-1]["content"] if x["type"] == "tool_result"]
                    returned = ("green" if mode == "mcp" else mode) in str(outputs)
                    assert methods and c.finals() == ["NO_REPLY"]
                    if mode in ("blue", "custom", "mcp"):
                        assert returned
                    outcome(**result, questions=methods, answerReturned=returned,
                            rejected=any(x.get("is_error") for x in outputs), silent=c.finals() == ["NO_REPLY"],
                            effect=(b.bot / "permitted").exists(), requests=len(b.requests))

    @classmethod
    def context(cls):
        with lab(cls, "5") as b:
            memory, image = fixtures(b, "CLAUDE.md", ".claude")
            profiles = []

            def respond(body):
                profile = [body["model"], body.get("output_config", {}).get("effort")]
                profiles.append(profile)
                data = json.dumps([body.get("system"), body["messages"]])
                counts = {m: data.count(m) for m in MARKERS}
                record("context", **counts, profile=profile, png="image/png" in data)
                if len(profiles) == 1:
                    return [call("Skill", skill="lab")]
                return [message("COMPACTED" if b.tag == "LAB-compact" else "RESULT")]

            b.script = respond
            with cls(b).session() as c:
                c.open()
                tid = c.tid
                c.start_turn("context", [dict(type="text", text="LAB-context " + memory.read_text() + " ITEM_MARK"),
                                        dict(type="image", source=dict(type="base64", media_type="image/png",
                                             data=base64.b64encode(image.read_bytes()).decode()))])
                assert c.finish()["status"] == "completed"
                c.start_turn("compact", "/compact LAB-compact")
                record("compact", **c.finish())
            memory.write_text("MEMORY_NEW")
            for name, flags in (("change", ["--model", "claude-opus-4-6", "--effort", "high"]),
                                ("default", []), ("explicit", ["--model", "claude-sonnet-4-6", "--effort", "medium"]),
                                ("unknown", ["--model", "unknown-lab"]), ("other", ["--model", "claude-sonnet-4-6"])):
                if name == "other":
                    b.env["ANTHROPIC_BASE_URL"] += "/other"
                with cls(b).session(*flags) as c:
                    c.open(tid)
                    fresh = "LAB-change " + memory.read_text() + " ITEM_MARK" if name == "change" else None
                    c.start_turn(name, fresh)
                    record("profile result", name=name, **c.finish())
            outcome(profiles=profiles)

    @classmethod
    def failures(cls):
        for kind in ("disconnect", "429", "limit", "dated"):
            with lab(cls, "7." + kind) as b:
                b.headers = {}
                if kind in ("limit", "dated"):
                    b.headers["anthropic-ratelimit-unified-status"] = "rejected"
                    b.headers["anthropic-ratelimit-unified-representative-claim"] = "five_hour"
                    if kind == "dated":
                        b.headers["anthropic-ratelimit-unified-reset"] = int(time()) + 3600
                record("fault", kind=kind, headers=b.headers)
                b.script = lambda body: "disconnect" if kind == "disconnect" else 429
                with cls(b).session() as c:
                    c.open()
                    c.start_turn(kind)
                    failed = c.finish()
                    limits = [e["rate_limit_info"] for e in c.events if e["type"] == "rate_limit_event"]
                count = len(b.requests)
                b.script = lambda body: [message("RETRY")]
                with cls(b).session() as retry:
                    retry.open(c.tid)
                    rows, _ = retry.history()
                    retry.start_turn("retry")
                    result = retry.finish()
                reset = b.headers.get("anthropic-ratelimit-unified-reset")
                record("reset", inHistory=bool(reset and str(reset) in json.dumps(rows)),
                       inEvents=bool(reset and str(reset) in json.dumps(c.events)))
                outcome(**failed, limits=limits, saved=[e.get("error") for e in rows if e["type"] == "assistant"],
                        before=count, retry=result["status"], after=len(b.requests))

    @classmethod
    def native_background(cls):
        for delay in (2, 7):
            with lab(cls, f"8.bash-{delay}") as b:
                cmd = f"echo $$ > bg.pid; echo start > bg; sleep {delay}; echo end >> bg"
                scripted(b, [call("Bash", command=cmd, run_in_background=True)], [message("FIRST")], [message("LATE")])
                with cls(b).session() as c:
                    c.open()
                    c.start_turn("bg")
                    assert c.finish()["status"] == "completed"
                    pid = int((b.bot / "bg.pid").read_text())
                    group = os.getpgid(pid) == c.proc.pid
                    end = monotonic()
                    c.proc.stdin.close()
                    try:
                        c.proc.wait(timeout=5)
                    except sp.TimeoutExpired:
                        os.killpg(c.proc.pid, signal.SIGKILL)
                    elapsed = round((monotonic() - end) * 1000)
                until(lambda: sp.run(["/bin/ps", "-p", str(pid), "-o", "pid="], capture_output=True).returncode == 1, 5)
                late = [r[1] for r in c.proc.inbox.queue if r and r[1]["type"] == "result"]
                for result in late:
                    record("late result", uuid=result["uuid"], thread=result["session_id"],
                           turns=result.get("user_message_uuids"), late=result.get("result") == "LATE")
                _, items = c.history()
                scripted(b, [message("SECOND")])
                with cls(b).session() as nxt:
                    nxt.open(c.tid)
                    nxt.start_turn("queued")
                    assert nxt.finish()["status"] == "completed" and nxt.finals() == ["SECOND"]
                outcome(final=c.finals(), sameGroup=group, cliExitMs=elapsed,
                        effects=(b.bot / "bg").read_text().splitlines(), lateResults=len(late),
                        unlinked=sum(e["type"] == "result" and not nxt.linked(e) for e in nxt.events),
                        savedLate=sum(i.get("text") == "LATE" for i in items),
                        resumedLate="LATE" in json.dumps(b.requests[-1]["messages"]), requests=len(b.requests))


class Codex(Client):
    agent = "codex"
    input_key = "input"

    @staticmethod
    def trusted(b):
        return "trust_level" in b.config.read_text()

    @staticmethod
    def tui(b, tid):
        return [Codex.exe, "--no-daemon", "--dangerously-bypass-approvals-and-sandbox", "resume", tid]

    exe = shutil.which("codex")

    @staticmethod
    def configure(b, port):
        b.config = Path(b.env["CODEX_HOME"]) / "config.toml"
        b.config.parent.mkdir()
        b.config.write_text(f'''model_provider="lab"
model="gpt-5.4"
model_reasoning_effort="medium"
cli_auth_credentials_store="file"
mcp_oauth_credentials_store="file"
check_for_update_on_startup=false
[analytics]
enabled=false
[feedback]
enabled=false
[model_providers.lab]
name="lab"
base_url="http://127.0.0.1:{port}/v1"
wire_api="responses"
requires_openai_auth=false
request_max_retries=0
stream_max_retries=0
''')

    @staticmethod
    def respond(http, b, body):
        assert http.path == "/v1/responses"
        n = len(b.requests)
        tags = [tag for tag in (b.tag, "LAB-foreign") if tag in json.dumps(body["input"])]
        record("markers", tags=tags)
        if not tags:
            raise RuntimeError("unmarked input")
        items = b.script(body)
        if items == "disconnect":
            http.close_connection = True
            return
        if isinstance(items, int):
            error = {"type": "rate_limit_error", "message": "lab refused"}
            if hasattr(b, "limit"):
                error = dict(type="usage_limit_reached", plan_type="plus", message="limit")
                if b.limit:
                    error["resets_at"] = b.limit
            http.send_response(items)
            http.send_header("Content-Type", "application/json")
            if getattr(b, "headers", False):
                http.send_header("x-codex-primary-used-percent", "100")
                http.send_header("x-codex-primary-reset-at", str(b.limit))
            http.end_headers()
            http.wfile.write(json.dumps(dict(error=error)).encode())
            return
        http.stream()
        rid = f"resp_{n}"
        http.event("response.created", response=dict(id=rid))
        output = []
        for i, item in enumerate(items):
            uid = f"{n}_{i}"
            if item["type"] == "message":
                item = dict(item, id="msg_" + uid)
                http.event("response.output_item.added", output_index=i, item=dict(item, content=[]))
                text = item["content"][0]["text"]
                for part in [text[:3], text[3:]]:
                    http.event("response.output_text.delta", delta=part, item_id=item["id"],
                               output_index=i, content_index=0)
            else:
                item = dict(item, id="fc_" + uid, call_id="call_" + uid)
                http.event("response.output_item.added", output_index=i, item=dict(item, arguments=""))
            output.append(item)
            http.event("response.output_item.done", output_index=i, item=item)
        http.event("response.completed", response=dict(id=rid, status="completed", output=output))

    @contextmanager
    def session(self, *flags):
        with process(self.b, self.exe, *flags, "app-server", "--listen", "stdio://") as self.proc:
            self.rpc("initialize", clientInfo=dict(name="lab", version="1"),
                     capabilities=dict(experimentalApi=True))
            self.write(dict(method="initialized"))
            yield self

    def send(self, method, **params):
        self.serial += 1
        record("send", method=method, id=self.serial)
        self.write(dict(method=method, params=params, id=self.serial))
        return self.serial

    def question(self, obj):
        method = obj["method"]
        if method == "item/tool/requestUserInput":
            result = dict(answers={"color": dict(answers=[self.answer])})
        elif method == "mcpServer/elicitation/request":
            result = dict(action="accept", content=dict(color="green"))
        elif method == "item/commandExecution/requestApproval":
            result = dict(decision="decline")
        else:
            raise RuntimeError(method)
        self.pending = obj["id"]
        if self.answer == "interrupt":
            self.stop()
        else:
            self.click(result)

    def click(self, result):
        if self.pending is None or getattr(self, "stopped", False):
            record("late click rejected")
            return False
        record("answer", id=self.pending, result=result)
        self.write(dict(id=self.pending, result=result))
        self.pending = None
        return True

    def stop(self):
        self.stopped = True
        self.send("turn/interrupt", threadId=self.tid, turnId=self.turn)

    def receive(self, target):
        while True:
            row = self.proc.inbox.get(timeout=15)
            if row is None:
                raise RuntimeError((self.b.home / "stderr").read_text()[-1000:])
            ms, obj = row
            method = obj.get("method")
            p = obj.get("params", {})
            turn, item = p.get("turn", {}), p.get("item", {})
            data = dict(ms=ms, id=obj.get("id"), thread=p.get("threadId"), turn=p.get("turnId", turn.get("id")),
                        item=p.get("itemId", item.get("id")), kind=item.get("type"),
                        status=turn.get("status", item.get("status")), phase=item.get("phase"),
                        request=p.get("requestId"))
            if method == "item/completed" and item["type"] == "agentMessage":
                data["text"] = item["text"]
            if method == "item/agentMessage/delta":
                data["delta"] = p["delta"]
                if not hasattr(self, "delta"):
                    self.delta = ms
            if method == "thread/tokenUsage/updated":
                data["usage"] = p["tokenUsage"]
            if method == "account/rateLimits/updated":
                data["limits"] = p["rateLimits"]
            if method == "error" or turn.get("error"):
                data["error"] = p.get("error") or turn.get("error")
            record(method or ("rejected" if "error" in obj else "response"),
                   **{k: v for k, v in data.items() if v is not None})
            self.events.append(obj)
            if method == "serverRequest/resolved" and self.pending == p["requestId"]:
                self.pending = None
            if method and "id" in obj:
                self.question(obj)
            if method == target or (not method and obj["id"] == target):
                return obj

    def rpc(self, method, **params):
        obj = self.receive(self.send(method, **params))
        if "error" in obj:
            raise RuntimeError(obj["error"])
        return obj["result"]

    def open(self, tid=None, **settings):
        options = dict(cwd=str(self.b.bot), approvalPolicy="never", sandbox="danger-full-access")
        options.update(settings)
        if tid:
            result = self.rpc("thread/resume", threadId=tid, excludeTurns=True, **options)
        else:
            result = self.rpc("thread/start", ephemeral=False, **options)
        self.tid = result["thread"]["id"]
        self.ready = self.ms()
        record("opened", thread=self.tid, ready=self.ready, model=result["model"],
               provider=result["modelProvider"], effort=result.get("reasoningEffort"),
               sandbox=result["sandbox"]["type"])
        if tid:
            assert tid == self.tid and not result["thread"]["turns"]
        return result

    def start_turn(self, tag, extra=(), **options):
        self.b.tag = "LAB-" + tag
        t = self.rpc("turn/start", threadId=self.tid,
                     input=[dict(type="text", text=self.b.tag), *extra], **options)
        self.turn = t["turn"]["id"]
        record("accepted", turn=self.turn, thread=self.tid)

    def finish(self):
        while True:
            p = self.receive("turn/completed")["params"]
            if p["threadId"] == self.tid and p["turn"]["id"] == self.turn:
                return p["turn"]

    def finals(self):
        return [p["item"]["text"] for e in self.events if e.get("method") == "item/completed"
                for p in [e["params"]] if p["threadId"] == self.tid and p["turnId"] == self.turn
                and p["item"].get("phase") == "final_answer" and p["item"]["type"] == "agentMessage"]

    @staticmethod
    def stop_question(b):
        scripted(b, [question()])
        return dict(collaborationMode=dict(mode="plan", settings=dict(model="gpt-5.4")))

    def before(self):
        self.b.tag = "LAB-before"
        self.send("turn/start", threadId=self.tid, input=[dict(type="text", text=self.b.tag)])

    def wait_text(self):
        while not self.finals():
            self.receive("item/completed")

    def recover(self, tid):
        result = self.receive(self.send("thread/resume", threadId=tid, excludeTurns=True, cwd=str(self.b.bot)))
        turns, items = [], []
        if "result" in result:
            self.tid = result["result"]["thread"]["id"]
            assert self.tid == tid
            turns, items = self.history()
        else:
            record("resume failed", code=result["error"]["code"])
        return [t["status"] for t in turns], items

    def history(self):
        def pages(method):
            cursor = None
            while True:
                page = self.rpc(method, threadId=self.tid, limit=2, sortDirection="asc", cursor=cursor)
                yield from page["data"]
                cursor = page.get("nextCursor")
                if not cursor:
                    break
        turns = list(pages("thread/turns/list"))
        items = [row["item"] for row in pages("thread/items/list")]
        record("history", thread=self.tid, turns=[[t["id"], t["status"], t.get("error")] for t in turns],
               items=[[i["id"], i["type"], i.get("phase")] for i in items])
        return turns, items


def inspect(client):
    if client is Claude:
        return client.inspect()
    with lab(client, "schema") as b:
        version = b.raw(*b.guard, client.exe, "--version")
        record("features", question=[line.split() for line in b.raw(*b.guard, client.exe, "features", "list")
                                      .splitlines() if "default_mode_request_user_input" in line])
        for experimental in (False, True):
            dest = b.home / str(experimental)
            b.raw(*b.guard, client.exe, "app-server", "generate-json-schema", "--out", dest,
                  *(["--experimental"] if experimental else []))
            for kind in ("ClientRequest", "ServerRequest"):
                schema = (dest / (kind + ".json")).read_text()
                methods = ["thread/start", "thread/resume", "thread/items/list", "thread/turns/list",
                           "turn/start", "turn/interrupt", "thread/compact/start", "item/tool/requestUserInput",
                           "item/commandExecution/requestApproval", "mcpServer/elicitation/request"]
                record(kind, experimental=experimental, methods=[m for m in methods if f'"{m}"' in schema])
        outcome(version=version, core=b.raw(*b.guard, "hc", "--version"))


MCP = """
import json, sys
from pathlib import Path
def send(**data):
    print(json.dumps(dict(jsonrpc="2.0", **data)), flush=True)
for line in sys.stdin:
    request = json.loads(line)
    method = request.get("method")
    if method == "initialize":
        with Path(sys.argv[1]).open("a") as f:
            print("start", file=f)
        result = dict(protocolVersion=request["params"]["protocolVersion"], capabilities=dict(tools={}),
                      serverInfo=dict(name="lab", version="1"))
    elif method == "tools/list":
        result = dict(tools=[dict(name="ask", description="Color?", inputSchema=dict(type="object", properties={}))])
    elif method == "tools/call":
        tool = request["id"]
        send(id=55, method="elicitation/create", params=dict(message="Color?",
             requestedSchema=dict(type="object", properties=dict(color=dict(type="string")), required=["color"])))
        continue
    elif request.get("id") == 55:
        send(id=tool, result=dict(content=[dict(type="text", text=json.dumps(request.get("result")))]))
        continue
    elif "id" in request:
        result = {}
    else:
        continue
    send(id=request["id"], result=result)
"""


def mcp(b, project=False):
    script = b.home / "server.py"
    script.write_text(MCP)
    if b.client is Claude:
        return Claude.mcp(b, script)
    config = b.bot / ".codex/config.toml" if project else b.config
    with config.open("a") as f:
        print(f'''[mcp_servers.lab]
command="{sys.executable}"
args=["-IS","{script}","{b.home}/mcp"]
required=true''', file=f)


def snapshot(b, step):
    data = dict(trust=b.client.trusted(b), hook=(b.home / "hook").exists(),
                mcp=(b.home / "mcp").read_text().count("start") if (b.home / "mcp").exists() else 0,
                requests=len(b.requests))
    record(step, **data)
    return data


def consent(client):
    if client is Claude:
        return client.consent()
    with lab(client, "1.missing") as b:
        with b.config.open("a") as f:
            print('env_key="LAB_MISSING_KEY"', file=f)
        b.script = lambda body: 401
        with client(b).session() as c:
            account = c.rpc("account/read")
            c.open()
            c.start_turn("no-login")
            result = c.finish()
            outcome(status=result["status"], signedIn=bool(account["account"]), error=result["error"],
                    requests=len(b.requests))

    for trusted in (False, True):
        with lab(client, f"1.trusted={trusted}") as b:
            if trusted:
                with b.config.open("a") as f:
                    print(f'[projects."{b.bot}"]\ntrust_level="trusted"', file=f)
            (b.bot / ".codex").mkdir()
            hook = dict(type="command", command=f"touch {b.home}/hook")
            (b.bot / ".codex/hooks.json").write_text(json.dumps(dict(hooks=dict(SessionStart=[dict(hooks=[hook])]))))
            mcp(b, project=True)
            before = snapshot(b, "before")
            record("consent refused", cliStarted=False)
            refused = snapshot(b, "refused")
            assert before == refused and not refused["requests"]
            record("consent given")
            b.script = lambda body: 401
            with client(b).session() as c:
                account = c.rpc("account/read")
                cfg = c.rpc("config/read", cwd=str(b.bot))["config"]
                models = c.rpc("model/list")
                hooks = c.rpc("hooks/list", cwds=[str(b.bot)])
                record("diagnostic", signedIn=bool(account["account"]), requires=account["requiresOpenaiAuth"],
                       provider=cfg["model_provider"], models=len(models["data"]), hooks=str(hooks).lower().count("sessionstart"))
                snapshot(b, "diagnostic complete")
                c.open()
                snapshot(b, "before input")
                hooks = c.rpc("hooks/list", threadId=c.tid)
                record("thread hooks", count=str(hooks).lower().count("sessionstart"), untrusted="untrusted" in str(hooks).lower())
                c.start_turn("unauthorized")
                result = c.finish()
            outcome(status=result["status"], error=result["error"]["codexErrorInfo"], **snapshot(b, "after"))


@contextmanager
def core(b):
    def hc(*args):
        return b.raw(*b.guard, "hc", *args)
    status = json.loads(hc("server", "start"))
    try:
        assert status["live"] == status["finished"] == 0
        assert hc("exec", "--", "/bin/sh", "-c", 'echo "$HOME $HC_SESSION"') == f"{b.home} {b.home.name}"
        yield hc
    finally:
        assert json.loads(hc("server", "status"))["core"]["id"] == status["core"]["id"]
        hc("server", "stop")


def timing(client):
    for enabled in (False, True):
        with lab(client, f"2.mcp={enabled}") as b:
            if client is Claude:
                b.raw(*b.guard, client.exe, "--version")
            if enabled:
                mcp(b)
            times = []
            for i in range(2):
                b.script = lambda body: [message(f"ANSWER-{i}")]
                with client(b).session() as c:
                    c.open(tid if i else None)
                    tid = c.tid
                    if i:
                        c.history()
                    c.start_turn(f"timing-{i}")
                    result = c.finish()
                    assert result["status"] == "completed"
                    times.append([c.ready, c.delta])
            data = json.dumps(b.requests[1][client.input_key])
            counts = [data.count(tag) for tag in ("LAB-timing-0", "ANSWER-0")]
            state = snapshot(b, "after two")
            with core(b) as hc:
                addr = json.loads(hc("run", "--bg", "--no-parent", "--no-notify", "--cwd", b.bot,
                                     *client.tui(b, tid)))["address"]
                try:
                    until(lambda: "ANSWER-1" in hc("read", "--lines", "0", addr), 6)
                    screen = hc("read", "--lines", "0", addr)
                    seen = [tag in screen for tag in ("LAB-timing-0", "ANSWER-0", "LAB-timing-1", "ANSWER-1")]
                finally:
                    hc("kill", addr)
            assert counts == [1, 1] and all(seen) and state["mcp"] == 2 * enabled
            outcome(readyDeltaMs=times, firstPair=counts, tui=seen, **state)


def question():
    q = dict(id="color", header="Color", question="Color?",
             options=[dict(label=x, description=x) for x in ("blue", "red")])
    return dict(call("request_user_input", questions=[q]), namespace="message_user")


def scripted(b, *steps):
    def next_step(body):
        i = len(b.requests) - offset - 1
        if i >= len(steps):
            raise RuntimeError("unexpected provider request")
        return steps[i]
    offset = len(b.requests)
    b.script = next_step


def tools(client):
    if client is Claude:
        return client.tools()
    for mode in ("default", "flag", "blue", "custom", "decline", "mcp", "mcp-ask"):
        with lab(client, "3." + mode) as b:
            options, settings = {}, {}
            action = question()
            if mode.startswith("mcp"):
                if mode == "mcp-ask":
                    settings["approvalPolicy"] = "on-request"
                mcp(b)
                action = dict(call("ask"), namespace="mcp__lab")
            if mode == "decline":
                settings = dict(approvalPolicy="on-request", sandbox="read-only")
                action = command("touch denied", sandbox_permissions="require_escalated", justification="Lab?")
            if mode in ("blue", "custom"):
                options["collaborationMode"] = dict(mode="plan", settings=dict(model="gpt-5.4"))
            scripted(b, [message("DRAFT", "commentary"), action], [message("NO_REPLY")])
            flags = ["--enable", "default_mode_request_user_input"] if mode == "flag" else []
            with client(b).session(*flags) as c:
                c.open(**settings)
                c.answer = "blue" if mode in ("default", "flag") else mode
                if mode == "flag":
                    slow = c.send("command/exec", command=["/bin/sleep", "1"],
                                  sandboxPolicy=dict(type="dangerFullAccess"))
                c.start_turn(mode, **options)
                status = c.finish()["status"]
                if mode == "flag":
                    if not any(e.get("id") == slow and "method" not in e for e in c.events):
                        c.receive(slow)
                    order = [e.get("method", "response") for e in c.events
                             if e.get("method") == "item/tool/requestUserInput" or e.get("id") == slow]
                    record("command order", order=order, id=slow)
                methods = [x["method"] for x in c.events if "id" in x and "method" in x]
                if methods:
                    assert not c.click({})
                outputs = [x["output"] for x in b.requests[-1]["input"] if x["type"] == "function_call_output"]
                record("tool output", outputs=outputs)
                warnings = [e["params"].get("message", e["params"].get("summary", "")).split(". ")[0]
                            for e in c.events if e.get("method") in ("warning", "configWarning")]
                resolved = [e["params"]["requestId"] for e in c.events if e.get("method") == "serverRequest/resolved"]
                finals = c.finals()
                assert finals == ["NO_REPLY"]
            outcome(status=status, questions=methods, resolved=resolved, warnings=warnings,
                    answerReturned=("green" if mode.startswith("mcp") else c.answer) in str(outputs),
                    featureWarning=any("default_mode_request_user_input" in w for w in warnings),
                    silent=finals == ["NO_REPLY"], effect=(b.bot / "denied").exists(), requests=len(b.requests))


def build(b, target, package, *flags):
    dest = b.bin / target
    go = shutil.which("go")
    cache, modules = sp.check_output([go, "env", "GOCACHE", "GOMODCACHE"], cwd=WS, text=True).splitlines()
    sp.run([go, "build", *flags, "-o", dest, package], cwd=WS, check=True,
           env=dict(b.env, GOCACHE=cache, GOMODCACHE=modules, GOPROXY="off", GOSUMDB="off", GOTOOLCHAIN="local"))
    return dest


def commands(client):
    with lab(client, "4") as b:
        exe = build(b, "herdr-bots", "./cmd/herdr-bots")

        def bots(*args):
            return json.loads(b.raw(*b.guard, exe, *args))

        b.guard[-1] += '\n(allow file-read-data (literal "/private/tmp"))'
        bot = bots("new", "-trust", "-json", "-agent", "codex", "-tidy=false", "-name", "Lab", "chat")
        assert bot["setup"] == "pending"
        fixture = b.state / "items/1.json"
        fixture.parent.mkdir(exist_ok=True)
        fixture.write_text(json.dumps(dict(n=1, bot=bot["id"], title="Lab", doneMeans="Done", status="planned")))
        item = bots("item", "show", "-json", "-bot", "chat", "1")
        b.bot = b.root / "bots/chat"
        (b.bot / "result.txt").write_text("result")
        (b.bot / "spec").write_text("lab worker")
        (b.home / "project").mkdir()
        stub = b.bin / client.agent
        stub.write_text('#!/bin/sh\ntouch "$HOME/worker"\n')
        script = f"""printf '%s\\n' "$(command -v herdr-bots)" "$HERDR_BOT_ID" "$HERDR_CONVERSATION_ID" "$HERDR_RUN_ID" "$HERDR_ATTEMPT" "${{HC_TERMINAL_ID:-none}}" >probe
herdr-bots item add -title Test -done-means Ready >log 2>&1; echo $? >codes
herdr-bots reply -file result.txt >>log 2>&1; echo $? >>codes
herdr-bots work start -item {item['n']} -agent claude -cwd "$HOME/project" -spec-file "$PWD/spec" >>log 2>&1; echo $? >>codes
herdr-bots set -setup done >>log 2>&1; echo $? >>codes"""
        for name, run, attempt in [("missing", "job", "2"), ("foreign", "other", "2"), ("ended", "job", "1")]:
            b.env.update(HERDR_BOT_ID=bot["id"], HERDR_CONVERSATION_ID="chat", HERDR_RUN_ID=run,
                         HERDR_ATTEMPT=attempt)
            scripted(b, [command(script)], [message("CHECKED")])
            with client(b).session() as c:
                c.open()
                c.start_turn(name)
                assert c.finish()["status"] == "completed"
            probe = (b.bot / "probe").read_text().splitlines()
            codes = (b.bot / "codes").read_text().splitlines()
            log = (b.bot / "log").read_text()
            passed = probe == [str(exe), bot["id"], "chat", run, attempt, "none"]
            assert passed, probe
            assert codes == ["6"] * 4 and log.count("active bot attempt") == 4, log
            record("expected attempt refusal", attempt=name, run=run, number=attempt, codes=codes, pathAndIDs=passed)
        for key in ("HERDR_BOT_ID", "HERDR_CONVERSATION_ID", "HERDR_RUN_ID", "HERDR_ATTEMPT"):
            b.env.pop(key)
        setup = bots("show", "-bot", "chat", "-json")["setup"]
        items = bots("item", "list", "-bot", "chat", "-json")
        assert setup == "pending" and len(items) == 1 and not (b.home / "worker").exists()
        outcome(expectedRefusals=12, setup=setup, items=len(items), worker=(b.home / "worker").exists())


MARKERS = ["INSTRUCTION_MARK", "SKILL_MARK", "SKILL_BODY", "MEMORY_OLD", "MEMORY_NEW",
           "ITEM_MARK", "input_image", "COMPACTED"]


def fixtures(b, instructions, directory):
    (b.bot / instructions).write_text("INSTRUCTION_MARK")
    skill = b.bot / directory / "skills/lab/SKILL.md"
    skill.parent.mkdir(parents=True)
    skill.write_text("---\nname: lab\ndescription: SKILL_MARK\n---\nSKILL_BODY\n")
    memory = b.bot / "MEMORY.md"
    memory.write_text("MEMORY_OLD")
    image = b.bot / "lab.png"
    image.write_bytes(base64.b64decode("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="))
    return memory, image


def resume_instructions():
    with lab(Codex, "5.resume") as b:
        instructions = b.bot / "AGENTS.md"
        seen = []

        def respond(body):
            markers = ["RULES_A", "RULES_B"]
            hits = [(i, item.get("role"), marker) for i, item in enumerate(body["input"])
                    for marker in markers for _ in range(json.dumps(item).count(marker))]
            assert sum(json.dumps(body).count(m) for m in markers) == len(hits)
            seen.append(hits)
            return [message("RESULT")]

        b.script = respond
        instructions.write_text("RULES_A")
        with Codex(b).session() as c:
            c.open()
            tid = c.tid
            c.start_turn("first")
            assert c.finish()["status"] == "completed"
        instructions.write_text("RULES_B")
        with Codex(b).session() as c:
            c.open(tid)
            c.start_turn("resume")
            assert c.finish()["status"] == "completed"
            c.rpc("thread/compact/start", threadId=tid)
            assert c.receive("turn/completed")["params"]["turn"]["status"] == "completed"
        for tag, thread in (("after", tid), ("fresh", None)):
            with Codex(b).session() as c:
                c.open(thread)
                c.start_turn(tag)
                assert c.finish()["status"] == "completed"
        first, resumed, compact, after, fresh = seen
        outcome(first=first, resumed=resumed, compact=compact, after=after, fresh=fresh)
        assert [m for _, _, m in first] == ["RULES_A"]
        for hits in (resumed, after, fresh):
            assert [m for _, _, m in hits][-1:] == ["RULES_B"]


def context(client):
    if client is Claude:
        return client.context()
    resume_instructions()
    with lab(client, "5") as b:
        with b.config.open("a") as f:
            f.write("\n[model_providers.other]" + b.config.read_text().split("[model_providers.lab]")[1])
        memory, image = fixtures(b, "AGENTS.md", ".agents")
        skill = b.bot / ".agents/skills/lab/SKILL.md"
        profiles = []

        def respond(body):
            data = json.dumps(body["input"])
            counts = {m: data.count(m) for m in MARKERS}
            profile = [body["model"], body.get("reasoning", {}).get("effort")]
            images = [part["image_url"] for item in body["input"] if item["type"] == "message"
                      for part in item["content"] if part["type"] == "input_image"]
            record("context", **counts, profile=profile, png=any(url.startswith("data:image/png;base64,") for url in images))
            profiles.append(profile)
            return [message("COMPACTED" if len(profiles) == 2 else "RESULT")]

        b.script = respond
        with client(b).session() as c:
            c.open()
            tid = c.tid
            c.start_turn("context", [dict(type="skill", name="lab", path=str(skill)),
                                    dict(type="text", text=memory.read_text() + " ITEM_MARK"),
                                    dict(type="localImage", path=str(image))])
            assert c.finish()["status"] == "completed"
            c.rpc("thread/compact/start", threadId=tid)
            record("compact", status=c.receive("turn/completed")["params"]["turn"]["status"])
        memory.write_text("MEMORY_NEW")
        for name, options in (("change", dict(model="gpt-5.3-codex", effort="high")),
                              ("default", {}), ("explicit", dict(model="gpt-5.4", effort="medium")),
                              ("unknown", dict(model="unknown-lab"))):
            with client(b).session() as c:
                c.open(tid)
                fresh = [dict(type="text", text=memory.read_text() + " ITEM_MARK")] if name == "change" else []
                c.start_turn(name, fresh, **options)
                record("profile result", name=name, status=c.finish()["status"])
        with client(b).session() as c:
            response = c.receive(c.send("thread/resume", threadId=tid, excludeTurns=True,
                                        modelProvider="other", cwd=str(b.bot)))
            provider = response.get("result", {}).get("modelProvider")
            record("other provider", provider=provider, error=response.get("error"))
            if provider:
                c.tid = tid
                c.start_turn("other")
                c.finish()
        outcome(profiles=profiles, provider=provider)


def recovery(client):
    for stage in ("question", "tool", "race", "before", "effect", "final"):
        with lab(client, "6." + stage) as b:
            effect = b.bot / "effects"
            options = {}
            if stage == "question":
                options = client.stop_question(b)
            elif stage in ("tool", "effect"):
                scripted(b, [command("echo $$ > tool.pid; echo mark >> effects; sleep 2; echo late >> effects",
                                     yield_time_ms=5000)])
            else:
                scripted(b, [message("FINAL")])
            with client(b).session() as c:
                c.open()
                tid = c.tid
                c.answer = "interrupt"
                if stage != "before":
                    c.start_turn(stage, **options)
                else:
                    os.killpg(c.proc.pid, signal.SIGSTOP)
                    c.before()
                if stage in ("tool", "effect"):
                    until(effect.exists)
                    pid = int((b.bot / "tool.pid").read_text())
                    record("before stop", sameGroup=os.getpgid(pid) == c.proc.pid,
                           effects=effect.read_text().splitlines())
                if stage in ("effect", "before"):
                    os.killpg(c.proc.pid, signal.SIGKILL)
                    status = "killed"
                else:
                    if stage == "race":
                        c.wait_text()
                    if stage in ("race", "tool"):
                        c.stop()
                    status = c.finish()["status"]
                    if stage == "question":
                        assert not c.click({})
                    if stage == "final":
                        os.killpg(c.proc.pid, signal.SIGKILL)
            if stage in ("tool", "effect"):
                until(lambda: sp.run(["/bin/ps", "-p", str(pid), "-o", "pid="], capture_output=True).returncode == 1, 4)
                record("tool exited", late="late" in effect.read_text())
            with client(b).session() as c:
                saved, items = c.recover(tid)
                outcome(status=status, saved=saved,
                        effects=effect.read_text().splitlines() if effect.exists() else [],
                        finals=sum(i.get("text") == "FINAL" for i in items), requests=len(b.requests))


ROLLOUT = '''
package main
import (
    "encoding/json"
    "os"
    "herdr-tools/ws/internal/botjournal"
)
func main() {
    r, err := (botjournal.Rollout{Path: os.Args[1], Turn: os.Args[2]}).Read()
    if err != nil { panic(err) }
    json.NewEncoder(os.Stdout).Encode([]any{r.Status, r.ResetAt})
}
'''


def failures(client):
    if client is Claude:
        return client.failures()
    for kind in ("disconnect", "429", "limit", "body", "dated"):
        with lab(client, "7." + kind) as b:
            source = b.home / "rollout.go"
            source.write_text(ROLLOUT)
            b.overlay.write_text(json.dumps({"Replace": {"cmd/lab/main.go": str(source)}}))
            reader = build(b, "rollout", "./cmd/lab", "-overlay", b.overlay)
            if kind in ("limit", "body", "dated"):
                b.limit = int(time()) + 3600 if kind != "limit" else None
                b.headers = kind == "dated"
            record("fault", kind=kind, reset=getattr(b, "limit", None), headers=kind == "dated")
            b.script = lambda body: "disconnect" if kind == "disconnect" else 429
            with client(b).session() as c:
                c.open()
                tid = c.tid
                c.start_turn(kind)
                failed = c.finish()
                windows = [e["params"]["rateLimits"].get("primary") for e in c.events
                           if e.get("method") == "account/rateLimits/updated"]
            path, = b.config.parent.glob(f"sessions/**/*{tid}.jsonl")
            rollout = json.loads(b.raw(*b.guard, reader, path, c.turn))
            count = len(b.requests)
            b.script = lambda body: [message("RETRY")]
            with client(b).session() as c:
                c.open(tid)
                turns, _ = c.history()
                c.start_turn("retry")
                retry = c.finish()
            outcome(error=failed["error"]["codexErrorInfo"], saved=turns[-1]["status"], rollout=rollout,
                    resets=[w.get("resetsAt") for w in windows if w],
                    before=count, retry=retry["status"], after=len(b.requests))


def mixed(client):
    if client is Claude:
        return client.mixed()
    with lab(client, "3.interleaved") as b:
        def respond(body):
            data = json.dumps(body["input"])
            if "LAB-foreign" in data:
                return [message("OTHER")]
            assert "LAB-main" in data
            if "function_call_output" not in data:
                return [message("PROGRESS", "commentary"), command("echo effect >> mark; echo done")]
            b.waiting.set()
            assert b.release.wait(10)
            return [message("MAIN")]

        b.script = respond
        with client(b).session() as c:
            c.open()
            other = c.tid
            c.open()
            c.start_turn("main")
            assert b.waiting.wait(10)
            c.rpc("turn/start", threadId=other, input=[dict(type="text", text="LAB-foreign")])
            assert c.receive("turn/completed")["params"]["threadId"] == other
            b.release.set()
            assert c.finish()["status"] == "completed"
            assert c.finals() == ["MAIN"]
            outcome(final=c.finals(), effects=(b.bot / "mark").read_text().splitlines(), requests=len(b.requests))


# exec_command has its own pipes. Arm a child on the CLI's stdout, then start it from the tool.
SERVER = """
import os, signal, socket, sys
from pathlib import Path
if os.fork():
    os.execvp(sys.argv[1], sys.argv[1:])
signal.alarm(30)
with open("launch") as pipe:
    mode = pipe.readline().strip()
if mode == "detached":
    os.setsid()
with socket.socket(socket.AF_UNIX) as listener:
    listener.bind("service")
    listener.listen()
    while True:
        conn, _ = listener.accept()
        with conn:
            request = conn.recv(10)
            if request == b"stop":
                break
            if request == b"late":
                print('{"method":"lab/late"}', flush=True)
            conn.sendall(str(os.getpgrp()).encode())
Path("exited").touch()
"""


def background(client):
    for mode in ("group", "detached"):
        with lab(client, "8." + mode) as b, core(b) as hc:
            def ping(action=b"ping"):
                with socket.socket(socket.AF_UNIX) as sock:
                    sock.settimeout(1)
                    sock.connect(str(b.bot / "service"))
                    sock.sendall(action)
                    return sock.recv(64)

            worker = json.loads(hc("run", "--bg", "--no-notify", "--no-parent", "/bin/sleep", "60"))["address"]
            os.mkfifo(b.bot / "launch")
            b.launcher = [sys.executable, "-IS", "-c", SERVER]
            scripted(b, [command(f"echo {mode} > launch; while [ ! -S service ]; do sleep .01; done")],
                     [message("FIRST")], [message("SECOND")])
            queue = []
            try:
                with client(b).session() as c:
                    c.open()
                    tid = c.tid
                    c.start_turn(mode)
                    assert c.finish()["status"] == "completed"
                    end = monotonic()
                    queue.append("queued")
                    record("queued", thread=tid, ms=round((monotonic() - end) * 1000))
                    c.proc.stdin.close()
                    c.proc.wait(timeout=5)
                    exit_ms = round((monotonic() - end) * 1000)
                    pgid = int(ping(b"late"))
                    assert (pgid == c.proc.pid) == (mode == "group")
                    sleep(max(0, end + 5 - monotonic()))
                    assert int(ping()) == pgid and c.proc.reader.is_alive()
                    record("deadline", group=mode, elapsed=round((monotonic() - end) * 1000))
                del b.launcher
                assert c.finals() == ["FIRST"]
                late = [r[1].get("method") for r in list(c.proc.inbox.queue) if r]
                assert "lab/late" in late
                if mode == "group":
                    try:
                        ping()
                    except ConnectionRefusedError:
                        pass
                    else:
                        raise RuntimeError("group survived")
                with client(b).session() as nxt:
                    nxt.open(tid)
                    _, items = nxt.history()
                    assert sum(i.get("text") == "FIRST" for i in items) == 1
                    nxt.start_turn(queue.pop())
                    assert nxt.finish()["status"] == "completed"
                    assert nxt.finals() == ["SECOND"]
                live = json.loads(hc("get", worker))["state"] == "live"
                assert live and (mode == "group" or int(ping()) == pgid)
                outcome(cliExitMs=exit_ms, keptWorker=live, keptServer=mode == "detached",
                        lateIgnored=True, resumed=True, requests=len(b.requests))
            finally:
                if mode == "detached" and (b.bot / "service").exists():
                    ping(b"stop")
                    until((b.bot / "exited").exists)
                hc("kill", worker)


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    clients = {"codex": Codex, "claude": Claude}
    parser.add_argument("--agent", required=True, choices=clients)
    args = parser.parse_args()
    client = clients[args.agent]
    for experiment in (inspect, consent, timing, mixed, tools, commands, context, recovery, failures, background):
        experiment(client)
    if client is Claude:
        client.native_background()
