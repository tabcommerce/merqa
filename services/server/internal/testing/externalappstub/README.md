# Sample external app

This in-memory app drives the [external app guide](../../../../../docs/api/external-apps.md)
and end-to-end tests. Run it from the repository root. Restarting clears grants.

```sh
APP_ENV=development go run -trimpath ./services/server/internal/testing/externalappstub/cmd/external-app-stub
```

Run the store in development mode too. Open `https://localhost:4451` (self-signed).
The client metadata URL is `http://localhost:4450/client.json`. Local webhooks use
`http://localhost:4450/webhooks/<id>`. Outside development supply a public HTTPS
`-public-url` and, if separate, `-webhook-url`.

- **Change permissions** requests a new grant within the `-scopes` limit.
- **Simulate refresh token reuse** invalidates the family and reports `reauthorization_required`.
- **Open note** edits `note` in `app_<handle>`. Available owners depend on scopes.
  Store ID 0 denotes the shop. Concurrent owner edits require review before saving.
- Tests use `New`, `Handler` and `Run`, then `Stores`, `Get`, `Refresh`,
  `SimulateReuse`, `Note`, `SaveNote` and `Revoke`.
