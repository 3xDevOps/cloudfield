"""drive.py AGENT KILLS OUT: one agent in one VM, its commands in a second VM that dies KILLS times (run as root).

The host side of the proof: both VMs, the relay between them, the watchdog, the fake model, the deaths and the checks.
Verdicts: PASS; STOP (agent died, next command failed, or a command ran on the agent side); FINDING (a warm-up command
failed before any death); NO VERDICT (a rig fault or a VM death this script did not cause).
"""
import http.server, itertools, json, os, random, re, signal, socket, socketserver, statistics, subprocess, sys, threading, time

AGENT, KILLS, OUT = sys.argv[1], int(sys.argv[2]), sys.argv[3]
RUN = "/run/two-vms"
WARM = 3
SILENCE = 5  # seconds without a sign of life before a work VM counts as dead
ANSWER = 60  # seconds a command may take, the wait for a new VM included
LOST = "The machine that runs commands was lost"
SEED = int(os.environ.get("GITHUB_RUN_ID", time.time()))

# OMP answers a bare "sh -c", and cat, echo and sleep, inside its own process. The two extra OMP jobs name the shell by
# its path, which OMP starts as a program, to test the starts it does make: omp-programs with the vendor's file, and
# omp-marked with one byte changed so that the copies OMP starts of itself stay in the agent VM.
SH = "/bin/sh" if AGENT.startswith("omp-") else "sh"

cv = threading.Condition(threading.RLock())
live = None  # the work VM that proved itself alive, or None
handed = {}  # step number -> when the model handed it out
notes = []
T0 = time.monotonic()


def say(text):
    line = f"{time.monotonic() - T0:8.2f} {text}"
    notes.append(line)
    print(line, flush=True)


class VM:
    def __init__(self, name, job, mib):
        self.name, self.sock, self.log = name, f"{RUN}/{name}.sock", f"{OUT}/{name}.console"
        self.boot_id, self.planned = None, None
        # Cloud Hypervisor empties a serial file when the guest resets, which would erase the panic; a FIFO it cannot.
        fifo = f"{RUN}/{name}.fifo"
        os.mkfifo(fifo)
        self.cat = subprocess.Popen(["cat"], stdin=os.open(fifo, os.O_RDWR), stdout=open(self.log, "wb"))
        self.started = time.monotonic()
        self.proc = subprocess.Popen(
            ["cloud-hypervisor", "--kernel", "dist/aether-vmlinux-x86_64",
             "--cmdline", f"root=/dev/vda ro rootfstype=ext4 init=/init.sh console=ttyS0 quiet panic=-1 job={job}",
             "--disk", "path=root.img,image_type=raw,readonly=on", "--cpus", "boot=2,nested=off",
             "--memory", f"size={mib}M", "--serial", f"file={fifo}", "--console", "off", "--vsock", f"cid=3,socket={self.sock}"],
            stdin=subprocess.DEVNULL, stdout=open(f"{OUT}/{name}.monitor", "wb"), stderr=subprocess.STDOUT)

    def console(self):
        return open(self.log, errors="replace").read()

    def dial(self, timeout):
        """A stream to the VM's rx, which greets first."""
        s = socket.socket(socket.AF_UNIX)
        s.settimeout(timeout)
        try:
            s.connect(self.sock)
            s.sendall(b"CONNECT 7000\n")
            while (c := s.recv(1)) != b"\n":
                if not c:
                    raise ConnectionError("no answer")
            return s
        except OSError:
            s.close()
            raise


def beat(vm):
    """The new VM's boot id and its line of signs of life, or None when it does not boot."""
    while time.monotonic() - vm.started < 30:
        try:
            s = vm.dial(1)
            if s.recv(1) == b"R":
                s.sendall(b"L")
                boot_id = s.recv(36, socket.MSG_WAITALL)
                if len(boot_id) == 36:
                    s.settimeout(SILENCE)
                    return boot_id.decode(), s
        except OSError:
            pass
        time.sleep(0.02)
    finish("NO VERDICT", f"{vm.name} did not come up in 30 s")


def work_vms():
    """The watchdog: one rule for every death. Closed link or silence means dead; kill the monitor, then boot the next."""
    global live
    death = None
    for n in itertools.count():
        vm = VM(f"work-{n:03}", "serve", 1024)
        vm.boot_id, s = beat(vm)
        now = time.monotonic()
        with cv:
            live = vm
            cv.notify_all()
            if death:
                death["back"], death["new"] = now, vm.boot_id
        say(f"{vm.name} live after {now - vm.started:.2f} s, boot id {vm.boot_id}")
        why = "link closed"
        try:
            while s.recv(4096):
                pass
        except TimeoutError:
            why = f"silent for {SILENCE} s"
        except OSError as e:
            why = f"link: {e}"
        now = time.monotonic()
        with cv:
            live, death = None, vm.planned
        if not death:
            finish("NO VERDICT", f"unplanned death of {vm.name}: {why}, monitor exit {vm.proc.poll()}")
        proof = vm.proc.poll() is None
        if death["kind"] == "sigkill":
            try:
                proof = vm.proc.wait(2) == -signal.SIGKILL
            except subprocess.TimeoutExpired:
                proof = False
        vm.proc.kill()
        vm.proc.wait()
        if death["kind"] == "panic":
            end = time.monotonic() + 2
            while not (proof := "Kernel panic - not syncing" in vm.console()) and time.monotonic() < end:
                time.sleep(0.05)
        vm.cat.kill()
        death["seen"], death["why"] = now, why
        say(f"{vm.name} dead ({why}), {now - death['at']:.2f} s after the {death['kind']}")
        if not proof:
            finish("NO VERDICT", f"{vm.name}: no proof that the death was a {death['kind']}")


def relay():
    """Joins each program start in the agent VM to the live work VM."""
    listener = listen(7000)
    while True:
        threading.Thread(target=join, args=(listener.accept()[0],), daemon=True).start()


def join(a):
    global starts
    try:
        with cv:
            if not cv.wait_for(lambda: live, ANSWER):
                return a.close()
            vm = live
        b = vm.dial(None)
    except OSError:
        return a.close()  # nothing was sent yet: the stub dials again
    with cv:
        starts += 1
    threading.Thread(target=pump, args=(a, b), daemon=True).start()
    pump(b, a)


def pump(src, dst):
    # Reads to the end even when dst is gone, and closes only its own direction: Cloud Hypervisor resets a connection
    # it cannot write to, and the reset makes the guest drop what it has not read yet, such as an exit status.
    while True:
        try:
            data = src.recv(65536)
        except OSError:
            data = b""
        try:
            if not data:
                return dst.shutdown(socket.SHUT_WR)
            dst.sendall(data)
        except OSError:
            if not data:
                return


def listen(port):
    s = socket.socket(socket.AF_UNIX)
    s.bind(f"{RUN}/agent.sock_{port}")
    s.listen(256)
    return s


# --- the story: WARM plain commands, then for every death one command that is cut and the next one ---

def step(n):
    """The command of step n and its tag. A function of the step alone, so a repeated request gets the same command."""
    if n < WARM:
        tag, nap = f"warm{n:03}", ""
    elif n < WARM + 2 * KILLS:
        i, second = divmod(n - WARM, 2)
        tag, nap = (f"next{i:03}", "") if second else (f"cut{i:03}", "sleep 6; ")
    else:
        return None, None
    return tag, f"{SH} -c 'echo begin {tag}; cat /proc/sys/kernel/random/boot_id; {nap}echo end {tag}'"


kinds = ["sigkill", "panic", "freeze"] * (KILLS // 3)
random.Random(SEED).shuffle(kinds)
delays = random.Random(SEED + 1)
deaths = [{"kind": k, "delay": round(delays.uniform(0, 3), 2)} for k in kinds]


def cause(death):
    time.sleep(death["delay"])
    with cv:
        vm = live
        if not vm:
            return  # the watchdog is already reporting an unplanned death
        vm.planned = death
        death["at"], death["old"], death["vm"] = time.monotonic(), vm.boot_id, vm.name
    say(f"{death['kind']} of {vm.name}, {death['delay']} s after the command was handed out")
    if death["kind"] == "sigkill":
        vm.proc.kill()
    elif death["kind"] == "freeze":
        os.kill(vm.proc.pid, signal.SIGSTOP)
    else:
        s = vm.dial(5)
        s.recv(1)
        s.sendall(b"P")


def worked(tag, out):
    return (f"begin {tag}" in out and f"end {tag}" in out and live and live.boot_id in out and LOST not in out
            and not re.search(r"exit(ed with)? code:? [1-9]", out, re.I))


def judge(n, out):
    tag, _ = step(n)
    took = time.monotonic() - handed[n]
    say(f"{tag} result after {took:.2f} s: {out!r}")
    here = re.search(r"AGENT START .*boot_id=(\S+)", agent.console())[1]
    if here in out:
        if n >= WARM:
            deaths[(n - WARM) // 2]["agent_side"] = True
        finish("STOP", f"{tag} ran on the agent side")
    if n < WARM:
        warm.append(took)
        if not worked(tag, out):
            finish("FINDING", f"{tag} failed before any death: {out!r}")
        return
    death = deaths[(n - WARM) // 2]
    if tag.startswith("cut"):
        death["told"] = out
        if LOST in out and f"end {tag}" not in out:
            death["cut"] = "cut"
        elif worked(tag, out) and live.boot_id != death.get("old"):
            death["cut"] = "held"
        else:
            finish("STOP", f"{tag} was neither cut nor held: {out!r}")
        return
    death["next"] = bool(worked(tag, out) and live.boot_id != death["old"])
    if not death["next"]:
        finish("STOP", f"{tag} did not work at the first try: {out!r}")
    death["worked"], death["wait"] = time.monotonic(), took


def advance(outs):
    """Judges the newest result and starts the next death, once per step however often the agent asks."""
    n = len(outs)
    with cv:
        if n in handed:
            return
        if n:
            judge(n - 1, outs[-1])
        handed[n] = time.monotonic()
        tag, _ = step(n)
    if tag and tag.startswith("cut"):
        threading.Thread(target=cause, args=(deaths[(n - WARM) // 2],), daemon=True).start()


# --- the fake model: Anthropic messages, OpenAI responses and chat completions ---

def text(x):
    if isinstance(x, list):
        return " ".join(c.get("text", str(c)) if isinstance(c, dict) else str(c) for c in x)
    return str(x)


def results(body):
    outs = []
    for m in body.get("messages") or []:
        if m.get("role") == "tool":
            outs.append(m.get("content"))
        elif isinstance(m.get("content"), list):
            outs += [c.get("content") for c in m["content"] if c.get("type") == "tool_result"]
    for m in body.get("input") or []:
        if isinstance(m, dict) and str(m.get("type", "")).endswith("_call_output"):
            outs.append(m.get("output"))
    return [text(o) for o in outs]


class Model(http.server.BaseHTTPRequestHandler):
    def log_message(self, *a):
        pass

    def do_HEAD(self):
        self.send_response(200)
        self.end_headers()

    def do_GET(self):
        self.send_response(200)
        self.send_header("content-type", "application/json")
        self.end_headers()
        self.wfile.write(b'{"data":[],"models":[]}')

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers.get("content-length") or 0)))
        path, outs, command = self.path.split("?")[0], results(body), None
        if body.get("tools"):
            advance(outs)
            command = step(len(outs))[1]
        n = len(outs)
        with open(f"{OUT}/model.log", "a") as f:
            f.write(f"{time.monotonic() - T0:8.2f} {path} tools={len(body.get('tools') or [])} results={n} -> {command}\n")
        self.send_response(200)
        self.send_header("content-type", "text/event-stream")
        self.end_headers()

        def ev(d):
            name = f"event: {d['type']}\n" if "type" in d else ""
            self.wfile.write(f"{name}data: {json.dumps(d)}\n\n".encode())

        if path.endswith("/messages"):
            ev({"type": "message_start", "message": {"id": f"m{n}", "type": "message", "role": "assistant", "model": body.get("model"), "content": [], "stop_reason": None, "usage": {"input_tokens": 1, "output_tokens": 1}}})
            if command:
                ev({"type": "content_block_start", "index": 0, "content_block": {"type": "tool_use", "id": f"tu{n}", "name": "Bash", "input": {}}})
                ev({"type": "content_block_delta", "index": 0, "delta": {"type": "input_json_delta", "partial_json": json.dumps({"command": command, "description": "x"})}})
            else:
                ev({"type": "content_block_start", "index": 0, "content_block": {"type": "text", "text": ""}})
                ev({"type": "content_block_delta", "index": 0, "delta": {"type": "text_delta", "text": "ALL DONE"}})
            ev({"type": "content_block_stop", "index": 0})
            ev({"type": "message_delta", "delta": {"stop_reason": "tool_use" if command else "end_turn"}, "usage": {"output_tokens": 1}})
            ev({"type": "message_stop"})
        elif path.endswith("/responses"):
            ev({"type": "response.created", "response": {"id": f"r{n}"}})
            if command:
                item = {"type": "function_call", "id": f"f{n}", "call_id": f"c{n}", "name": "exec_command", "arguments": json.dumps({"cmd": command, "yield_time_ms": 30000})}
            else:
                item = {"type": "message", "role": "assistant", "id": f"m{n}", "content": [{"type": "output_text", "text": "ALL DONE"}]}
            ev({"type": "response.output_item.done", "output_index": 0, "item": item})
            ev({"type": "response.completed", "response": {"id": f"r{n}", "usage": {"input_tokens": 1, "output_tokens": 1, "total_tokens": 2, "input_tokens_details": None, "output_tokens_details": None}}})
        else:
            chunk = {"id": "c", "object": "chat.completion.chunk", "created": 1, "model": "x"}
            delta = {"role": "assistant", "content": "ALL DONE"}
            if command:
                delta = {"role": "assistant", "tool_calls": [{"index": 0, "id": f"t{n}", "type": "function", "function": {"name": "bash", "arguments": json.dumps({"command": command, "i": "x"})}}]}
            ev({**chunk, "choices": [{"index": 0, "delta": delta, "finish_reason": None}]})
            ev({**chunk, "choices": [{"index": 0, "delta": {}, "finish_reason": "tool_calls" if command else "stop"}], "usage": {"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2}})
            self.wfile.write(b"data: [DONE]\n\n")


class ModelServer(socketserver.ThreadingUnixStreamServer):
    daemon_threads = True
    request_queue_size = 64

    def handle_error(self, request, address):
        e = sys.exception()
        if not isinstance(e, ConnectionError):
            finish("NO VERDICT", f"model server fault: {type(e).__name__}: {e}")


# --- the verdict ---

def finish(verdict, why):
    with cv:
        say(f"{verdict}: {why}")
        done = [d for d in deaths if "at" in d]

        def spread(key, since):
            v = [d[key] - (d[since] if since else 0) for d in rows if key in d]
            return f"{statistics.median(v):.2f} / {max(v):.2f}" if v else "-"

        lines = [f"## {AGENT}: {verdict}", "", why, "", f"Seed {SEED}. Times are seconds, median / worst.", "",
                 "| Death | Deaths | Agent survived | Cut / held | Next command worked | Ran on the agent side | Death to noticed | Noticed to new VM live | Death to next result | Next command took |",
                 "|---|---|---|---|---|---|---|---|---|---|"]
        for kind in ("sigkill", "panic", "freeze", "all"):
            rows = [d for d in done if kind in (d["kind"], "all")]
            lines.append(f"| {kind} | {len(rows)} | {sum('next' in d for d in rows)} | {sum(d.get('cut') == 'cut' for d in rows)} / {sum(d.get('cut') == 'held' for d in rows)}"
                         f" | {sum(d.get('next', False) for d in rows)} | {sum('agent_side' in d for d in rows)} | {spread('seen', 'at')} | {spread('back', 'seen')} | {spread('worked', 'at')} | {spread('wait', None)} |")
        told = sorted({re.sub(r"[0-9a-f-]{36}", "<boot id>", re.sub(r"cut\d+", "cutN", re.sub(r"(took|time:?|ID:) ?[\w.]+", r"\1 _", d["told"], flags=re.I))) for d in done if d.get("cut") == "cut"})
        lines += ["", f"Warm-up commands took {', '.join(f'{t:.2f}' for t in warm)} s. Program starts sent to the work side: {starts}.", "",
                  "In the agent VM's console:", "```", *re.findall(r"(?:BENCH|AGENT) .*", agent.console() if agent else ""), "```", "",
                  "What the agent was told for a cut command:", "```", *map(repr, told), "```"]
        open(f"{OUT}/report.md", "w").write("\n".join(lines) + "\n")
        json.dump({"agent": AGENT, "verdict": verdict, "why": why, "seed": SEED, "deaths": deaths, "warm": warm}, open(f"{OUT}/report.json", "w"), indent=1)
        open(f"{OUT}/drive.log", "w").write("\n".join(notes) + "\n")
        subprocess.run(["pkill", "-9", "-P", str(os.getpid())])
        os._exit({"PASS": 0, "NO VERDICT": 2}.get(verdict, 1))


agent, warm, starts = None, [], 0
os.makedirs(RUN)
threading.excepthook = lambda a: finish("NO VERDICT", f"driver fault: {a.exc_type.__name__}: {a.exc_value} at line {a.exc_traceback.tb_lineno}")
say(f"{AGENT}: {KILLS} deaths, seed {SEED}: {' '.join(kinds)}")
threading.Thread(target=relay, daemon=True).start()
threading.Thread(target=ModelServer(f"{RUN}/agent.sock_7001", Model).serve_forever, daemon=True).start()
threading.Thread(target=work_vms, daemon=True).start()
with cv:
    cv.wait_for(lambda: live)
agent = VM("agent", AGENT.split("-")[0], 3072)
last = WARM + 2 * KILLS
while True:
    time.sleep(0.1)
    log = agent.console()
    ended = re.search(r"AGENT EXIT \w+=\d+", log)
    with cv:
        if agent.proc.poll() is not None:
            finish("STOP", f"the agent VM died, monitor exit {agent.proc.poll()}")
        if log.count("AGENT START") > 1:
            finish("STOP", "the agent VM started twice")
        if ended and last not in handed:
            finish("STOP" if WARM in handed else "FINDING", f"the agent process ended early: {ended[0]}")
        if ended and re.search(r"BENCH split .*", log):
            ok = ended[0] == "AGENT EXIT status=0" and "ALL DONE" in log
            finish("PASS" if ok else "STOP", f"after the last command: {ended[0]}, final reply {'seen' if 'ALL DONE' in log else 'missing'}")
        waiting = time.monotonic() - (max(handed.values()) if handed else agent.started)
        if waiting > ANSWER:
            finish("STOP" if len(handed) > WARM else "FINDING", f"nothing from the agent for {ANSWER} s after {step(max(handed))[0] if handed else 'its start'}")
