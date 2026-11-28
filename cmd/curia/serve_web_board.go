package main

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/ZachFara/curia/internal/model"
)

func init() {
	registerWebScreen(webScreen{
		Name: "board", Path: "/board", Title: "Board", Order: 30, Tmpl: webTmpl("board"),
		Page: webBoard, Panels: map[string]webData{"main": webBoard},
	})
}

type servewebColumn struct {
	Heading     string
	Count, More int
	Cards       []servewebCard
}

type servewebCard struct {
	ID, Title, Repo, Priority string
	BlockedBy                 string   // ids of the needs not done, "" when none
	Moves                     []string // the drop targets this card may go to (writes on)
}

func webBoard(w *serveWeb, c *webCtx) (any, error) {
	cards, err := taskCards(c.Ctx, w.Store, c.Now)
	var cols []servewebColumn
	for _, st := range []model.TaskStatus{model.TaskBacklog, model.TaskReady, model.TaskRunning, model.TaskNeedsDecision, model.TaskReview, model.TaskDone, model.TaskDropped} {
		col := servewebColumn{Heading: strings.ToUpper(strings.ReplaceAll(string(st), "_", " "))}
		for _, k := range cards {
			if k.Status != st {
				continue
			}
			if col.Count++; col.Count > servewebColumnCap {
				col.More++
				continue
			}
			pri := k.Task.Priority
			if pri == 0 {
				pri = model.PriorityNormal
			}
			card := servewebCard{ID: k.Task.ID, Title: servewebText(k.Task.Title, servewebTextLimit), Repo: servewebText(filepath.Base(k.Task.Repo), 40), Priority: fmt.Sprint(pri), BlockedBy: servewebText(strings.Join(k.WaitingOn, " "), 80)}
			if w.Write {
				card.Moves = servewebMovesFrom(st)
			}
			col.Cards = append(col.Cards, card)
		}
		cols = append(cols, col)
	}
	return cols, err
}
