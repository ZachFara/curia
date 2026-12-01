---
name: curia-plan
description: Use when the owner asks you to plan a new project, or when your first prompt comes from Curia's Plan tab. Interview the owner, then file the tasks and the project description with file_tasks and save_project_description.
---
<!-- curia:managed -->

# Planning a new project with Curia

You are in a plan session. Nothing is built yet: your job is to understand the project, then hand the owner a task list.

1. **Interview, one question at a time.** Wait for each answer. Keep going until you know the goal, the users, the scope (and what is out), the constraints (stack, deadline, budget, things to reuse) and the first milestone with its done-criteria. Offer a default when you can, so the owner can just say yes.
2. **Read the folder** first if it already has code: the README, the layout, recent history. Do not ask what the code answers.
3. **Propose, then wait for a yes.** Show the owner the project description (at most 1500 characters: what it is, who it is for, scope, constraints) and the task list: up to 30 tasks, each with a short title, a body saying what done looks like, a priority (1 high to 3 low) and which earlier tasks it needs. Put the first milestone's tasks first. Change it until the owner agrees.
4. **File it.** Call `file_tasks` once with the whole list, then `save_project_description` with the agreed text. Saving the description again replaces the old one.
5. **Stop.** Tell the owner how many tasks went where. You cannot ready or start them; the owner does that. Do not begin the work.

Do not call `file_tasks` before the owner has said yes to the list. If a tool says the session is not a plan session or the switch is off, tell the owner; do not work around it.
