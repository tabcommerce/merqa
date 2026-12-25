# Build an external app

Applies to: Both

An external app is a service you run on your own server. A store owner approves it once in their Admin, and it then works with that store: it reads and changes data through the public API, with the permissions the owner approved, and hears about changes through webhooks. This page is for the developer of such an app. If you only connect one store to your own system, you don't need an app: [create an integration](integrations.md) and use its key.

There is no developer account and nothing to register. Your app is identified by the address of a JSON file you publish, its `client_id`. Each store is its own OAuth 2.0 authorization server, and your app talks to each store directly.

You host the app server. The store can sign a short-lived identity for an approved Admin entry. Merqa never checks whether an app is paid for, either: if you charge for yours, your own server decides who may use it.

## Before you start: what is not supported

- **Private networks.** Your server must be able to reach the store's Admin address, and the store must be able to reach yours. A store or an app on a private network is not supported.
- **Events go to public addresses.** Outside development, the store sends events only to a public HTTPS address on the default port. It does not follow redirects.
- **No browser calls.** The token endpoint and the API send no CORS headers and ignore cookies. Tokens stay on your server.
- **Issuer.** The OAuth issuer is the shop origin without `/admin`. For example, use `https://shop.example.com` for discovery and `https://shop.example.com/admin` for the console.

## Run the sample app

The sample is a small Go program that does everything on this page. Here you install it in a store on your own computer and receive a signed event. Both run on loopback addresses, which Merqa accepts only when `APP_ENV=development`.

Its source is in this repository, in [`externalappstub`](../../services/server/internal/testing/externalappstub/README.md), and the Go code on this page is taken from it. There is no separate sample repository.

You need a checkout of this repository, Node.js, the Go version named in `go.work`, and a PostgreSQL 18 server you can create a database in, with its `psql` client. The Admin and the page renderer are compiled downloads: the start command below fetches them and checks them against `packaging/artifacts.lock.json`. The ports 8080, 8094, 4450 and 4451 must be free: the first two are the store and its payment process, the others are the app.

### 1. Start a development store

From the root of the checkout, create a database. The store's payment process needs a database login of its own:

```sh
export PGHOST=127.0.0.1 PGUSER=postgres PGPASSWORD=postgres   # your server
psql postgres -c 'CREATE DATABASE merqa_dev'
psql merqa_dev -c "CREATE ROLE merqa_dev_payments LOGIN PASSWORD 'dev'"
```

Create the store's configuration with new keys, and point it at your computer. The second command stops if `services/server/.env` exists already, so move an old one away first:

```sh
cd services/server
(umask 077; set -C; go run -trimpath ./cmd/merqa-server store keys > .env)
cat >> .env <<'END'
APP_ENV=development
LISTEN_ADDR=127.0.0.1:8080
POSTGRES_DSN=postgres://postgres:postgres@127.0.0.1:5432/merqa_dev?sslmode=disable
PAYMENTS_POSTGRES_DSN=postgres://merqa_dev_payments:dev@127.0.0.1:5432/merqa_dev?sslmode=disable
PAYMENTS_DB_ROLE=merqa_dev_payments
DB_ROLES=payments=merqa_dev_payments
ADMIN_ORIGIN=http://shop.localhost:8080
STOREFRONT_ORIGIN=http://{handle}.localhost:8080
PREVIEW_ORIGIN=http://shop.localhost:8080
MERQA_STOREFRONT_HOSTS=shop.localhost,localhost,*.localhost
ASSETS_BASE_URL=http://localhost:8080/assets
ASSETS_DIR=../../tmp/assets
END
```

Create the tables and the store, then start it:

```sh
go run -trimpath ./cmd/merqa-server migrate up
go run -trimpath ./cmd/merqa-server store init --id "$(sed -n 's/^MERQA_STORE_ID=//p' .env)" --name 'Dev store'
go run -trimpath ./cmd/merqa-server store init --country DE --currency EUR --locale en_US --timezone Europe/Berlin
(cd ../.. && ./scripts/dev/server.sh)
```

Open `http://shop.localhost:8080/admin`, choose **Sign up** and create the owner's account. It asks for a setup token: that is `ADMIN_SETUP_TOKEN` in `services/server/.env`. Then finish the three setup steps; their suggestions will do.

### 2. Start the app

Leave the store running. In a second terminal, from the root of the checkout:

```sh
APP_ENV=development go run -trimpath ./services/server/internal/testing/externalappstub/cmd/external-app-stub
```

It prints three addresses: its `client_id` (`http://localhost:4450/client.json`), its pages (`https://localhost:4451`) and where it takes events. The pages use a certificate the app makes for itself, so your browser warns you once. Continue past the warning, or pass a certificate you trust with `-tls-cert` and `-tls-key`.

### 3. Install it

1. In the Admin, open Settings › Apps › Install app, paste `http://localhost:4450/client.json` and choose **Continue**.
2. Choose **Continue to the app**. It opens in a new tab. The app shows the address of the store it is about to connect. Check it, leave `products.read` ticked and choose **Continue to your store**.
3. You are back in the Admin, on the consent page. It shows the app's host, what the app may do and where it sends events. Choose **Install app**.

The app now shows the store as `connected`, with the ID of its webhook.

### 4. Receive an event

Create a product in the Admin, then reload the app's page. Within about half a minute, `product.changed` appears there with the result `read:` and the product's name. The app checked the event's signature, accepted it once and read the product back through the API.

### 5. Try the rest

- **Open note** shows the text field the app keeps on a resource, here on the shop. Choose `product` and enter the product's ID, the number at the end of its address in the Admin. Write a note and save it, then find it on the product in the Admin, under **From apps**. Now change it there while the app still shows the old text, and save another one in the app: the app refuses to overwrite your change.
- **Change permissions** asks for other scopes. The consent page marks what is added and what is taken away.
- **Simulate refresh token reuse** shows what happens when a token leaks: the store revokes every token of the installation, and the app has to be authorized again. Choose **Authorize again** to go on.
- **Disconnect** uninstalls the app from the store. The app's page shows the last event, `app.uninstalled`.

The sample keeps its state in memory, so after a restart you authorize it again. Your app has to store its tokens, encrypted, in its own database.

## Publish your metadata

Serve this JSON at the `client_id` address itself, as `application/json` with status `200`, no redirect, within 5 seconds and in at most 32 KiB:

```json
{
  "client_id": "https://apps.example.com/hello/client.json",
  "client_name": "Hello World",
  "redirect_uris": ["https://apps.example.com/hello/oauth/callback"],
  "grant_types": ["authorization_code", "refresh_token"],
  "response_types": ["code"],
  "token_endpoint_auth_method": "none",
  "scope": "products.read orders.read",
  "merqa": {
    "manifest_version": 1,
    "handle": "hello_world",
    "app_url": "https://apps.example.com/hello/open",
    "webhook_hosts": ["apps.example.com"]
  }
}
```

| Field | Rule |
|---|---|
| `client_id` | Required. Exactly the address the file is served at: `https`, the default port, a lowercase DNS name, a path, and no query or fragment. It is your app's identity. Another address is another app. |
| `client_name` | Required. 1 to 80 characters, at least one of them visible, with no control or invisible formatting characters. The owner sees it next to your host name. |
| `redirect_uris` | Required. One to five `https` addresses on the host of `client_id`. |
| `scope` | Required. Every scope your app may ever ask for, separated by spaces. The [scopes](integrations.md#create-an-integration) are the same ones integrations use. |
| `merqa.manifest_version` | Required. `1`. |
| `merqa.app_url` | Where the Admin sends the owner to start or to open your app, on the host of `client_id`. Without it, owners can only start on your website. |
| `merqa.webhook_hosts` | Up to five host names that may receive events. |
| `merqa.handle` | 2 to 32 lowercase letters, digits and underscores, starting with a letter. It reserves the store data namespace `app_<handle>` for your app. Choose it before your first release: to add or change it later, the owner has to uninstall the app, delete its data and install it again. |
| `client_uri` | Your app's website, on the host of `client_id`. |

The store reads this file when an owner opens the consent page, and keeps the version the owner approved. If you change it later, installed stores follow the old version until their owner authorizes the app again. A store may reuse a copy for 5 minutes.

For development, a store with `APP_ENV=development` accepts a `client_id` on `http://localhost` or `http://127.0.0.1`, with a port. For such an app, `webhook_hosts` may also name `localhost` or `127.0.0.1`, with a port, and events may go there over `http`. The callback's host and port must match the entry exactly. The redirect and app addresses must be `https` even then.

## Know which store you are talking to

A store is identified by two things together: its issuer (`iss`), which is the origin of its Admin, and its `store_id`. Store your data under that pair.

An installation can start in two places. From your website: ask the owner for their Admin address. From the Admin: the owner opens your `app_url`, with `iss` and `store_id` added to it. **Both parameters are hints, not proof.** Anyone can write such a link. Don't show or change a store's data because of them, and don't contact the address until a person has confirmed that it is their store:

<!-- snippet: open -->

```go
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
```

After the person confirms, read the store's discovery document at `/.well-known/oauth-authorization-server`. Fetch it like any address a stranger gave you: public addresses only, no redirects, a time limit and a size limit. Then check that every address in it belongs to the same store:

<!-- snippet: discover -->

```go
// discover reads the store's discovery document and refuses one that points anywhere but the store.
// Call it only after a person confirmed the address: anyone can make a link with any iss in it.
func (a *App) discover(ctx context.Context, issuer string) (Discovery, error) {
	var d Discovery
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, issuer+"/.well-known/oauth-authorization-server", nil)
	if err != nil {
		return d, errIssuer
	}
	req.Header.Set("Accept", "application/json")
	res, err := a.client(issuer).Do(req) // public addresses only, pinned; no redirects, no proxy
	if err != nil {
		return d, fmt.Errorf("the store did not answer: %w", err)
	}
	defer res.Body.Close()
	kind, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	raw, err := io.ReadAll(io.LimitReader(res.Body, 32<<10+1))
	if err != nil || res.StatusCode != http.StatusOK || kind != "application/json" || len(raw) > 32<<10 || json.Unmarshal(raw, &d) != nil {
		return d, errors.New("that address is not a Merqa Admin")
	}
	if d.Issuer != issuer ||
		d.AuthorizationEndpoint != issuer+"/oauth/authorize" ||
		d.TokenEndpoint != issuer+"/api/oauth/token" ||
		d.RevocationEndpoint != issuer+"/api/oauth/revoke" ||
		d.Merqa.APIBase != issuer+"/api/public/v1" ||
		!slices.Contains(d.CodeChallengeMethods, "S256") || !d.IssuerInResponse {
		return d, errors.New("the store's discovery document does not match its address")
	}
	return d, nil
}
```

## Ask for authorization

Send the owner's browser to the store's `authorization_endpoint`. PKCE with `S256` is required, and so is `state`. Keep the state, the code verifier and the store on your server, tied to this browser's session:

<!-- snippet: authorize -->

```go
// authorizeURL starts an authorization: it remembers who started it, for which store and with which
// verifier, under a single-use state.
func (a *App) authorizeURL(session string, d Discovery, storeHint string, scopes []string) (string, error) {
	state, verifier := secret(32), secret(32)
	challenge := sha256.Sum256([]byte(verifier))
	if err := a.remember(state, pending{Session: session, Discovery: d, Verifier: verifier, StoreHint: storeHint}); err != nil {
		return "", err
	}
	return d.AuthorizationEndpoint + "?" + url.Values{
		"response_type":         {"code"},
		"client_id":             {a.cfg.ClientID},
		"redirect_uri":          {a.cfg.PublicURL + CallbackPath},
		"scope":                 {strings.Join(scopes, " ")},
		"state":                 {state},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(challenge[:])},
		"code_challenge_method": {"S256"},
	}.Encode(), nil
}
```

Ask for the scopes you need now, not for all you might need one day. `scope` can be any part of your metadata's `scope`.

The store shows the owner what your app asks for, then sends the browser back to your `redirect_uri` with `code`, `state` and `iss`, or with `error`, `state` and `iss`. The code works once, for 5 minutes. Check the state, then the issuer, and only then exchange the code. Post a form (`application/x-www-form-urlencoded`) to the `token_endpoint` with exactly these five fields: `grant_type`, `client_id`, `redirect_uri`, `code` and `code_verifier`. Anything more, such as an `Authorization` header or a query string, is answered with `invalid_request`:

<!-- snippet: callback -->

```go
// finish handles the browser's return from the store. The order matters: the state names the store the
// app sent this browser to, and iss must be that store before anything else in the address is believed.
func (a *App) finish(ctx context.Context, session string, q url.Values) (*store, error) {
	for _, name := range []string{"state", "iss", "code", "error"} {
		if len(q[name]) > 1 {
			return nil, errors.New("the store's answer is not valid")
		}
	}
	p, ok := a.take(q.Get("state"), session)
	if !ok {
		return nil, errors.New("this connection was not started here, or took too long; start again")
	}
	if q.Get("iss") != p.Discovery.Issuer {
		return nil, errors.New("the answer came from another store than the one you chose")
	}
	if reason := q.Get("error"); reason != "" {
		return nil, fmt.Errorf("the store did not connect the app: %s", reason)
	}
	// The code goes to the token endpoint found before the redirect, never to an address in the answer.
	// It is sent once: a second use of a code revokes what the first one issued.
	a.exchange.Lock()
	defer a.exchange.Unlock()
	g, err := a.token(ctx, p.Discovery, url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {a.cfg.ClientID},
		"redirect_uri":  {a.cfg.PublicURL + CallbackPath},
		"code":          {q.Get("code")},
		"code_verifier": {p.Verifier},
	})
	if err != nil {
		return nil, fmt.Errorf("the store did not issue tokens: %w", err)
	}
	if p.StoreHint != "" && g.StoreID.String() != p.StoreHint {
		return nil, errors.New("the store that answered is not the one in the link")
	}
	s := a.keep(p.Discovery, g)
	// Call /identity at once: it confirms the tokens arrived and whose they are.
	return s, a.confirm(ctx, s)
}
```

The issuer check is not optional. Your app talks to many stores, and a malicious one could otherwise get you to send it another store's code.

## Use the tokens

The token response:

```json
{
  "access_token": "mq_at_…",
  "token_type": "Bearer",
  "expires_in": 3600,
  "refresh_token": "mq_rt_…",
  "scope": "products.read",
  "store_id": "5f0c…",
  "installation_id": "9b2e…",
  "api_base": "https://shop.example.com/api/public/v1"
}
```

Save both tokens, encrypted, before you do anything else. Never log them and never send them to a browser. Then call `/identity` at once. This tells the store that your tokens arrived, and tells you which store and installation they belong to.

Call the API under `api_base` with `Authorization: Bearer <access token>`. The [integrations page](integrations.md#call-the-api) has examples, the request limits and the address of the full reference: apps and integrations share one API. A successful answer is always wrapped as `{"data": …}`, which the tables below leave out, and a refused one is `{"error": {"code": "…", "message": "…"}}`.

An access token lasts one hour. When a request needs a new one, trade the refresh token for a new pair. The form has three fields: `grant_type`, `client_id` and `refresh_token`:

<!-- snippet: refresh -->

```go
// rotate trades the refresh token for a new pair. Both tokens change. If the answer is lost, the same
// token may be sent once more within a minute; any other second use revokes the whole installation's
// credentials.
func (a *App) rotate(ctx context.Context, s *store) error {
	form := url.Values{"grant_type": {"refresh_token"}, "client_id": {a.cfg.ClientID}, "refresh_token": {s.refresh}}
	g, err := a.token(ctx, s.discovery, form)
	var lost errNoAnswer
	if errors.As(err, &lost) && ctx.Err() == nil {
		g, err = a.token(ctx, s.discovery, form)
	}
	if errors.Is(err, ErrInvalidGrant) {
		s.drop(StateReauthorize)
		return ErrReauthorize
	}
	if err != nil {
		return err
	}
	if g.StoreID != s.key.StoreID || g.InstallationID != s.installation {
		return errors.New("the refreshed tokens belong to another installation")
	}
	s.hold(g, a.cfg.Now())
	return nil
}

// call makes one request to the public API. It refreshes only when a request needs it, waits out a 429,
// and stops for good on a 401: the owner has to authorize the app again.
func (a *App) call(ctx context.Context, s *store, method, path string, in, out any) (int, error) {
	if s.state != StateConnected {
		return 0, ErrReauthorize
	}
	now := a.cfg.Now()
	if now.Before(s.notBefore) {
		return 0, BusyError{s.notBefore}
	}
	if !now.Before(s.expires.Add(-time.Minute)) {
		if err := a.rotate(ctx, s); err != nil {
			s.holdOff(err)
			return 0, err
		}
	}
	status, err := a.send(ctx, s, method, path, in, out)
	if status == http.StatusUnauthorized {
		s.drop(StateReauthorize)
		return status, ErrReauthorize
	}
	s.holdOff(err)
	return status, err
}
```

- **Both tokens change every time.** Save the new pair before you use it. Refresh one store from one place at a time.
- **A spent refresh token is an alarm.** If one is presented again, the store assumes that it leaked and revokes every token of the installation. The one exception is a lost answer: within 60 seconds, and before the new pair has been used, you may send the same refresh token once more.
- **Do not refresh tokens to keep them alive.** Refresh tokens don't expire, and webhooks keep arriving after the access token has expired.
- **After a `401`, stop until the owner authorizes the app again.** The API answers `401` to an expired, replaced, revoked or uninstalled token alike, so refresh by `expires_in`, a little ahead of time, and treat a `401` as final: don't retry and don't refresh.
- **After an `invalid_grant`, stop as well.** The store gives the same answer for every unusable code or refresh token.

Errors from the token endpoint have the standard OAuth form, `{"error": "…", "error_description": "…"}`. It allows 30 requests a minute from one address and 120 for the whole store, then answers `429` with `Retry-After`.

### Change permissions

To ask for more scopes, or fewer, send the owner through the authorization again. What they approve **replaces** what you had. You get new tokens, and the old ones stop working. The installation stays. Its webhooks lose the topics the new scopes no longer cover, and a webhook left without topics is removed: list your webhooks after every authorization, as the sample does.

An owner can also take scopes away in their Admin, at any time. The API then answers `403` for what they removed.

## Authenticate an Admin member

For an approved embedded entry, follow the [app login protocol](../../packages/contracts/app-session.md). The store signs a member ID token for up to 60 seconds. Verify it on your server with the shop's published keys. Check the shop, app, installation and launch challenge before exchanging it at the token endpoint. Members can open approved apps from the Apps menu in Admin. The app stays in the same tab.

Use the resulting `mq_on_` token for interactive API calls. For example, a support representative can take over a conversation and reply under their own identity. On refusal, get a new launch or tell the member they lack access. Keep your installation tokens for background jobs. Signing out of Admin ends the member's access and leaves background jobs running.

## Receive events

Create webhooks with your access token, through the API:

| Request | What it does |
|---|---|
| `GET /webhooks` | Your app's webhooks in this store |
| `PUT /webhooks/{id}` | Creates one, under an ID you choose (a version 4 UUID), or changes it |
| `POST /webhooks/{id}/pause`, `/resume`, `/remove` | Takes `{"expected_revision": 3}` |
| `GET /webhooks/{id}/deliveries` | What was delivered, newest first |
| `POST /webhooks/{id}/deliveries/{delivery_id}/retry` | Sends a failed delivery again |

You choose the signing secret, 32 to 256 letters, digits, hyphens or underscores. It is never returned. An app can have five webhooks in a store, and 20 counting removed ones the store still keeps, so change a webhook instead of removing it and creating another. Each topic needs its [scope](integrations.md#webhooks).

<!-- snippet: subscribe -->

```go
// subscribe makes the store's one subscription match the granted scopes. It reads what exists first, so
// authorizing again updates the subscription instead of adding another.
func (a *App) subscribe(ctx context.Context, s *store) error {
	if a.cfg.WebhookURL == "" {
		s.webhook = "off: the app was started without a public webhook address"
		return nil
	}
	var existing []webhookView
	if _, err := a.call(ctx, s, http.MethodGet, "/webhooks", nil, &existing); err != nil {
		return err
	}
	current := webhookView{ID: uuid.New()}
	if i := slices.IndexFunc(existing, func(w webhookView) bool { return w.Name == hookName }); i >= 0 {
		current = existing[i]
	}
	var wanted []string
	for _, t := range topics {
		if slices.Contains(s.scopes, t.scope) {
			wanted = append(wanted, t.topic)
		}
	}
	if len(wanted) == 0 {
		s.webhook = "off: no granted scope has events"
		if current.Revision == 0 {
			return nil
		}
		_, err := a.call(ctx, s, http.MethodPost, "/webhooks/"+current.ID.String()+"/remove", map[string]any{"expected_revision": current.Revision}, nil)
		return err
	}
	// Known here before the store knows it: the first event can arrive before this request returns.
	signing, ok := a.listen(current.ID, s)
	if !ok {
		// The ID in this store's list is another store's subscription. Leave that alone and create one here.
		current = webhookView{ID: uuid.New()}
		signing, _ = a.listen(current.ID, s)
	}
	_, err := a.call(ctx, s, http.MethodPut, "/webhooks/"+current.ID.String(), map[string]any{
		"expected_revision": current.Revision, // 0 creates it under the ID this app chose
		"name":              hookName,
		"state":             "active",
		"topics":            wanted,
		"callback_url":      a.cfg.WebhookURL + WebhookPath + current.ID.String(),
		"signing_secret":    signing,
	}, nil)
	if err == nil {
		s.webhook = current.ID.String()
	}
	return err
}
```

Events look the same as an integration's: [what arrives](integrations.md#what-arrives) and [retries](integrations.md#retries) apply here too. An event names what changed. Read the resource back through the API to learn what it is now.

Check the signature before anything else, over the bytes exactly as they arrived:

<!-- snippet: verify -->

```go
// verifySignature checks the X-Merqa-Signature header, t=<unix seconds>,v1=<hex>: an HMAC-SHA256 over
// the timestamp, a dot and the exact bytes received. A signature older than five minutes is refused, so
// a captured request cannot be replayed later.
func verifySignature(secret, header string, body []byte, now time.Time) error {
	stamp, rest, ok := strings.Cut(header, ",")
	stamp, isTime := strings.CutPrefix(stamp, "t=")
	given, isV1 := strings.CutPrefix(rest, "v1=")
	seconds, err := strconv.ParseInt(stamp, 10, 64)
	if !ok || !isTime || !isV1 || err != nil {
		return errors.New("malformed signature")
	}
	if age := now.Sub(time.Unix(seconds, 0)); age > 5*time.Minute || age < -5*time.Minute {
		return errors.New("signature timestamp out of range")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(stamp + "."))
	mac.Write(body)
	sent, err := hex.DecodeString(given)
	if err != nil || !hmac.Equal(sent, mac.Sum(nil)) {
		return errors.New("signature does not match")
	}
	return nil
}
```

Then check the store, deduplicate on the store and the event ID together, and answer before you do the work:

<!-- snippet: receive -->

```go
// receive verifies, deduplicates and answers; the work happens afterwards. Nothing in the body is
// believed before its signature is checked.
func (a *App) receive(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("hook"))
	a.mu.Lock()
	h := a.hooks[id]
	a.mu.Unlock()
	if err != nil || h == nil {
		http.Error(w, "unknown webhook", http.StatusNotFound)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		http.Error(w, "body too large", http.StatusRequestEntityTooLarge)
		return
	}
	if err := verifySignature(h.secret, r.Header.Get("X-Merqa-Signature"), body, a.cfg.Now()); err != nil {
		a.cfg.Logger.Warn("webhook refused", "webhook", id, "reason", err)
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}
	var e Event
	if json.Unmarshal(body, &e) != nil || e.Version != 1 || e.ID == uuid.Nil || e.StoreID != h.store.key.StoreID || r.Header.Get("X-Merqa-Event-ID") != e.ID.String() {
		http.Error(w, "not an event of this store", http.StatusUnprocessableEntity)
		return
	}
	if !a.accept(h.store, id, e) {
		// The store sends it again later.
		http.Error(w, "queue full", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
```

## Keep data in the store

Your app can attach its own fields, called metafields, to the store's products, variants, orders and customers, and to the shop itself. Use them for what the owner should see next to the resource, such as a delivery note on an order. This needs a `handle` in your [metadata](#publish-your-metadata): all your fields live in the namespace `app_<handle>`. Requests never name the namespace, because it follows from your token. You can't reach the owner's fields or another app's, and they can't define fields in yours.

**The owner can read everything in your fields, so keep tokens and other secrets on your own server.** Shoppers never see them: they are not in the theme, the storefront, search or filters.

| Request | What it does |
|---|---|
| `GET /app-metafields/definitions` | Your fields |
| `PUT /app-metafields/definitions/{owner_type}/{key}` | Creates a field, with `expected_revision` `0`, or changes it, with its current `revision` |
| `DELETE /app-metafields/definitions/{owner_type}/{key}?expected_revision=1` | Deletes a field **and its value on every resource** |
| `GET /app-metafields/{owner_type}/{owner_id}` | Your values on one resource: `{"revision": 4, "values": {"note": "Leave at the door"}}` |
| `PATCH /app-metafields/{owner_type}/{owner_id}` | Sets or unsets values by key, up to 100 in one request. All of them are saved, or none. |

Define a field before you write to it. Reading and writing values needs the read scope of the resource:

| `owner_type` | Scope | `value_type` |
|---|---|---|
| `shop`, whose ID is always `0` | None | `single_line_text_field` or a reference |
| `product` | `products.read` | Text, a reference, `number_integer`, `number_decimal`, `boolean` or `date` |
| `variant` | `products.read` | Text, a reference, `number_integer`, `number_decimal` or `boolean` |
| `order` | `orders.read` | Text or a reference |
| `customer` | `customers.read` | Text |

- **Text** is one line of at most 255 characters.
- **References** are `product_reference`, `variant_reference`, `page_reference` and `article_reference`. The value is `{"kind": "product", "id": "12"}`, with the ID as a string, and the resource must exist. To write a product or variant reference, your app needs `products.read`, whatever resource the field is on. It can define a page or article field but can't write one: only the owner can, if you let them edit it. A field can't refer to an order or a customer.
- **Numbers** come back as strings, such as `"2.50"`, so that they stay exact. Dates are `"2026-12-31"`.
- **Lists.** With `is_list`, a reference field holds up to 100 different references. A text field can be a list only on products and variants. No other type can.
- **Limits.** An app can have 50 fields in a store, over all kinds of resource, and 32 KiB of values on one resource.

You can change a field's `name` and `merchant_editable` later. Its `value_type` and `is_list` are fixed: to change those, delete the field and create it again, which deletes its values.

### Let the owner edit a field

The owner sees your fields in the Admin, on the resource's own page under **From apps**. They can change a value only if you set `merchant_editable` to `true`, and they can never change or delete the field itself. No event tells you that a value changed, so read it when you need it.

### Write without overwriting

Every write names the `revision` it is based on, and `0` for a resource that has no fields yet. The revision belongs to the resource and covers all its fields, the owner's and other apps' too. If anything on it changed, the store answers `409` `metafield_conflict` and saves nothing: read the values again, and decide again. Don't just send your value with the new revision, or you overwrite what the owner wrote.

The sample keeps one field, `note`, that both the app and the owner can edit:

<!-- snippet: metafields -->

```go
type field struct {
	OwnerType        string `json:"owner_type"`
	Key              string `json:"key"`
	Revision         int64  `json:"revision"`
	Name             string `json:"name"`
	ValueType        string `json:"value_type"`
	IsList           bool   `json:"is_list"`
	MerchantEditable bool   `json:"merchant_editable"`
}

type fieldValues struct {
	Revision int64                      `json:"revision"`
	Values   map[string]json.RawMessage `json:"values"`
}

// define creates the app's field on a kind of resource. The field may be there already, also after the
// app was uninstalled and installed again, so it looks first.
func (a *App) define(ctx context.Context, s *store, owner string) error {
	var fields []field
	if _, err := a.call(ctx, s, http.MethodGet, "/app-metafields/definitions", nil, &fields); err != nil {
		return err
	}
	if slices.ContainsFunc(fields, func(f field) bool { return f.OwnerType == owner && f.Key == noteKey }) {
		return nil
	}
	_, err := a.call(ctx, s, http.MethodPut, "/app-metafields/definitions/"+owner+"/"+noteKey, map[string]any{
		"expected_revision": 0, "name": "Note", "value_type": "single_line_text_field", "is_list": false, "merchant_editable": true,
	}, nil)
	return err
}

// readNote returns the note on a resource, and the revision a change to it has to name. A resource
// without any fields has revision 0.
func (a *App) readNote(ctx context.Context, s *store, owner string, id int64) (note string, revision int64, err error) {
	var doc fieldValues
	if _, err = a.call(ctx, s, http.MethodGet, fmt.Sprintf("/app-metafields/%s/%d", owner, id), nil, &doc); err != nil {
		return "", 0, err
	}
	if raw, ok := doc.Values[noteKey]; ok {
		err = json.Unmarshal(raw, &note)
	}
	return note, doc.Revision, err
}

// writeNote replaces seen, the note the person was looking at. The revision covers every field on the
// resource, the owner's and other apps' too. So a 409 says only that something changed: read again, and
// write again only if the note itself is still the one the person saw.
func (a *App) writeNote(ctx context.Context, s *store, owner string, id int64, seen, note string) error {
	if err := a.define(ctx, s, owner); err != nil {
		return err
	}
	change := map[string]any{"op": "set", "key": noteKey, "value": note}
	if note == "" {
		change = map[string]any{"op": "unset", "key": noteKey}
	}
	for range 3 {
		current, revision, err := a.readNote(ctx, s, owner, id)
		if err != nil {
			return err
		}
		if current != seen {
			return ErrNoteChanged
		}
		status, err := a.call(ctx, s, http.MethodPatch, fmt.Sprintf("/app-metafields/%s/%d", owner, id), map[string]any{
			"expected_revision": revision, "operations": []any{change},
		}, nil)
		if status != http.StatusConflict {
			return err
		}
	}
	return errors.New("the resource keeps changing; try again later")
}
```

### When personal data is erased

When a customer is deleted or their personal data is erased, the store clears your fields on that customer and on their orders. Do not write them back from a copy of your own. The same happens to an order when its customer or its billing email is removed. The order itself stays, and your values on it read as empty, with revision `0`.

### After an uninstall

The store keeps your data for 30 days, unless the owner chooses to delete it at once. During that time the owner can see it but not change it, no other app can take your namespace, and it is part of the store's export. If the owner installs your app again, with the same `client_id` and `handle`, you find your fields and values where you left them.

After 30 days, or as soon as the owner chooses to delete it, nobody can read the data any more. It is physically deleted within the next 24 hours. Until that is done, the store refuses to install your app again. After that it starts empty, and the namespace is free for anyone.

## Uninstalling

An owner can uninstall your app in Settings › Apps. Your app can also end the installation: post `token` (the current offline access or refresh token) and `client_id` to the store's `revocation_endpoint`. It answers `200` whether or not the token was still good.

When the app is uninstalled, its tokens stop working at once and its webhooks are removed. If it had an active webhook, the oldest one gets a last event, `app.uninstalled`, signed like any other, with `{"id": 0}` as its resource. It is retried like any other event, but it is not guaranteed to arrive. **The `401` on your next request is what counts.** When either one comes, delete the tokens.

If the owner installs the app again, you get a new `installation_id`, new tokens and no webhooks. Create them again. What you stored in the store may [still be there](#after-an-uninstall). An `app.uninstalled` that was already on its way can still arrive after that, so ignore one that comes to a webhook of an earlier installation.

## What a good app does

- **Do not poll.** Wait for events and read back what they name. If you compare everything as a safety net, do it at most once a day. A store without visitors goes idle, and requests from your app keep it awake. Owners see when your app last called and how often.
- Read history slowly, page by page, and wait as long as `Retry-After` says after a `429`.
- Keep tokens encrypted, off your logs and out of browsers.
- Keep a person's login to your app separate from the store's `iss` and `store_id`.

## Troubleshooting

| What you see | Cause | What to do |
|---|---|---|
| "Couldn't reach the app" when installing | The store could not fetch your `client_id`: it is not public HTTPS, redirects, is slow, or answers with another status. | Open the address in a browser. It must answer `200` with `application/json`. On loopback, the store must run with `APP_ENV=development`. |
| "The app isn't set up correctly" | A field breaks a rule in [Publish your metadata](#publish-your-metadata). | The page names the field and what is wrong with it. |
| "This install link isn't valid", or the store returns `invalid_request` or `invalid_scope` | A parameter is missing or repeated, the challenge is not `S256`, or a scope is not in your metadata. | Compare your request with [Ask for authorization](#ask-for-authorization). |
| `invalid_grant` for a code | It is older than 5 minutes or already used, the owner has since approved another request or removed a permission, or the verifier, `redirect_uri` or `client_id` differs from the request. | Start the authorization again. Don't send a code twice. |
| `403` `app_credential_required` | An integration's key was used for the app webhooks or metafields. | Use your app's access token. |
| `403` `insufficient_scope` for a metafield | You don't have the read scope of that kind of resource, apps can't keep fields on it (pages and articles), you set a reference to a resource you can't read, or the app was installed without a `handle`. | Ask for the scope by authorizing again. A missing `handle` needs a [new installation](#publish-your-metadata). |
| `409` `metafield_conflict` when defining a field | The field exists already, its revision is another one, or you tried to change its `value_type` or `is_list`. | List your definitions and use the revision you find. |
| `422` `metafield_invalid` | The field is not defined on that kind of resource, the value doesn't fit its type, a reference points to nothing, or a limit is reached. | Compare with [Keep data in the store](#keep-data-in-the-store). |
| `422` when creating a webhook | The callback's host is not in the approved `webhook_hosts`, it is not `https` on the default port, or the secret is too short. `application_scope` means a topic needs a scope you don't have. | If you changed your metadata, have the owner authorize the app again. |
| Deliveries end as `destination_refused` | The host name resolves to a private address. | Use a public address. |
| Everything answered `401` after a refresh | A spent refresh token was used again, often by two processes refreshing at the same time. | Have the owner authorize the app again, and refresh from one place at a time. |
