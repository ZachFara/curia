package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

type heldFake struct {
	rows []HeldRow
	acts []string
}

func (f *heldFake) List(context.Context) ([]HeldRow, error) { return f.rows, nil }
func (f *heldFake) Send(_ context.Context, id string) (string, error) {
	f.acts = append(f.acts, "send "+id)
	return id + " sent", nil
}

func (f *heldFake) Cancel(_ context.Context, id string) (string, error) {
	f.acts = append(f.acts, "cancel "+id)
	return id + " canceled", nil
}

func heldStart(f *heldFake, readOnly string) *skillsDrive {
	d := &skillsDrive{now: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)}
	m := NewHeld(f, func() time.Time { return d.now }, readOnly)
	d.m, _ = m.Update(tea.WindowSizeMsg{Width: 80, Height: 20})
	d.pump(m.Init())
	return d
}

func heldRows() []HeldRow {
	return []HeldRow{{ID: "M-1", Target: "curia@main", Text: "run the tests\x1b[31m", Why: "you addressed it"}, {ID: "M-2", Target: "cairn@x", Text: "hello", Why: "no route was suggested; check the target"}}
}

func TestHeldListSendAfterConfirmAndCancel(t *testing.T) {
	f := &heldFake{rows: heldRows()}
	d := heldStart(f, "")
	v := d.m.View()
	if !strings.Contains(v, "M-1  to curia@main  (you addressed it)") || !strings.Contains(v, "run the tests") || strings.Contains(v, "\x1b") {
		t.Fatalf("view:\n%s", v)
	}
	d.key("s")
	if len(f.acts) != 0 || !strings.Contains(d.m.View(), "y sends M-1") {
		t.Fatalf("acted before y: %v\n%s", f.acts, d.m.View())
	}
	d.key("y")
	d.key("j")
	d.key("c") // cancel needs no confirmation
	if strings.Join(f.acts, ";") != "send M-1;cancel M-2" {
		t.Errorf("acts = %v", f.acts)
	}
}

func TestHeldReadOnlyRefusesSend(t *testing.T) {
	f := &heldFake{rows: heldRows()}
	d := heldStart(f, "CLAUDECODE is set")
	d.key("s")
	d.key("y")
	if v := d.m.View(); len(f.acts) != 0 || !strings.Contains(v, "CLAUDECODE is set") {
		t.Errorf("acts %v:\n%s", f.acts, v)
	}
}
