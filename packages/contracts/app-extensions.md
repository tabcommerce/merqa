# External app capabilities

These optional members of `merqa` extend [external app metadata](external-apps.md)
version 1. The metadata size, duplicate member and owner approval rules apply.
The example uses an illustrative public key. Generate a distinct key for each app.

```json
{
  "manifest_version": 1,
  "embed": { "url": "https://apps.example.com/hello/admin", "protocol": 1 },
  "registry": {
    "url": "https://releases.example.com/hello/latest.json",
    "public_key": "11qYAYKxCrfVS_7TyWQHOg7hcvPapiMlrwIaaPcHURo"
  }
}
```

Read capabilities from the current installation's approved metadata snapshot,
bound to its exact `client_id`. Changes to the registry URL, signing key or
embed declaration require approval. Existing snapshots without these members
grant no such capabilities. Ignore unknown metadata at the document and
`merqa` levels as before. Reject unknown members inside `embed` and `registry`.

## Admin entry

Both `url` and the integer `protocol` (currently 1) are required in `embed`.
The URL follows the client ID syntax, with a root or empty path also allowed.
Require the exact client origin including scheme and effective port. HTTPS
uses port 443. The existing loopback HTTP exception applies only in development.
Reject user information, query strings and fragments. Never include credentials
in a launch URL. The external `app_url` grants no embedding permission.

## Signed extension registry

A registry has one exact `url` and a 32-byte Ed25519 `public_key` in unpadded
base64url. The registry and asset origins may differ from the app origin.
Both follow the URL syntax above without the same-origin requirement. Fetch
the registry with an unauthenticated GET accepting JSON, no redirects or
proxies, a ten-second deadline and public IP pinning for HTTPS. Require
HTTP 200 and `application/json`. Only development mode permits loopback HTTP.

The endpoint serves a single JSON object up to 4 MiB with exactly two string
members. `payload` encodes the UTF-8 release JSON bytes (at most 2 MiB) and
`signature` encodes an Ed25519 signature over those exact bytes. Both use
unpadded base64url. Verify the signature before interpreting the release.
Reject unknown or duplicate fields. Bind the exact client ID even when
multiple apps trust the same key. Reject sequence rollback during activation.

```json
{
  "client_id": "https://apps.example.com/hello/client.json",
  "sequence": 1,
  "version": "1.0.0",
  "asset_url": "https://cdn.example.com/hello/1.0.0/",
  "files": {
    "blocks/greeting.liquid": "{% render 'greeting' %}",
    "snippets/greeting.liquid": "<strong>Hello</strong>",
    "locales/en.default.json": "{}",
    "checkout/delivery.txt": "Dispatch within two working days",
    "schema/greeting.json": "{}"
  }
}
```

All five fields are required. `sequence` is a positive signed 64-bit integer.
`version` matches `^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`. The asset base URL may
end in a slash. Publish immutable versioned assets there. The engine stores
the reference and leaves JavaScript, CSS and images on the publisher's CDN.
A signature covers the URL and the files in the payload. It does not ensure
integrity of subsequent responses from that CDN.

To load scripts, use a dedicated HTTPS directory for each immutable release,
for example `https://cdn.example.com/hello/1.0.0/`. Serve assets directly
without redirects. CSP path checks do not apply to redirected requests.
Use nonempty path segments of ASCII letters, digits, dots, underscores,
hyphens, tildes or plus signs. Dot segments, encoded paths and origin roots
grant no script access. The host appends a trailing slash when absent.
Development also permits HTTP on localhost or IPv4 loopback. See
[placement rendering](app-placements.md#rendering) for the per-page policy.

Supply 1–128 UTF-8 files of at most 256 KiB each, including at least one
block or checkout message. Use a single directory and a filename with an
ASCII alphanumeric initial, followed by ASCII letters, digits, underscores,
dots or hyphens (up to 120 characters including extension). No double dots,
nested paths, links or NUL bytes. Use `blocks/*.liquid`, `snippets/*.liquid`,
`locales/*.json`, `schema/*.json` and `checkout/*.txt`. JSON files must
contain valid JSON.
Match optional block schemas by basename, such as `schema/greeting.json`
for `blocks/greeting.liquid`.

Use ordinary theme Liquid and the existing theme rendering rules. Treat app
code and external assets as publisher-controlled content. Never pass Admin
credentials to a theme.

## Hosted checkout

A package may also contain only `checkout/*.txt` entries. Each entry is a
plain text message for the order summary, shipping information or thank-you
page, up to 2,048 UTF-8 bytes. Reject blank text, angle brackets, Liquid
openers (`{{` and `{%`), format characters and controls except LF. Always
escape the displayed text. Checkout does not evaluate templates or execute
publisher scripts. Messages cannot change prices, payments or order submission.

## Packaging and development

From the repository root, generate a private seed file outside the package
directory. Put the printed public key in the client metadata. Keep the seed
private and use the same key for subsequent releases.

```sh
pack=./packages/go/platform/externalapp/cmd/extension-pack
go run "$pack" -generate-key -key "$HOME/hello.key"
go run "$pack" -key "$HOME/hello.key" -dir ./hello-extension \
  -client-id https://apps.example.com/hello/client.json \
  -sequence 1 -version 1.0.0 -asset-url https://cdn.example.com/hello/1.0.0/ > latest.json
```

In development, set `MERQA_EXTENSION_DEV_DIR` on the store to load signed
files locally. Name each file with the lowercase hexadecimal SHA-256 digest
of the exact client ID followed by `.json`. Use the same registry declaration,
key and package format. A missing or invalid file fails the load. There is
no remote fallback while this override is active. Pass `-development` to
the packer to allow loopback HTTP in the release. Production ignores the
directory override.

## Local activation

A single OAuth installation binds the publisher to the approved metadata.
First-party and private apps use the same path. Registration with an official
service is optional. The store checks after exchange, at startup and every six
hours. Reauthorization with the same source keeps the existing version and
sequence floor. A different publisher key or release endpoint resets the cache
after approval. Uninstall prevents reads immediately. Reinstall creates a fresh
installation ID, so stale placements cannot reappear.

The store verifies the envelope before taking a database lock. It then checks
the installation revision and release generation again. It caches the current
and previous text packages in local PostgreSQL. Files and their asset base move
together. An equal sequence must describe the same release. A failed check,
changed installation or lower sequence cannot replace the active copy.
Validation covers package structure and JSON. Liquid evaluation belongs to a
capable renderer. A failed public render retries without the extensions.

Use `GET /api/v1/external-apps/{id}/release` for the installation revision,
release generation, version, sequence, previous version and paused flag.
Generation zero means no local package yet. Send `POST` to the same path
with `expected_revision`, `expected_generation`, a unique `idempotency_key`
(1–96 printable ASCII characters without spaces) and an `action`.

- `check` requests an asynchronous refresh when updates are enabled.
- `pause` freezes the current version.
- `rollback` switches to the previous release and pauses updates.
- `resume` returns to the last verified high-water version and requests a check.

Repeat the identical command with the same owner and key for the original
response. A stale generation or changed intent conflicts. Refresh the status
after a check. No registry call occurs on the render path. The browser uses
the publisher's asset base even when the registry is temporarily unavailable.
