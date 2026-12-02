# get.<domaine> : la CLI betorun pour tous (binaires + script d'installation),
# servie par cmd/betorun-get (bibliothèque standard seule) derrière le Caddy
# de prod. Image finale scratch : ce serveur, install.sh et les binaires.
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
RUN go build -trimpath -ldflags "-s -w" -o /out/betorun-get ./cmd/betorun-get

FROM scratch
COPY --from=build /out/betorun-get /betorun-get
COPY scripts/install.sh /srv/install.sh
COPY --from=build /out/cli /srv/cli
USER 10001:10001
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s CMD ["/betorun-get", "-healthcheck"]
ENTRYPOINT ["/betorun-get"]
