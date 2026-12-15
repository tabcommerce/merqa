# Merqa third-party notices

Copyright 2026 Merqa contributors

The Merqa server and native operations wrapper are licensed under the
Apache License, Version 2.0 (LICENSE). The compiled Admin, renderer and
theme development CLI are covered separately by LICENSE-BINARIES. The
Base theme uses MIT and the WordPress migrator uses GPL-2.0-or-later.

The setup IP certificate client includes ACMEz v3 (Copyright 2020 Matthew Holt, Apache-2.0). See LICENSE.

The following bundled sources and assets retain their original terms. The
Merqa source and binary licenses do not replace those terms.

- The storefront runtime includes morphdom 2.7.8, copyright Patrick Steele-Idem
  (MIT). See `packages/go/domain/storefront/runtime/vendor/morphdom-LICENSE`.
- Base includes Lucide icons with Feather contributions by Cole Bemis (ISC and
  MIT). See `packages/go/starter/theme/assets/icons-LICENSE.txt` for credits
  and terms. Barlow, Fraunces, Geist, Instrument Sans, Inter and Newsreader
  are distributed under SIL Open Font License 1.1. See
  `packages/go/starter/theme/assets/fonts-OFL.txt`.

## Separately distributed components

The Liquid implementation and schema validator are part of the compiled
renderer. The server source does not include or link them. The renderer
and Theme CLI archives include the full copyright and license notices in
`THIRD_PARTY_NOTICES`. Native packages preserve the renderer notices in
`notices/merqa-render-<os>-<arch>.txt` and the Admin notices in
`notices/admin-dist.txt`. Keep these files with the binaries when redistributing
them, along with the notices for any other bundled dependencies.
