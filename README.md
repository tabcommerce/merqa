# Merqa

Self-hosted commerce for a single store: one Go server, one PostgreSQL 18 database, and your own Stripe or PayPal account. Merqa includes a built-in Admin MCP server and a WooCommerce-compatible ERP API so assistants and warehouse systems can work against the same shop.

[Live Demo](https://merqa.app/#try) · [Install](docs/self-hosting/install.md) · [Admin MCP](docs/self-hosting/admin-mcp.md) · [Architecture](ARCHITECTURE.md) · [Docs](docs/self-hosting/README.md)

[Back up and restore](docs/self-hosting/backup-and-restore.md) · [Build the server](docs/self-hosting/build-from-source.md) · [API guide](docs/api/integrations.md)

## Quick install

**Production (native).** On Ubuntu 22.04, 24.04 or 26.04 LTS, or Debian 12 or 13, with a public address and DNS pointed at the server:

```sh
curl --proto '=https' -fsS https://downloads.merqa.app/install.sh -o install.sh
less install.sh
sudo sh install.sh shop.example.com
```

Open `https://shop.example.com` and Admin at `/admin`. Full steps: [server installation guide](docs/self-hosting/install.md#guided-setup-on-a-new-server).

**Local trial.** On Linux (x86-64 or ARM64) or an Apple silicon Mac, with curl and Python 3.10 or later, from a writable directory (no sudo):

```sh
curl --proto '=https' -fsS https://downloads.merqa.app/install.sh -o install.sh
less install.sh
sh install.sh
cd merqa
./merqa status
```

Open the private shop and Admin links the installer prints, add a sample product, and check out with the test payment method. Run `./merqa stop` to stop. The [latest native release](https://downloads.merqa.app/latest) may lag behind this branch.

Public Docker images are not published yet. For production self-hosting, use the native installer above. Compose and 1Panel paths are documented for when you supply a local image tag; see [Docker Compose](docs/self-hosting/install.md#docker-compose).

## Open source and binaries

| Component | License | Notes |
|---|---|---|
| `merqa-server` | [Apache-2.0](LICENSE) | Open-source Go commerce engine in this repository |
| Native ops scripts (`packaging/native/merqa`, installed as `merqa`) | [Apache-2.0](LICENSE) | Open-source host operations wrapper |
| Other first-party source in this repository | [Apache-2.0](LICENSE) | Unless a directory states otherwise |
| Base theme | [MIT](packages/go/starter/LICENSE) | Open-source starter theme |
| Store Admin | [LICENSE-BINARIES](LICENSE-BINARIES) | Free closed-source precompiled binary |
| `merqa-render` | [LICENSE-BINARIES](LICENSE-BINARIES) | Free closed-source precompiled binary |
| Theme CLI | [LICENSE-BINARIES](LICENSE-BINARIES) | Free closed-source precompiled binary |

Binary components are free for commercial self-hosted single stores: no license key, no online activation. You may not redistribute them separately or resell managed hosting / SaaS of them. See [LICENSE-BINARIES](LICENSE-BINARIES) and [third-party notices](packaging/THIRD_PARTY_NOTICES.md).

## Admin MCP

`merqa-server` exposes [MCP Streamable HTTP](https://modelcontextprotocol.io/specification/2025-11-25/basic/transports) at `/mcp` on the canonical Admin origin (for example `https://shop.example.com/mcp`). It is built into the engine: no separate process, plugin or sidecar. Responses are stateless JSON. Connect with an owner key or an OAuth client that supports public client ID metadata documents (CIMD), resource discovery and authorization code with PKCE S256. Pass the full MCP URL as `resource` when requesting scopes and redeeming the code. Clients limited to legacy SSE or stdio need a compatible transport.

Create a scoped Bearer key (`mq_api_…`) in Admin under **Settings › Integrations**. Start with read-only scopes. Safe defaults for writes include draft product and discount creation; the connection cannot capture or refund payments, cancel orders or permanently delete catalog records.

```sh
codex mcp add merqa --url https://shop.example.com/mcp --bearer-token-env-var MERQA_API_KEY
```

Guides: [self-hosting Admin MCP](docs/self-hosting/admin-mcp.md) · [published docs](https://merqa.app/docs/integrations/admin-mcp/) · [wire contract](packages/contracts/admin-mcp.md)

## Build from source

The server builds without the private repositories. Use the toolchain in [go.work](go.work).

```sh
CGO_ENABLED=0 go build -trimpath -buildvcs=false -o merqa-server ./services/server/cmd/merqa-server
```

Official packages include both the Admin and the theme renderer. The [component lock](packaging/artifacts.lock.json) specifies their exact sizes, versions and SHA-256 digests. To stage from a verified mirror, set `MERQA_ARTIFACTS_DIR` to an absolute directory containing those archives.

## Verify a checkout

Install Go, Node.js 26, pnpm 10.34.6, Python 3 and the native test tools listed in [CI](.github/workflows/verify.yml). Run from the repository root.

```sh
pnpm install --frozen-lockfile
pnpm verify:source
```

The source check builds the server, runs the static checks, checks the API
definitions, runs the web tests, vets the Go workspace and tests the
commerce, CEL and platform packages. It also runs PostgreSQL regressions for
checkout expiry, refund stock recovery, scheduling, owner downloads and full
store restoration, plus offline native operations tests. It requires no
private archives. See [verification coverage](packages/contracts/verification/README.md).

To run the full suite, set `MERQA_ARTIFACTS_DIR` to the directory of verified
archives and run `pnpm verify`. This also exercises the renderer, Base theme
and store services.

Database tests use an isolated PostgreSQL 18 instance. Run `pnpm test:db down` after testing. Keep production credentials out of development environments.

## Get involved

See [Contributing](CONTRIBUTING.md) for bug reports and pull requests.
Please [report vulnerabilities privately](SECURITY.md).

## License

The server, native operations wrapper and other first-party source in this repository are licensed under the [Apache License 2.0](LICENSE) unless otherwise specified. The Base theme uses [MIT](packages/go/starter/LICENSE).

The compiled Admin, renderer and theme development CLI have a separate [binary license](LICENSE-BINARIES). See the [third-party notices](packaging/THIRD_PARTY_NOTICES.md) for dependencies.
