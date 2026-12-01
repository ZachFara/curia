import sys, json
for l in open(sys.argv[1]):
    l = l.rstrip("\n")
    t, tag, rest = l[:7], l[8:9], l[10:]
    try: o = json.loads(rest)
    except Exception: print(l[:200]); continue
    ty = o.get("type"); st = o.get("subtype", "")
    c = o.get("message", {}).get("content") if isinstance(o.get("message"), dict) else o.get("message")
    if isinstance(c, list):
        c = " | ".join(x.get("type", "") + ":" + str(x.get("text") or json.dumps(x.get("input") or x.get("content") or "")[:90]) for x in c)
    print(t, tag, ty, st, (str(c) if c else str(o.get("result", o.get("hook_name", ""))))[:160])
