package config

import (
	"fmt"
	"time"
)

// PRWatch is P1's setting: the monitor watches each task's pull request and messages its agent on a
// failed check, a new review comment or a conflict. A repository file may only turn it off or
// lengthen the interval.
type PRWatch struct {
	Enabled  bool          `toml:"enabled"`
	Interval time.Duration `toml:"interval"`
}

func defaultPRWatch() PRWatch { return PRWatch{Interval: 2 * time.Minute} }

func (p PRWatch) validate() error {
	if p.Interval < time.Minute || p.Interval > 24*time.Hour {
		return fmt.Errorf("pr_watch.interval must be between 1m and 24h, got %v", p.Interval)
	}
	return nil
}
