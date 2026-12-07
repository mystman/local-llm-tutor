package server

import (
	_ "embed"
	"net/http"
)

// formHTML is the web form: one page that asks through /jobs.
//
//go:embed form.html
var formHTML []byte

// WithPage serves the web form at GET / and passes every other request to api.
// The form stays outside api on purpose: a browser sends no X-Tenant header
// when it loads a page, and the form holds no tenant's data. The form's own
// requests to /jobs carry the tenant from its Tenant field.
func WithPage(api http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(formHTML)
	})
	mux.Handle("/", api)
	return mux
}
