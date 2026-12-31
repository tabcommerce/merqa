FROM golang:1.27.5-bookworm@sha256:d4287285014a0f2664e06158c254c19ac707abbdc2120e66cf6a5b6b6d29ed8f AS server
WORKDIR /src
COPY go.work go.work.sum ./
COPY packages/go packages/go
COPY services services
COPY packaging/native/directory-keys.pub ./directory-keys.pub
ARG MERQA_DIRECTORY_KEYS
# Keep the public key list inside a single linker argument.
RUN MERQA_DIRECTORY_KEYS="${MERQA_DIRECTORY_KEYS-$(cat directory-keys.pub)}" && \
    case "$MERQA_DIRECTORY_KEYS" in *[[:space:]]*) echo 'Whitespace in MERQA_DIRECTORY_KEYS' >&2; exit 1;; esac && \
    stamp=$(find packages/go services -type f -print0 | sort -z | xargs -0 sha256sum | sha256sum | cut -d' ' -f1) && \
    CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags "-s -w -X tabcommerce.io/platform/renderworker.build=$stamp -X tabcommerce.io/api/internal/modules/externalapps.directoryKeyList=$MERQA_DIRECTORY_KEYS" -o /bin/merqa-server ./services/server/cmd/merqa-server

FROM debian:bookworm-slim@sha256:e67eeead736ff7bbe258ef088bff683635c561b1fcfefad0806c1df4ab49ce0e
RUN apt-get update && apt-get install -y --no-install-recommends qpdf=11.3.0-1+deb12u1 libjpeg-turbo-progs=1:2.1.5-2 imagemagick-6.q16=8:6.9.11.60+dfsg-1.6+deb12u17 chromium-headless-shell fonts-liberation curl ca-certificates && rm -rf /var/lib/apt/lists/* \
    && install -d -o 10001 -g 10001 /var/lib/merqa /var/lib/merqa/assets /app/assets \
    && install -d -m 0700 -o 10001 -g 10001 /var/lib/merqa/assets.private /app/assets.private
WORKDIR /opt/merqa
COPY --from=server /bin/merqa-server /usr/local/bin/
COPY components/merqa-render /usr/local/bin/
COPY components/admin admin
COPY components/LICENSE components/LICENSE-BINARIES components/THIRD_PARTY_NOTICES.md components/components.json ./
COPY components/notices notices
COPY sample-store sample-store
COPY packaging/compose compose
COPY db/migrations db/migrations
COPY db/roles db/roles
ENV ADMIN_DIST_DIR=/opt/merqa/admin MIGRATIONS_DIR=/opt/merqa/db/migrations ASSETS_DIR=/var/lib/merqa/assets MERQA_LEASE_DIR=/var/lib/merqa/run
USER 10001:10001
RUN merqa-server store check-sample
VOLUME ["/var/lib/merqa"]
HEALTHCHECK --interval=60s --start-period=30s --timeout=5s --retries=3 CMD ["merqa-server", "healthcheck"]
ENTRYPOINT ["merqa-server"]
CMD ["serve"]
