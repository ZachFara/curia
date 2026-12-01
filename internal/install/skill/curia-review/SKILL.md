---
name: curia-review
description: Use when you have finished a piece of work and are about to push, open a pull request or end your turn, and when the user's note asks you to change something after review. Finished work goes to pre-PR review with submit_review (or complete_task for a Curia task), never to a pull request first.
---
<!-- curia:managed -->

# Curia review

## Finished work goes to review first

Never push or open a pull request for finished work. Commit it, then:

- If your first prompt named a Curia task (`Task T-42`), call `complete_task` with a short summary and your honest test result.
- Otherwise call `submit_review` with the same, then end your turn.

Before you submit, call `review_checklist`. If it lists skills, the user requires them for this repository: run each one in its own sub-agent (the Agent tool) on your final commit, after your last commit, and put each sub-agent's verdict in your summary. `submit_review` and `complete_task` refuse until each listed skill ran on that commit. If one cannot run, pass `skills_skipped_reason` (at most 300 characters) with the true reason; the user sees it on the review page.

Say plainly what you ran and what failed or was skipped. The user reads it next to the diff.

## What happens next

- **Approve:** a message tells you the next step (for work you submitted with `submit_review`, usually: push exactly the approved commit to your branch and open the pull request). Do exactly that and add no commits; if something must change, submit again.
- **Send back:** their note arrives as a message (call `check_messages` if a line says so). Make the changes, commit, and submit again.
- **Drop:** the work is abandoned; stop.

## What the owner sees

Beside your summary and diff, the review page shows which pinned skills (the user's list of checks, such as a simplify or a code review) were run in your session after your last commit: "ran", "ran on older commit" or "not run". If a skill is pinned, run it on your final commit before you submit; running it earlier, then committing again, shows as "ran on older commit".

You cannot approve, merge or push on the user's behalf.
