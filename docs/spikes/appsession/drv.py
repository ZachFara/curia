#!/usr/bin/env python3
"""Spike driver: run one claude stream-json process, feed scripted stdin lines at times, log every stdout line.
usage: drv.py LOG SCRIPT.json [claude args...]   SCRIPT = [[delay_s, <json obj or null=close stdin>], ...]
Counts as ONE claude run."""
import subprocess, sys, json, time, threading, os
log, script = sys.argv[1], json.load(open(sys.argv[2]))
extra = sys.argv[3:]
env = {k: v for k, v in os.environ.items() if k not in ("CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT")}
cmd = ["claude", "-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--model", "haiku"] + extra
p = subprocess.Popen(cmd, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True,
                     cwd=os.path.join(os.path.dirname(os.path.abspath(__file__)), "repo"), env=env)
t0 = time.time(); f = open(log, "w")
def w(tag, s): f.write(f"{time.time()-t0:7.2f} {tag} {s.rstrip()}\n"); f.flush()
def rd():
    for l in p.stdout: w("<", l)
th = threading.Thread(target=rd); th.start()
for d, obj in script:
    time.sleep(d)
    if obj is None: p.stdin.close(); w(">", "(stdin closed)"); continue
    s = json.dumps(obj); w(">", s); p.stdin.write(s + "\n"); p.stdin.flush()
try: p.wait(timeout=int(os.environ.get("DRV_TIMEOUT", "150")))
except subprocess.TimeoutExpired: p.kill(); w("!", "killed on timeout")
th.join(); w("!", f"exit {p.returncode}")
