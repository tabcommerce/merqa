# Build and replace the server

Applies to: Self-hosted

For a native Linux installation, you can build the server from the public source and keep the official renderer and admin files. You need Git, the Go toolchain listed in `go.work`, and the source tag for your installed release. Use a build machine with the same operating system and CPU architecture as the store.

## Build the matching release

Read the version on the store with `sudo cat /opt/merqa/current/VERSION`. In a clean checkout of the public repository, set `tag` to the corresponding published release tag. Stop if that tag is unavailable. The commands below assume you build on the store machine.

```sh
git switch --detach "$tag"
git describe --tags --exact-match
directory_keys=${MERQA_DIRECTORY_KEYS-$(cat packaging/native/directory-keys.pub)}
CGO_ENABLED=0 go build -trimpath -buildvcs=false \
  -ldflags "-X tabcommerce.io/platform/renderworker.build=$(git rev-parse HEAD) -X tabcommerce.io/api/internal/modules/externalapps.directoryKeyList=$directory_keys" \
  -o ./merqa-server ./services/server/cmd/merqa-server
```

If you customize the source, make and test those changes on the matching tag before building. Native builds include the official app and theme directory verification keys. To replace them, set [MERQA_DIRECTORY_KEYS](../../packages/contracts/external-apps.md#102-verification) at build time. An explicitly empty value disables trust in all directory signers. Browsing also requires a configured [directory URL](configuration.md).

## Replace the program

Schedule downtime and make an off-machine [backup](backup-and-restore.md). Keep the original program for rollback. Run these commands once per release, checking each step before continuing.

```sh
release=/opt/merqa/current
sudo sh -c 'cd /opt/merqa/current && sha256sum -c merqa-server.sha256'
sudo cp -p "$release/merqa-server" "$release/merqa-server.official"
sudo merqa stop
sudo install -m 755 ./merqa-server "$release/merqa-server.new"
sudo mv "$release/merqa-server.new" "$release/merqa-server"
sudo merqa start
sudo merqa status
```

Leave `merqa-render`, `admin/`, and the release manifests in place. Check the storefront and admin, send a test email and use your payment provider’s sandbox to test checkout. Check `sudo merqa logs` if startup fails.

## Restore the official program

For the same release, with no database changes, put back the saved executable.

```sh
sudo merqa stop
sudo mv /opt/merqa/current/merqa-server.official /opt/merqa/current/merqa-server
sudo merqa start
sudo merqa status
```

An [upgrade](upgrade.md) warns when the installed executable differs from the release digest and replaces it with the new official version. Rebuild any changes against the new tag.
