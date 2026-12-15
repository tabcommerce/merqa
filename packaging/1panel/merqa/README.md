# Merqa for 1Panel

Each instance runs one store with a private PostgreSQL 18 database and the
merchant's payment accounts. Load the matching image into Docker and tag it
`merqa:local`. The installation hook needs Node.js and Docker Compose on the host.

Proxy the HTTPS shop site to the configured loopback port and preserve Host.
Use `ADMIN_SETUP_TOKEN` from `private/.env` in the installation directory to
create the first owner. Back up this file and the asset volume with the database.

For previews, add an HTTPS site on the shop hostname at port 9443. Proxy it to
the preview loopback port (9080 by default), preserving Host including `:9443`.
Disable caching and URL logging on this site.
