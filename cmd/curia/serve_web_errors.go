package main

// webPlainError is the sentence a page shows for a failed action (without its
// final full stop) and the raw error behind it, which the page keeps under details.
func webPlainError(what string, err error) (plain, detail string) {
	return what + ".", servewebText(err.Error(), 300)
}
