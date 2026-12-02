package main

import (
	"net/http"
	"strings"
	"testing"
)

func TestCodeSplitHasTwoPanesAndTheirStrips(t *testing.T) {
	f, cookie, _ := termTabsFix(t)
	body := f.do(http.MethodGet, "/code/s1", cookie, nil).body
	for _, want := range []string{
		`class="code" data-split`, `aria-label="Conversation tabs"`, `aria-label="Terminal tabs"`, `class="divider"`,
		`class="pane left"`, `class="pane right"`,
		`data-max="left" aria-pressed="false"`, `data-max="right" aria-pressed="false"`, // collapse state starts off
		`aria-label="Hide terminals"`, "data-termshow", `aria-label="Open another conversation"`, `data-info`, ">Show terminals</button>", ">Show conversation</button>",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	// the terminal tab is in the right pane, after the divider; the composer is in the left, before it
	_, right, _ := strings.Cut(body, `class="pane right"`)
	if !strings.Contains(right, `data-pane="%7"`) || !strings.Contains(right, "+ Terminal") {
		t.Error("terminal tab or + Terminal is not in the right pane")
	}
	if strings.Index(body, `id="sendform"`) > strings.Index(body, `class="divider"`) {
		t.Error("the composer is not in the left pane")
	}
}

func TestCodeSplitRightPaneStartsEmpty(t *testing.T) {
	f, cookie, _ := codeFix(t, true, "")
	body := f.do(http.MethodGet, "/code/s1", cookie, nil).body
	if !strings.Contains(body, "No terminal open.") || !strings.Contains(body, "+ Terminal") {
		t.Error("empty right pane lacks its note or + Terminal")
	}
}
