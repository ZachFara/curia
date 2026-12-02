package deliver

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// unknown remembers the panes whose unclassified screen was already logged,
// and where the screen text goes ("" keeps it out of files).
var unknown struct {
	sync.Mutex
	dir  string
	seen map[string]bool
}

// SetUnknownScreens sets the folder where the screen of a pane deliver cannot
// classify is saved, so it can become a fixture. "" turns saving off. It also
// forgets which panes were logged.
func SetUnknownScreens(dir string) {
	unknown.Lock()
	defer unknown.Unlock()
	unknown.dir, unknown.seen = dir, nil
}

// logUnknownScreen logs the screen of pane the first time it is not
// recognized and saves its text under the unknown-screens folder.
// shortcut: once per pane for the life of the process, so a second new layout
// in the same pane is not captured until the next restart.
func logUnknownScreen(log *slog.Logger, state promptState, id, pane, screen string, now time.Time) {
	unknown.Lock()
	defer unknown.Unlock()
	if state != promptUnknown || unknown.seen[pane] {
		return
	}
	if unknown.seen == nil {
		unknown.seen = map[string]bool{}
	}
	unknown.seen[pane] = true
	file := ""
	if unknown.dir != "" {
		name := strings.Map(func(r rune) rune {
			if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
				return r
			}
			return '_'
		}, pane)
		file = filepath.Join(unknown.dir, now.UTC().Format("20060102-150405")+"-"+name+".txt")
		if err := os.MkdirAll(unknown.dir, 0o700); err != nil {
			file = ""
		} else if err := os.WriteFile(file, []byte(screen), 0o600); err != nil {
			file = ""
		}
	}
	log.Warn("deliver: unknown screen; saved so it can become a fixture", "id", id, "pane", pane, "file", file)
}
