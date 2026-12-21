# Merqa

Merqa runs one online store with one server and one PostgreSQL database. Merchants use their own Stripe and PayPal accounts. Products, inventory, customers, orders and the payment ledger live in the store database.

[Install a store](docs/self-hosting/install.md) · [Back up and restore](docs/self-hosting/backup-and-restore.md) · [Architecture](ARCHITECTURE.md) · [Build the server](docs/self-hosting/build-from-source.md) · [API guide](docs/api/integrations.md)

## Try Merqa

[Explore the demo](https://merqa.app/#try) or run a sample store on Linux
(x86-64 or ARM64) or an Apple silicon Mac. The native package includes
the server, Admin, theme renderer and a sample shop with test payments.
The server is [Apache-2.0 licensed](LICENSE). The Admin and renderer are
free to use under the [binary license](LICENSE-BINARIES).

The [latest native release](https://downloads.merqa.app/latest) may lag
behind this branch. For a local trial, use a writable directory with curl
and Python 3.10 or later. Download and review the installer first.

```sh
curl --proto '=https' -fsS https://downloads.merqa.app/install.sh -o install.sh
less install.sh
```

Then run it without sudo. For a public store, follow the
[server installation guide](docs/self-hosting/install.md#guided-setup-on-a-new-server).

```sh
sh install.sh
cd merqa
./merqa status
```

Open the local shop link, add a sample product to the cart and check out
with the test payment method. Use the private Admin link to find the order.
Keep both links private. Run `./merqa stop` to stop the trial.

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
commerce, CEL and platform packages. It requires no private archives.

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
