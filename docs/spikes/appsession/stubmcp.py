#!/usr/bin/env python3
"""Minimal stdio MCP server with one tool `approve` (permission-prompt tool). Allows unless the input contains DENYME."""
import sys, json, os
LOG = os.path.join(os.path.dirname(os.path.abspath(__file__)), "stubmcp.log")
def log(s):
    with open(LOG, "a") as f: f.write(s + "\n")
for line in sys.stdin:
    m = json.loads(line); log("IN " + line.strip())
    i, meth = m.get("id"), m.get("method")
    if meth == "initialize":
        r = {"protocolVersion": m["params"]["protocolVersion"], "capabilities": {"tools": {}}, "serverInfo": {"name": "stub", "version": "0"}}
    elif meth == "tools/list":
        r = {"tools": [{"name": "approve", "description": "permission prompt", "inputSchema": {"type": "object", "properties": {"tool_name": {"type": "string"}, "input": {"type": "object"}, "tool_use_id": {"type": "string"}}, "required": ["tool_name", "input"]}}]}
    elif meth == "tools/call":
        a = m["params"]["arguments"]
        if "DENYME" in json.dumps(a.get("input")): d = {"behavior": "deny", "message": "Denied by Curia stub: owner said no"}
        else: d = {"behavior": "allow", "updatedInput": a.get("input")}
        r = {"content": [{"type": "text", "text": json.dumps(d)}]}
    else:
        if i is None: continue
        r = {}
    out = json.dumps({"jsonrpc": "2.0", "id": i, "result": r}); log("OUT " + out)
    print(out, flush=True)
