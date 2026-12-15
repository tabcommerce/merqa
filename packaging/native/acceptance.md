# Native install checks, 2026-12-13

Ran on x86-64 using disposable systemd containers, local release mirrors and test names in /etc/hosts. No release or image was published.

| Distribution | PostgreSQL 18 source | Proxy install, repeat, reboot | Backup, restore, upgrade, rollback, uninstall |
| --- | --- | --- | --- |
| Ubuntu 22.04 | PGDG | Pass | Pass |
| Ubuntu 24.04 | PGDG | Pass | Pass |
| Ubuntu 26.04 | Distribution | Pass | Pass |
| Debian 12 | PGDG | Pass | Pass |
| Debian 13 | Distribution | Pass | Pass |

- Reinstall kept the same settings checksum. Reboot used container restart. The upgrade fixture repackaged the build as v2, then deliberately failed startup in a third release. All five returned to v2 and the previous database. Restore used a backup from another machine with 57 media files. Default uninstall kept the data. A separate purge removed it.
- An Ubuntu 26.04 system with nginx and an existing PostgreSQL cluster passed the empty-store install. The nginx config hash, running service and neighboring database witness row were unchanged. PostgreSQL 17 failed export at `pg_get_sequence_data`.
- Pebble 2.6.0 validated TLS-ALPN-01, one and two names, live domain addition and removal, rejection of unknown names, HTTP redirect and replacement of a near-expiry cache fixture. The floating Pebble image omitted the order Location on finalization, which Go autocert could not follow. No public CA was contacted.
- Invalid DNS, occupied ports and a corrupt archive failed before installation. Generated role passwords, setup token and sealing keys were absent from service journals and process arguments checked on the TLS machine.
- Linux trial passed start, stop, backup, restore and upgrade without sudo. Linux ARM64 and Apple silicon macOS were cross-built only. No real payment was attempted.
