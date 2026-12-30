# Contributing to Merqa

Merqa runs one store per server and database. The server, store APIs, Base
theme and native operations script live here. The compiled Admin, renderer
and theme CLI are maintained separately. You can report problems with
those components here too.

[The agent guide](AGENTS.md) links to the engineering skills in this checkout.
Each skill is a standalone Markdown file. You can follow it without an agent
or a plugin. Run `node --test scripts/ci/check-skills.test.mjs` after changing
the guide or skills.

## Report a problem

For security issues, follow the [private reporting instructions](SECURITY.md).
For other bugs, include the release or commit, your operating system, the
smallest steps that reproduce the issue, and what you expected to happen.
Use sample products and test payments. Remove customer details, private links
and credentials from logs and screenshots.

## Change the server

1. Fork the repository and create a branch. Follow [Build from source](docs/self-hosting/build-from-source.md)
   for prerequisites. Run Go commands from the repository root with `GOFLAGS=-trimpath`.
2. Add a test that demonstrates the problem. Keep the change focused and
   update the relevant [API](docs/api/integrations.md) or
   [self-hosting](docs/self-hosting/README.md) documentation when behavior changes.
3. Run the [verification steps](README.md#verify-a-checkout). Use a disposable
   database and test credentials. Stop the test database afterwards.
4. Open a pull request describing the effect on a store, how you tested it
   and any upgrade or recovery steps. Call out checks you could not run.

When adding a dependency or asset, include its source, license and any
required notices. Keep generated files in sync with their inputs.

## Documentation

Write public documentation in English and link to files available in this
checkout. Keep internal plans and operator notes out of public Markdown.
The [interface glossary](packages/web/i18n/GLOSSARY.md) keeps translated terms
in their locale columns. Run `node scripts/ci/check-public-docs.mjs` to check
for Han characters outside the Chinese translation column and private references.
When changing database tables or pool defaults, update the
[architecture guide](ARCHITECTURE.md) and the relevant service documentation.
