package config

// Policy says what a repository's .curia/config.toml may do to one key
// (spec F28, Ruling 156). It can only tighten.
type Policy int

// The policies, one per kind of tightening.
const (
	PolicyNone      Policy = iota // nothing: the repository file cannot change this key
	PolicyLower                   // a number or duration: only a lower value
	PolicyRaise                   // a number or duration: only a higher value
	PolicyFalse                   // a bool: only false
	PolicyTrue                    // a bool: only true
	PolicyRepoRules               // a list of rules that apply to that repository only (RepoActivityRules); never merged into the global Config
	PolicyLevel                   // off < backlog < ready: only a lower level
)

// keyPolicy is the compiled-in per-key table. A new key is a Config field,
// its default in Default() and ONE line here; TestEveryKeyHasAPolicy fails
// when the line is missing. A key with PolicyNone (or no line) cannot be
// changed by a repository. Keys for features that do not exist yet are
// added with their feature; any key not named by a ruling stays PolicyNone.
var keyPolicy = map[string]Policy{
	"db_path":                              PolicyNone,
	"log_path":                             PolicyNone,
	"context_max":                          PolicyNone,
	"default_context_max":                  PolicyNone,
	"context_warn_pct":                     PolicyNone,
	"context_crit_pct":                     PolicyNone,
	"stale_hide_after":                     PolicyNone,
	"assume_expiry":                        PolicyNone,
	"notify_bell":                          PolicyNone,
	"notify_macos":                         PolicyNone,
	"catch_chat_choices":                   PolicyTrue, // a repository may only turn it on
	"routing.auto_send":                    PolicyFalse,
	"routing.auto_threshold":               PolicyRaise,
	"routing.aliases":                      PolicyNone, // redirects text
	"key_dashboard":                        PolicyNone,
	"key_decisions":                        PolicyNone,
	"key_next":                             PolicyNone,
	"key_message":                          PolicyNone,
	"editor":                               PolicyNone, // an exec path (Ruling 107)
	"review.approve":                       PolicyNone,
	"review.remote":                        PolicyNone,
	"review.diff_tool":                     PolicyNone, // an exec path
	"review.pinned_skills":                 PolicyNone,
	"review.auto_skills":                   PolicyNone, // a repository must not switch off the skills the user requires
	"review.auto_repos":                    PolicyNone,
	"ntfy.url":                             PolicyNone,
	"ntfy.quiet":                           PolicyNone,
	"ntfy.devices":                         PolicyNone,
	"serve.listen":                         PolicyNone,
	"serve.public_url":                     PolicyNone,
	"restore.max_age":                      PolicyNone,
	"usage.cheaper_model":                  PolicyNone,
	"obsidian.dir":                         PolicyNone,
	"linear.url":                           PolicyNone,
	"linear.team":                          PolicyNone,
	"costlens.analyzer":                    PolicyNone, // an exec path
	"cairn.cli":                            PolicyNone, // an exec path
	"cairn.write_status":                   PolicyNone,
	"cairn.projects":                       PolicyNone, // repository paths
	"cairn.sync_every":                     PolicyNone,
	"cost.task_budget_default":             PolicyLower, // lower, if nonzero (F28; 0 = none counts as the loosest)
	"cost.budget_hard_stop":                PolicyTrue,  // set true only (F28)
	"activity.idle_cap":                    PolicyNone,
	"activity.task_types":                  PolicyNone,
	"activity.rules":                       PolicyRepoRules, // measurement only (F27, F28)
	"resources.enabled":                    PolicyNone,      // the spec's F28 table: nothing
	"resources.interval":                   PolicyNone,      // monitor.* and resources.*: a repository cannot change when Curia samples
	"monitor.autostart":                    PolicyNone,
	"agent.create_task":                    PolicyFalse,
	"agent.edit_task":                      PolicyFalse,
	"agent.plan":                           PolicyFalse,
	"agent.submit_review":                  PolicyFalse,
	"agent.mark_ready":                     PolicyFalse,
	"agent.spawn":                          PolicyFalse,
	"agent.pause":                          PolicyFalse,
	"agent.resume":                         PolicyFalse,
	"agent.clean":                          PolicyFalse,
	"agent.approve_merge":                  PolicyFalse,
	"agent.push":                           PolicyFalse,
	"agent.answer_ticket":                  PolicyFalse,
	"agent.repos":                          PolicyNone, // the loosening table lives in the user file only (decision 0046)
	"tasks.agent_filed.level":              PolicyLevel,
	"tasks.agent_filed.max_per_day":        PolicyLower,
	"serve.web":                            PolicyNone, // widens the network surface (F26)
	"serve.web_session":                    PolicyNone,
	"resources.max_containers_per_session": PolicyLower, // F19, Ruling 146: a repository may only tighten
	"resources.max_containers_total":       PolicyLower,
	"resources.docker_memory_refuse_pct":   PolicyLower,
	"resources.container_memory_mb":        PolicyLower, // 0 = none is the loosest
	"resources.container_cpus":             PolicyLower,
	"schedule.late_window":                 PolicyLower, // F28: lower the window
	"schedule.reset_grace":                 PolicyLower,
	"schedule.limited_pct":                 PolicyNone,
	"agent_retry.enabled":                  PolicyFalse,
	"agent_retry.max_per_session":          PolicyLower,
	"agent_retry.backoff":                  PolicyRaise,
	"web.palette":                          PolicyNone, "web.theme": PolicyNone, // display only
	"web.board.repo": PolicyNone, "web.board.session": PolicyNone, "web.board.blocked_by": PolicyNone, "web.board.priority": PolicyNone, // display only
	"web.board.cost": PolicyNone, "web.board.time": PolicyNone, "web.board.review": PolicyNone, "web.board.points": PolicyNone,
	"serve.web_code":               PolicyNone, // the Code screen shows transcript text and types into agents (decision 0048)
	"serve.web_terminal":           PolicyNone, // a shell in the browser: a repository can never turn it on (D-42)
	"serve.web_write":              PolicyNone, // lets a device token move tasks and type into agents (F26)
	"rc.launch":                    PolicyNone, // Remote Control is a reach extension (F21, F28)
	"mode.default":                 PolicyNone, // a repository can never raise a mode (F20)
	"mode.away_allow":              PolicyNone, // a list of allowed commands is a grant
	"mode.bypass_for":              PolicyNone,
	"away.prepare_wait":            PolicyNone,  // a repository cannot change how an away period starts
	"tasks.auto_spawn.enabled":     PolicyFalse, // F29, Ruling 159: a repository can turn it off, never on
	"tasks.auto_spawn.max_agents":  PolicyLower,
	"tasks.auto_spawn.max_per_day": PolicyLower,
	"tasks.auto_spawn.interval":    PolicyRaise, // lengthen only
	"pr_watch.enabled":             PolicyFalse, // P1: a repository can turn it off, never on
	"pr_watch.interval":            PolicyRaise,
}
