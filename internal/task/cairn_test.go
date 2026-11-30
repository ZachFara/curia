package task

import (
	"slices"
	"strings"
	"testing"

	"github.com/ZachFara/curia/internal/model"
)

func TestParseCairnList(t *testing.T) {
	keys, err := ParseCairnList([]byte(`[{"key":"MIT-1","labels":["For AI"]},{"key":"MIT-2","labels":["By AI"]},
	 {"key":"bad key","labels":["For AI"]},{"key":"MIT-3","labels":["x","For AI"]},{"key":"MIT-1","labels":["For AI"]}]`))
	if err != nil || !slices.Equal(keys, []string{"MIT-1", "MIT-3"}) {
		t.Fatalf("keys = %v, err = %v: want MIT-1 and MIT-3 (For AI only, valid key, once)", keys, err)
	}
	for _, bad := range []string{``, `{}`, `[1]`, `not json`, "[" + strings.Repeat(`{"key":"MIT-1"},`, CairnMaxIssues+1) + `{}]`} {
		if _, err := ParseCairnList([]byte(bad)); err == nil {
			t.Errorf("ParseCairnList(%.30q) accepted", bad)
		}
	}
	if _, err := ParseCairnList(make([]byte, CairnMaxOutput+1)); err == nil {
		t.Error("an output over the cap was accepted")
	}
}

func TestParseCairnIssueAndMap(t *testing.T) {
	is, err := ParseCairnIssue([]byte(`{"id":381,"key":"MIT-381","title":"Sync\u001b[31m work","description":"brief\u0007 text","priority":2,"labels":["For AI","By AI","Odd Label!"]}`))
	if err != nil || is.ID != 381 || is.Key != "MIT-381" {
		t.Fatalf("issue = %+v, err = %v", is, err)
	}
	f, reason := CairnMap(is)
	if reason != "" || f.SourceRef != "MIT-381" || f.Title != "Sync work" || f.Priority != 1 {
		t.Fatalf("fields = %+v, reason %q", f, reason)
	}
	if !strings.HasPrefix(f.Body, "Cairn MIT-381\n\nbrief text") || strings.ContainsRune(f.Body, 7) {
		t.Errorf("body = %q", f.Body)
	}
	if !slices.Equal(f.Tags, []string{"for-ai", "by-ai", "odd-label"}) {
		t.Errorf("tags = %v", f.Tags)
	}
}

func TestCairnMapRefusesAndBounds(t *testing.T) {
	is := CairnIssue{Key: "MIT-1", Title: "  "}
	if _, reason := CairnMap(is); reason == "" {
		t.Error("an empty title was mapped")
	}
	is.Title, is.Key = "t", "../x"
	if _, reason := CairnMap(is); reason == "" {
		t.Error("a malformed key was mapped")
	}
	big := CairnIssue{Key: "MIT-9", Title: "t", Description: strings.Repeat("x", MaxBody*2), Priority: 9}
	if f, reason := CairnMap(big); reason != "" || len(f.Body) > MaxBody || f.Priority != 2 {
		t.Errorf("big: priority %d, body %d bytes, reason %q", f.Priority, len(f.Body), reason)
	}
}

func TestParseCairnBlocksAndNeeds(t *testing.T) {
	b, err := ParseCairnBlocks([]byte(`[{"from":26,"kind":"blocks","to":21},{"from":21,"kind":"related","to":22},{"from":21,"kind":"blocks","to":22}]`))
	if err != nil || len(b) != 2 {
		t.Fatalf("blocks = %v, err = %v", b, err)
	}
	issues := []CairnIssue{{ID: 21, Key: "MIT-21"}, {ID: 22, Key: "MIT-22"}}
	got := CairnNeeds(issues, b)
	if !slices.Equal(got["MIT-22"], []string{"MIT-21"}) || len(got["MIT-21"]) != 0 {
		t.Errorf("needs = %v: only the edge inside the set counts (26 is not imported)", got)
	}
}

func TestCairnStored(t *testing.T) {
	for st, want := range map[string]model.TaskStatus{
		"Backlog": model.TaskBacklog, "Inbox": model.TaskBacklog, "Someday": model.TaskBacklog, "Consideration": model.TaskBacklog, "Todo": model.TaskBacklog,
		"Next": model.TaskReady, "Reminder": model.TaskReady, "In Progress": model.TaskReady, "Delegated": model.TaskReady, "In Review": model.TaskReady,
		"Done": model.TaskDone, "Canceled": model.TaskDropped, "Duplicate": model.TaskDropped, "": "", "Mystery": "",
	} {
		if got := (CairnIssue{Status: st}).Stored(); got != want {
			t.Errorf("Cairn %q maps to %q, want %q", st, got, want)
		}
	}
	if got := (CairnIssue{Status: "In Progress", Archived: true}).Stored(); got != model.TaskDropped {
		t.Errorf("archived maps to %q, want dropped", got)
	}
}
