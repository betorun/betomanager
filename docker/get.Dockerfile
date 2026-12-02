# get.<domaine> : la CLI betorun pour tous (binaires + script d'installation),
# servie par un Caddy minimal derrière le Caddy de prod (docker/get/Caddyfile).
#
#   docker build -f docker/get.Dockerfile --build-arg VERSION=v0.1.0 \
#     --build-arg API_URL=https://api.example.com/kmanager/v1 .
FROM golang:1.27.4-alpine3.23 AS build
ARG VERSION
ARG API_URL=
ARG GOMAXPROCS=
ARG GOMEMLIMIT=
ARG GOFLAGS=
RUN test -n "${VERSION}" || { echo "VERSION attendue (ex. v0.1.0)" >&2; exit 1; }
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
ENV CGO_ENABLED=0
RUN set -eu; out="/out/cli/${VERSION}"; mkdir -p "${out}"; \
    pkg=github.com/thekrauss/kubemanager/internal/cli; \
    for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do \
      os="${target%/*}"; arch="${target#*/}"; bin="betorun_${VERSION}_${os}_${arch}"; \
      [ "${os}" = windows ] && bin="${bin}.exe"; \
      GOOS="${os}" GOARCH="${arch}" go build -trimpath \
        -ldflags "-s -w -X ${pkg}.Version=${VERSION} -X ${pkg}.DefaultAPIURL=${API_URL}" \
        -o "${out}/${bin}" ./cmd/betorun; \
    done; \
    (cd "${out}" && sha256sum betorun_* > SHA256SUMS); \
    printf '%s\n' "${VERSION}" > /out/cli/latest

FROM caddy:2.10.2-alpine
COPY docker/get/Caddyfile /etc/caddy/Caddyfile
COPY scripts/install.sh /srv/install.sh
COPY --from=build /out/cli /srv/cli
# Copie sans la capacité de fichier cap_net_bind_service de l'image officielle :
# avec cap_drop ALL, le noyau refuse d'exécuter un binaire qui l'exige.
RUN cp /usr/bin/caddy /usr/bin/caddy.tmp && mv /usr/bin/caddy.tmp /usr/bin/caddy
# Caddy sans droits : ports > 1024, données et configuration en mémoire.
ENV XDG_DATA_HOME=/tmp XDG_CONFIG_HOME=/tmp
USER 10001:10001
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s CMD wget -q -O /dev/null http://127.0.0.1:8080/cli/latest || exit 1
