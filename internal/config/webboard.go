package config

import (
	"fmt"
	"slices"
	"strings"
)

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

// WebPalettes are the color palettes themes.css defines; curia is the default.
var WebPalettes = []string{"curia", "solarized", "github", "one", "gruvbox", "catppuccin", "tokyonight", "rosepine", "dracula"}

// Web groups the web page's own settings.
type Web struct {
	Board   WebBoard `toml:"board"`
	Theme   string   `toml:"theme"`   // "system" (default), "light" or "dark"
	Palette string   `toml:"palette"` // one of WebPalettes
}

func defaultWeb() Web {
	return Web{Theme: "system", Palette: "curia", Board: WebBoard{Repo: true, Session: true, BlockedBy: true, Cost: true, Time: true, Points: true}}
}

func (w Web) validate() error {
	if w.Theme != "system" && w.Theme != "light" && w.Theme != "dark" {
		return fmt.Errorf("web.theme must be system, light or dark, got %q", w.Theme)
	}
	if !slices.Contains(WebPalettes, w.Palette) {
		return fmt.Errorf("web.palette must be one of %s, got %q", strings.Join(WebPalettes, ", "), w.Palette)
	}
	return nil
}
