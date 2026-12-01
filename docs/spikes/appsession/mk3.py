import json, os
h = os.path.abspath("hooklog.sh")
ev = ["SessionStart", "UserPromptSubmit", "PreToolUse", "PostToolUse", "Stop", "SubagentStop", "SessionEnd"]
json.dump({"hooks": {e: [{"hooks": [{"type": "command", "command": h}]}] for e in ev}}, open("hooks-settings.json", "w"), indent=1)
json.dump([[1, {"type": "user", "message": {"role": "user", "content": "Use the Agent tool (subagent) to ask a subagent to reply with the word PONG, then run `touch H.txt` with Bash, then say FIN."}}], [45, None]], open("t3.json", "w"))
