# Getting skills to trigger without being called

Researched 2026-12-01 on Claude Code 2.1.334. Three sources:
- A subagent read the official docs.
- A second subagent searched community write-ups and GitHub issues. Several of those pages returned 403, so some items rest on search snippets only; they are marked *(snippet)*.
- I counted Skill calls in the owner's own transcripts from the last 14 days. Only counts were taken; no transcript content is kept here.

Nothing was installed or changed.

## What we see on this Mac

There are 548 main-session transcripts from the last 14 days (`~/.claude/projects/*/*.jsonl`).

| Case | Sessions | Loaded the skill |
| --- | --- | --- |
| Ran `taskapp` (the cairn skill says to load it first) | 12 | 4 before the first `taskapp`, 1 after, 7 never |
| Called `request_decision` | 4 | 2 loaded `curia-decisions` |
| Edited HTML/CSS/JSX | 7 | 2 loaded `design-taste-frontend` |
| Large sessions (30+ tool calls) | 19 | 13 loaded at least one skill |

Every model-loaded skill counted here: 54 calls over 14 days. The most common were `superpowers:brainstorming` (10), `cairn` (9) and `computer-use` (5).

About 75 skills are listed in each session:
- 7 are the owner's own: cairn, the five curia skills, and design-taste-frontend.
- The rest come from plugins: superpowers, ponytail, feature-dev, code-review, code-simplifier, security-guidance, caveman, plus the bundled anthropic-skills.

`skillOverrides` is empty, and no listing budget is set.

## How triggering works

From the docs:
- https://code.claude.com/docs/en/skills.md
- https://code.claude.com/docs/en/hooks.md
- https://platform.claude.com/docs/en/agents-and-tools/agent-skills/best-practices

1. **The listing is all Claude sees.** Each skill's name and `description` (plus `when_to_use`) is always in context. The SKILL.md body loads only when the skill is invoked. There is no documented scoring rule or threshold.
2. **The listing has a budget, and it cuts silently.** It is 1% of the context window. Classmethod measured about 2,000 characters on a 200K model; other blogs say 2%. Each entry is capped at 1,536 characters.
   - Over budget, Claude Code drops whole descriptions, starting with the least-invoked skills. Names stay.
   - A skill that is rarely used loses its description, so it gets used even less.
   - Settings that change this: `skillListingBudgetFraction` (e.g. `0.02`), `SLASH_COMMAND_TOOL_CHAR_BUDGET`, `skillListingMaxDescChars`, and `skillOverrides` (`"name-only"` per skill).
   - `/doctor` shows the listing cost, `/skill-doctor` lists unused skills, and `--debug` warns when the listing is over budget.
   - GitHub #59921 (closed as a duplicate of #56710) saw 63 user skills plus 90 plugin skills lose 36 descriptions. Lengthening one description removed an unrelated skill's description.
3. **Frontmatter fields that matter:**
   - `description`: put the main use first and use the words people actually type.
   - `when_to_use`: extra trigger phrases.
   - `paths`: globs; the skill activates when matching files are touched.
   - `disable-model-invocation`: manual only.
   - `user-invocable: false`: hidden from the `/` menu.
   - Malformed YAML loads the skill with empty metadata, so it never matches.
4. **Mid-session:**
   - Skills in subdirectories load the first time Claude reads or edits a file there.
   - After compaction, each skill that was already invoked is re-attached, up to 5K tokens each and 25K in total.
   - Claude does not re-read SKILL.md on later turns.
5. **The docs' own advice:** for a rule that must hold, use a hook, not a skill. Hooks can add context through `additionalContext` on SessionStart, UserPromptSubmit, PreToolUse and PostToolUse. Write that context as facts, not orders, or it can trip prompt-injection defenses.

## What measurably helps

| Technique | Result | Strength |
| --- | --- | --- |
| SessionStart hook that injects a "use your skills" meta-skill (superpowers) | Firing went from 15% to 62%. Near-miss prompts: 0 of 972 in every setup. | *(snippet)*, Towards Data Science, method unseen |
| UserPromptSubmit "forced eval" (the model writes YES/NO per skill before acting) | 84% (42 of 50) | Scott Spence, Haiku 4.5 through the API, 50 runs. He later found the real binary behaves differently. |
| UserPromptSubmit hook where a second model picks skills | 80%, about $0.0004 per prompt | Same study |
| Hook that just says "check your skills" | 20% | Same study |
| "BLOCKING REQUIREMENT" in CLAUDE.md | Still ignored | *(snippet)*, #19308 and #30387 |
| Keyword and path rules file plus a hook that suggests skills (diet103 showcase, `skill-rules.json`) | No numbers | Pattern only |

Reading:
- Model-side matching tops out at around 60–85%, even with help.
- On near-misses, where the prompt doesn't use the skill's words, nothing worked.
- The reliable trigger is the *action*, not the prompt. Running `taskapp`, calling `request_decision` and editing a `.css` file are all exact, observable events.

## Options for us, cheapest first

1. **Free up the listing.**
   - Run `/doctor` to see whether our skills' descriptions are being dropped. With about 75 skills and the least-invoked dropped first, the cairn and curia skills are at risk.
   - If they are, set the plugin skills we never use to `"name-only"` in `skillOverrides`, or raise `skillListingBudgetFraction`. Candidates with no calls in 14 days: cowork-plugin-management, caveman, docx, pptx and xlsx, among others.
   - This is a setting on the owner's machine; the owner decides.
2. **Shorten our own descriptions.** Put the trigger first and keep each under about 250 characters. design-taste-frontend is 972 characters, and cairn is 420.
3. **Trigger on actions, from Curia's hooks.** Curia already runs SessionStart and UserPromptSubmit hooks in every session. A PreToolUse rule could add a one-line fact when an action matches and the skill hasn't been loaded yet. For example: a Bash command running `taskapp` → "The cairn skill covers taskapp". This is deterministic, so it also catches the near-misses that prompt matching never will.
4. **`paths` in frontmatter** for skills tied to file types, such as design-taste-frontend on `*.html` and `*.css`. *(snippet)* #90004 says path-conditional skills never activate in auto mode, which the owner uses, so test it first.
5. **Move must-hold rules out of skills.** Put them in MCP server instructions, CLAUDE.md or hooks. Curia's decision rules already sit in the MCP instructions, and those produced 26 tickets before the skill existed (`docs/experiments/2026-11-30-skill-uptake.md`).

Not done: the controlled trial in the uptake experiment, which compares the same prompts with and without the skill. It is still the only way to put a number on any of the options above.
