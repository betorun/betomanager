# Grafana pour Bisorun (ADR 0023) : tableaux de bord, alertes. Image
# officielle (OSS), utilisateur 472, PostgreSQL géré par l'environnement
# (GF_DATABASE_*). Point d'entrée bisorun-grafana (setup/) : mot de passe
# initial tiré au hasard dans le conteneur, administrateur choisi par le
# client sur /_bisorun/setup (jeton de la console), relais vers Grafana.
#
# Correctifs en attendant la prochaine version officielle (à retirer dès
# qu'elle les embarque) :
# - serveur recompilé depuis les sources du tag, openfga 1.23.0
#   (CVE-2026-137181) ; seule adaptation : server/openfga-logger.patch ;
# - greffons de sources de données repris du catalogue grafana.com dans
#   leurs versions corrigées (sha256 vérifiés) ;
# - tempo et jaeger retirés (traces, sans version corrigée à date) :
#   installables depuis le catalogue de Grafana par le client.
ARG GRAFANA_TAG=13.3.2
ARG GRAFANA_COMMIT=b8e90ef2a99c8629339e7233a7a813456d87c075

FROM golang:1.27.5-alpine3.24 AS server
ARG GRAFANA_TAG
ARG GRAFANA_COMMIT
RUN apk add --no-cache git
WORKDIR /src
RUN git clone --quiet --depth 1 --branch "v${GRAFANA_TAG}" https://github.com/grafana/grafana.git . \
    && [ "$(git rev-parse HEAD)" = "${GRAFANA_COMMIT}" ]
COPY server/openfga-logger.patch /tmp/
RUN git apply /tmp/openfga-logger.patch \
    && go get github.com/openfga/openfga@v1.23.0 \
    && CGO_ENABLED=0 go build -buildvcs=false -trimpath \
        -ldflags "-X main.version=${GRAFANA_TAG} -X main.commit=${GRAFANA_COMMIT}" \
        -o /out/grafana ./pkg/cmd/grafana \
    && go clean -cache -modcache

FROM golang:1.27.5-alpine3.24 AS setup
WORKDIR /src
COPY setup/ ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/bisorun-grafana .

FROM alpine:3.23 AS plugins
RUN apk add --no-cache curl unzip
# id version sha256 (paquet linux-amd64 publié par grafana.com)
RUN set -eu; mkdir -p /out; \
    while read -r id ver sum; do \
      [ -n "$id" ] || continue; \
      curl -fsSL -o "/tmp/$id.zip" "https://grafana.com/api/plugins/$id/versions/$ver/download?os=linux&arch=amd64"; \
      echo "$sum  /tmp/$id.zip" | sha256sum -c -; \
      mkdir -p "/tmp/x/$id"; unzip -q "/tmp/$id.zip" -d "/tmp/x/$id"; \
      mv "/tmp/x/$id/$(ls "/tmp/x/$id")" "/out/$id"; \
    done <<'EOF'
grafana-postgresql-datasource 14.0.0 9960729a53c221cb4bead3e487d674ddaab1912ad7d59a69fd88145ef7202375
grafana-pyroscope-datasource 13.0.11 58a3a574ce405f53223f531046519bab1a9cf2103b537eb22ec2680631d7d9bc
loki 13.2.6 16d89034f3635b971ededb78c25e3eeefceccd8421353883dad122e4444f852b
mssql 13.1.0 4101c8d4d1ed50f406bb2ae1fbe00e3751298647cefa7c2a70342fa8b331b656
mysql 13.1.8 747a575d6dbeb576c23a0dfe866ec97c55c4c60fdea32ba9c3aedff471bb7c58
opentsdb 13.0.9 cd4b7a1c568baaca5a17139773b56cee7d80a5680a464d389f274903f27f5425
EOF

FROM grafana/grafana:${GRAFANA_TAG} AS fixed
USER root
# Correctifs Alpine publiés depuis l'image officielle.
RUN apk upgrade --no-cache
COPY --from=server /out/grafana /usr/share/grafana/bin/grafana
COPY --from=setup /out/bisorun-grafana /usr/local/bin/bisorun-grafana
RUN cd /usr/share/grafana/data/plugins-bundled \
    && rm -rf grafana-postgresql-datasource grafana-pyroscope-datasource loki mssql mysql opentsdb tempo jaeger
COPY --from=plugins /out/ /usr/share/grafana/data/plugins-bundled/
# Code, greffons et provisionnement en lecture seule pour Grafana (0777 dans
# l'image officielle) ; seul le disque du client (/var/lib/grafana) s'écrit.
RUN chown -R root:root /usr/share/grafana /etc/grafana /usr/local/bin/bisorun-grafana \
    && chmod -R u=rwX,go=rX /usr/share/grafana /etc/grafana \
    && chmod 0755 /usr/share/grafana/bin/grafana /usr/local/bin/bisorun-grafana \
    && find /usr/share/grafana/data/plugins-bundled -type f -name 'gpx_*' -exec chmod 0755 {} + \
    && rm -rf /usr/share/grafana/.aws /var/lib/grafana/plugins /var/cache/apk/* /tmp/* \
    && install -d -o 472 -g 0 -m 0750 /var/lib/grafana /var/log/grafana

# Image aplatie : l'ancien binaire et les greffons remplacés ne restent pas
# dans une couche.
FROM scratch
COPY --from=fixed / /
USER 472
WORKDIR /usr/share/grafana
ENV PATH=/usr/share/grafana/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin \
    GF_PATHS_CONFIG=/etc/grafana/grafana.ini \
    GF_PATHS_DATA=/var/lib/grafana \
    GF_PATHS_HOME=/usr/share/grafana \
    GF_PATHS_LOGS=/var/log/grafana \
    GF_PATHS_PLUGINS=/var/lib/grafana/plugins \
    GF_PATHS_PROVISIONING=/etc/grafana/provisioning \
    GF_USERS_ALLOW_SIGN_UP=false \
    GF_AUTH_ANONYMOUS_ENABLED=false \
    GF_ANALYTICS_REPORTING_ENABLED=false \
    GF_ANALYTICS_CHECK_FOR_UPDATES=false \
    GF_ANALYTICS_CHECK_FOR_PLUGIN_UPDATES=false \
    GF_DATABASE_TYPE=postgres \
    GF_DATABASE_SSL_MODE=require \
    GF_LOG_MODE=console
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/bisorun-grafana"]
