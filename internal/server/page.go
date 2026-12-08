package server

import (
	_ "embed"
	"net/http"
)

// formHTML is the web form: one page that asks through /jobs.
//
//go:embed form.html
var formHTML []byte

// SignIn is what the web form needs to sign a user in: the identity
// provider's issuer URL, where the page finds the provider's endpoints, and
// the form's client ID. The zero value means sign-in is off.
type SignIn struct {
	Issuer   string `json:"issuer"`
	ClientID string `json:"client_id"`
}

// WithPage serves the web form at GET / and the sign-in settings at
// GET /auth-config, and passes every other request to api.
//
// Both stay outside api on purpose: a browser sends no X-Tenant header or
// token when it loads a page, and neither holds a tenant's data. The form's
// own requests to /jobs carry the tenant: from its Tenant field, or with
// sign-in on, in the token. /auth-config answers 404 when sign-in is off, and
// the form then shows the Tenant field.
func WithPage(api http.Handler, signIn SignIn) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(formHTML)
	})
	mux.HandleFunc("GET /auth-config", func(w http.ResponseWriter, r *http.Request) {
		if signIn == (SignIn{}) {
			writeError(w, http.StatusNotFound, "sign-in is off")
			return
		}
		writeJSON(w, http.StatusOK, signIn)
	})
	mux.Handle("/", api)
	return mux
}
