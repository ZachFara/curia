# What agentic coding tools show their users

Researched 2026-12-01 by two subagents reading public docs and search results. Many figures come from search summaries rather than full pages and are marked *(verify)*. Found nothing solid on Codex cloud, Jules, Amp, OpenHands, Warp, Replit, Conductor or Terragon. Not covered: Helicone, AgentOps, Braintrust, Weave, Laminar, Logfire, Phoenix, Swarmia, LinearB, Span.

## Coding agent products

| Product | What it shows | Leads to action? |
| --- | --- | --- |
| Claude Code analytics ([docs](https://code.claude.com/docs/en/analytics)) | Accept rate, lines accepted, PRs with Claude Code, a leaderboard, spend | Mostly vanity |
| Claude Code OpenTelemetry ([docs](https://code.claude.com/docs/en/monitoring-usage)) | Cost and tokens per skill, plugin, MCP tool, sub-agent and effort; `tool_result` with `error_type` and `decision_source`; `active_time` split into user and CLI | Raw material. Ranking skills and MCP tools by cost and failures is possible, but nobody ships that view. |
| Community Grafana stacks ([claude-code-otel](https://github.com/ColeMurray/claude-code-otel), [25255](https://grafana.com/grafana/dashboards/25255)) | Tool frequency, success rate, time per tool, errors per model, live event log | Slow or failing tools |
| ccusage ([npm](https://npmjs.com/package/ccusage)) | Cost per day, session and 5-hour block; live burn rate | Burn warning only |
| Sniffly ([repo](https://github.com/chiphuyen/sniffly)) | Errors by type ("where Claude makes mistakes"), shareable dashboards | Error breakdown |
| OpenLIT sessions ([docs](https://docs.openlit.io/latest/openlit/coding-agents/sessions.md)) | Session table with an **Outcome** column; drill-in with Chat, AI analysis, Timeline and Graph | Outcome per session |
| Devin Session Insights ([docs](https://docs.devin.ai/product-guides/session-insights)) | Session size XS–XL (L and XL flagged unhealthy); colored issue timeline; **Actionable Feedback** (a rewritten prompt with a "Start new session" button, plus suggested setup and repo changes); **Knowledge Usage** (helpful vs misleading memory items, each editable) | The strongest of the set |
| Cursor team analytics ([docs](https://docs.grok.com/build/agents-window/account/teams/analytics), host unclear) | AI share of committed code, edits by file type, a 365-day usage heatmap, AI share per repo, cloud agent PRs opened vs merged, **Conversation Insights** (sessions classed by category, work type and complexity) | What agents are used for, not just how much |
| GitHub Copilot ([metrics](https://docs.github.com/en/copilot/concepts/copilot-usage-metrics/copilot-metrics), [sessions](https://docs.github.com/en/copilot/how-tos/use-copilot-agents/coding-agent/track-copilot-sessions)) | Adoption cohorts against PR output and time to merge; gaps in code-review coverage; each commit links to its session log | Provenance and review gaps |
| Factory Agent Effectiveness ([docs](https://docs.factory.com/agent-effectiveness/dashboard)) | Cycle time against agent spend; sessions classed by intent against planned allocation; session → issue → PR attribution | A mid-quarter drift check |
| Augment, Windsurf | Active users, lines, messages, AI share of code | Vanity |

## Agent monitoring tools

- **Langfuse Graph** ([docs](https://langfuse.com/docs/observability/features/agent-graphs)). Builds a run's step graph from span timing. It can show an aggregated graph or the run as it happened. Retries, loops and fan-out show up as shapes.
- **LangSmith Insights** ([docs](https://docs.langchain.com/langsmith/insights)). An LLM clusters traces into usage patterns and failure modes.
- **Datadog agent flow** ([blog](https://datadoghq.com/blog/monitor-ai-agents)). Shows the steps, handoffs, retries and errors of a multi-agent run.
- **Loop detection is weak everywhere.** Tools flag latency and token outliers, not repeated tool-call sequences ([arXiv 2511.10650](https://arxiv.org/html/2511.10650v1)).

## Metrics and research

- **DX AI Measurement Framework** ([site](https://getdx.com/ai-measurement-framework/)). Measures utilization, impact (time saved per week) and cost (an "AI hourly rate"). It warns that code volume is easy to game.
- **Faros "AI Productivity Paradox" 2025** ([blog](https://www.faros.ai/blog/ai-productivity-paradox-report-2025)) *(verify)*. More tasks and PRs, flat delivery. Review time +91%, PR size +154%.
- **GitClear** ([report](https://www.gitclear.com/write_only_mode_ai_research)). Churn means code rewritten within about two weeks. Duplicated blocks are rising.
- **DORA 2025** ([report](https://research.google/pubs/dora-2025-state-of-ai-assisted-software-development-report/)). AI raises throughput, but delivery is less stable: more failed changes and rework.
- **Anthropic, measuring agent autonomy** (Feb 2026, [post](https://www.anthropic.com/research/measuring-agent-autonomy)) *(verify)*. Experienced users auto-approve more but interrupt more. On hard tasks, Claude asks for clarification about twice as often as people interrupt it. The longest turns grew past 45 minutes.
- **METR RCT** (Jul 2025, [post](https://metr.org/blog/2025-07-10-early-2025-ai-experienced-os-dev-study/)). Developers were 19% slower with AI but believed they were 20% faster. Time moved to prompting, waiting and reviewing.
- **AIDev dataset** ([arXiv 2602.09185](https://arxiv.org/html/2602.09185v1)), 932k agent PRs. Agent PRs merge less often than human PRs, and more review lowers their merge odds.
- **Common thread:** output goes up and the bottleneck moves to the human (review, approval, rework).

## What nobody shows (Curia's opening)

1. **The human as the bottleneck.** No tool shows agents blocked on the person, how many are waiting right now, or how long they wait. Claude Code's `active_time` only hints at it.
2. **Permission prompt analytics.** No tool turns repeated approvals into a suggested allow rule.
3. **Error clusters turned into fixes.** No tool clusters a failure that repeats across sessions and proposes a CLAUDE.md line, a hook or a test.
4. **Cost per merged outcome and rework.** Nothing shows cost per merged PR, the cost of abandoned work, or agent code rewritten soon after merging.
5. **The fleet.** No tool shows parallel agents, file collisions, merge conflicts or queue depth.
6. **Loop and stuck detection across sessions, live.**

Curia already records the data for points 1 to 4 and 6: hook events with commands and failures, permission events, decision wait times, reviews, PR phases and cost samples. It is the only tool with point 5.
