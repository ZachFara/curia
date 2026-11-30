package config

// WebBoard picks what each card of the web board shows ([web.board]).
type WebBoard struct {
	Repo      bool `toml:"repo"`
	Session   bool `toml:"session"`    // the agent session working on the task, with its state
	BlockedBy bool `toml:"blocked_by"` // the tasks it waits for
	Priority  bool `toml:"priority"`
	Cost      bool `toml:"cost"`   // dollars and tokens spent on the task
	Time      bool `toml:"time"`   // agent time over the last 30 days
	Review    bool `toml:"review"` // the newest review: status, tests and PR
	Points    bool `toml:"points"` // the story-point estimate
}

// Web groups the web page's own settings.
type Web struct {
	Board WebBoard `toml:"board"`
}

func defaultWeb() Web {
	return Web{Board: WebBoard{Repo: true, Session: true, BlockedBy: true, Cost: true, Time: true, Points: true}}
}
