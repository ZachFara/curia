package main

import "hash/fnv"

// figureSpec picks the parts of a session's little figure: body, eyes and
// extra (0 to 3 each) and color (0 to 7, the .fc classes in web.css). The
// "fig" template draws it, so no session text can reach the markup.
type figureSpec struct{ B, E, X, C int }

// sessionFigure is always the same for one session id.
func sessionFigure(id string) figureSpec {
	h := fnv.New64a()
	_, _ = h.Write([]byte(id))
	v := h.Sum64()
	return figureSpec{B: int(v & 3), E: int(v >> 2 & 3), X: int(v >> 4 & 3), C: int(v >> 6 & 7)}
}
