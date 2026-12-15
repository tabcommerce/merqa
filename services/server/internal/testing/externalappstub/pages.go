package externalappstub

import (
	"context"
	"errors"
	"html/template"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

var page = template.Must(template.New("page").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.App}}</title>
<style>
:root { color-scheme: light dark }
body { font: 16px/1.5 system-ui, sans-serif; max-width: 44rem; margin: 2rem auto; padding: 0 1rem }
section { border: 1px solid #8886; border-radius: 8px; padding: 1rem; margin: 1rem 0 }
code { overflow-wrap: anywhere }
fieldset { border: 0; padding: 0; margin: 1rem 0 }
label { display: block }
form[action^="/stores"] { display: inline }
button { font: inherit; padding: .4rem .8rem; margin: .25rem .25rem .25rem 0 }
input:not([type=checkbox]), select { font: inherit; padding: .4rem }
input[type=url], input[name=note] { width: 100%; box-sizing: border-box }
table { border-collapse: collapse; width: 100% }
td, th { text-align: left; vertical-align: top; padding: .25rem .75rem .25rem 0; overflow-wrap: anywhere }
.address { font-size: 1.25rem; font-weight: 600 }
</style>
</head>
<body>
<h1>{{.App}}</h1>
{{with .Message}}<p role="status">{{.}}</p>{{end}}
{{with .Note}}
<section>
<h2>Note on {{.Owner}} {{.Resource}}</h2>
<form method="post" action="/stores/{{.Store}}/save-note">
<input type="hidden" name="owner" value="{{.Owner}}">
<input type="hidden" name="resource" value="{{.Resource}}">
<input type="hidden" name="seen" value="{{.Text}}">
<label>Note <input name="note" maxlength="255" value="{{.Text}}"></label>
<button>Save note</button>
</form>
</section>
{{end}}
{{range .Stores}}
<section data-store="{{.StoreID}}">
<h2>{{.Issuer}}</h2>
<p>Status: <strong data-state="{{.State}}">{{.State}}</strong></p>
<p>Store <code>{{.StoreID}}</code><br>Installation <code>{{.InstallationID}}</code></p>
<p>Scopes: {{range .Scopes}}<code>{{.}}</code> {{end}}</p>
<p>Webhook: <code>{{.Webhook}}</code></p>
{{if eq .State "connected"}}
<form method="post" action="/stores/{{.ID}}/products"><button>Read products</button></form>
<form method="post" action="/stores/{{.ID}}/refresh"><button>Refresh tokens</button></form>
<form method="post" action="/stores/{{.ID}}/reuse"><button>Simulate refresh token reuse</button></form>
<form method="post" action="/stores/{{.ID}}/revoke"><button>Disconnect</button></form>
<form method="post" action="/stores/{{.ID}}/note">
<p>Note on <select name="owner" aria-label="Kind of resource">{{range .NoteOwners}}<option>{{.}}</option>{{end}}</select>
<input type="number" name="resource" min="0" value="0" required aria-label="Resource ID"> <button>Open note</button></p>
</form>
{{end}}
<p><a href="/open?iss={{.Issuer}}&amp;store_id={{.StoreID}}&amp;change=1">{{if eq .State "connected"}}Change permissions{{else}}Authorize again{{end}}</a></p>
{{if .Events}}
<table>
<thead><tr><th>Event</th><th>Resource</th><th>Duplicates</th><th>Result</th></tr></thead>
<tbody>{{range .Events}}<tr data-event="{{.ID}}"><td>{{.Type}}</td><td>{{.Resource}}</td><td>{{.Duplicates}}</td><td>{{.ReadBack}}</td></tr>{{end}}</tbody>
</table>
{{else}}<p>No events yet.</p>{{end}}
</section>
{{end}}
{{with .Connect}}
<section>
<h2>Connect a store</h2>
<form method="post" action="/connect">
{{if .Issuer}}
<p>You are about to connect this store:</p>
<p class="address">{{.Issuer}}</p>
<p>Continue only if this is the address of your own store's Admin.</p>
<input type="hidden" name="iss" value="{{.Issuer}}">
<input type="hidden" name="store_id" value="{{.StoreID}}">
{{else}}
<label>Your store's Admin address <input type="url" name="iss" required placeholder="https://admin.shop.example.com"></label>
{{end}}
<fieldset><legend>Permissions to ask for</legend>
{{range .Scopes}}<label><input type="checkbox" name="scope" value="{{.Name}}"{{if .Checked}} checked{{end}}> {{.Name}}</label>
{{end}}</fieldset>
<button>Continue to your store</button>
</form>
</section>
{{end}}
</body>
</html>
`))

type scopeChoice struct {
	Name    string
	Checked bool
}

type connectForm struct {
	Issuer  string
	StoreID string
	Scopes  []scopeChoice
}

type noteForm struct {
	Store, Owner, Text string
	Resource           int64
}

type view struct {
	App     string
	Message string
	Note    *noteForm
	Stores  []StoreStatus
	Connect *connectForm
}

func (a *App) render(w http.ResponseWriter, status int, v view) {
	v.App = a.cfg.Name
	if v.Message != "" {
		v.Message = strings.ToUpper(v.Message[:1]) + v.Message[1:]
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = page.Execute(w, v)
}

func (a *App) form(issuer, store string, granted []string) *connectForm {
	f := &connectForm{Issuer: issuer, StoreID: store}
	for i, name := range a.cfg.Scopes {
		f.Scopes = append(f.Scopes, scopeChoice{name, granted == nil && i == 0 || slices.Contains(granted, name)})
	}
	return f
}

func (a *App) overview(session string) []StoreStatus {
	var out []StoreStatus
	for _, s := range a.visible(session) {
		out = append(out, a.status(s))
	}
	return out
}

func (a *App) home(w http.ResponseWriter, r *http.Request) {
	a.render(w, http.StatusOK, view{Stores: a.overview(a.session(r)), Connect: a.form("", "", nil)})
}

// snippet: open
// open is where the store's Admin sends the owner. iss and store_id are hints in a link anyone can
// write: they show nothing about a store and send nothing to it. A browser this app already knows sees
// its store; everyone else is asked to check the address first.
func (a *App) open(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	issuer, err := a.issuerOrigin(query.Get("iss"))
	if err != nil {
		a.render(w, http.StatusOK, view{Message: "Enter your store's Admin address to connect it.", Connect: a.form("", "", nil)})
		return
	}
	for _, s := range a.overview(a.session(r)) {
		if s.Issuer != issuer || s.StoreID.String() != query.Get("store_id") {
			continue
		}
		if query.Get("change") == "" {
			a.render(w, http.StatusOK, view{Stores: []StoreStatus{s}})
			return
		}
		a.render(w, http.StatusOK, view{Connect: a.form(issuer, query.Get("store_id"), s.Scopes)})
		return
	}
	a.render(w, http.StatusOK, view{Connect: a.form(issuer, query.Get("store_id"), nil)})
}

// endsnippet

func (a *App) connect(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	fail := func(status int, err error) {
		a.render(w, status, view{Message: err.Error(), Connect: a.form("", "", nil)})
	}
	if err := r.ParseForm(); err != nil {
		fail(http.StatusBadRequest, errIssuer)
		return
	}
	issuer, err := a.issuerOrigin(r.PostForm.Get("iss"))
	if err != nil {
		fail(http.StatusBadRequest, err)
		return
	}
	scopes := r.PostForm["scope"]
	if len(scopes) == 0 || slices.ContainsFunc(scopes, func(s string) bool { return !slices.Contains(a.cfg.Scopes, s) }) {
		fail(http.StatusBadRequest, errors.New("choose at least one permission"))
		return
	}
	if !a.allowLookup() {
		fail(http.StatusTooManyRequests, errBusy)
		return
	}
	d, err := a.discover(r.Context(), issuer)
	if err != nil {
		a.cfg.Logger.Warn("discovery refused", "issuer", issuer, "error", err)
		fail(http.StatusBadGateway, errStore) // the reason is for the log, not for whoever typed the address
		return
	}
	session, err := a.startSession(w, r)
	if err != nil {
		fail(http.StatusServiceUnavailable, err)
		return
	}
	target, err := a.authorizeURL(session, d, r.PostForm.Get("store_id"), scopes)
	if err != nil {
		fail(http.StatusServiceUnavailable, err)
		return
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func (a *App) callback(w http.ResponseWriter, r *http.Request) {
	session := a.session(r)
	// A closed tab must not interrupt an exchange: the code works once.
	s, err := a.finish(context.WithoutCancel(r.Context()), session, r.URL.Query())
	if s != nil {
		a.admit(session, s.id)
	}
	if err != nil {
		a.cfg.Logger.Warn("authorization not completed", "error", err)
		a.render(w, http.StatusBadRequest, view{Message: err.Error(), Connect: a.form("", "", nil)})
		return
	}
	// Leave the address that holds the code.
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (a *App) act(w http.ResponseWriter, r *http.Request) {
	session, ctx := a.session(r), context.WithoutCancel(r.Context())
	id := r.PathValue("store")
	if !slices.ContainsFunc(a.visible(session), func(s *store) bool { return s.id == id }) {
		a.render(w, http.StatusNotFound, view{Message: "This browser has not connected that store.", Connect: a.form("", "", nil)})
		return
	}
	var err error
	var note *noteForm
	message := ""
	switch r.PathValue("action") {
	case "products":
		var products struct {
			Items []struct {
				Name string `json:"name"`
			} `json:"nodes"`
		}
		_, err = a.Get(ctx, id, "/products?per_page=10", &products)
		message = "The store has no products."
		if len(products.Items) > 0 {
			message = "First products:"
			for _, p := range products.Items {
				message += " " + p.Name + ";"
			}
		}
	case "note", "save-note":
		r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
		resource, invalid := strconv.ParseInt(r.PostFormValue("resource"), 10, 64)
		owner := r.PostFormValue("owner")
		if invalid != nil || resource < 0 || !slices.ContainsFunc(noteOwners, func(o struct{ kind, scope string }) bool { return o.kind == owner }) {
			a.render(w, http.StatusBadRequest, view{Message: "Choose a resource.", Stores: a.overview(session)})
			return
		}
		if r.PathValue("action") == "save-note" {
			if err = a.SaveNote(ctx, id, owner, resource, r.PostFormValue("seen"), r.PostFormValue("note")); err == nil {
				message = "The note is saved in the store."
			}
		}
		if err == nil || errors.Is(err, ErrNoteChanged) {
			text, unread := a.Note(ctx, id, owner, resource)
			if unread == nil {
				note = &noteForm{id, owner, text, resource}
			} else {
				err = unread
			}
		}
	case "refresh":
		err = a.Refresh(ctx, id)
		message = "Both tokens are new."
	case "reuse":
		err = a.SimulateReuse(ctx, id)
		message = "A spent refresh token was presented again. The store revoked every token of this installation."
	case "revoke":
		err = a.Revoke(ctx, id)
		message = "The app is uninstalled from the store."
	default:
		http.NotFound(w, r)
		return
	}
	status := http.StatusOK
	if err != nil {
		status, message = http.StatusBadGateway, err.Error()
		if errors.Is(err, ErrNoteChanged) {
			status = http.StatusConflict
		}
	}
	a.render(w, status, view{Message: message, Note: note, Stores: a.overview(session)})
}
