# VictoriaMetrics pour Bisorun (ADR 0023) : base de métriques compatible
# Prometheus (PromQL, remote_write, import). Binaire officiel, utilisateur
# 1000. Point d'entrée bisorun-vm (setup/) : VictoriaMetrics sur
# 127.0.0.1:8428, relayé sur 8080 derrière une authentification Basic dont
# les identifiants sont générés dans le conteneur (/_bisorun/setup, jeton de
# la console). Réglages du client par variables VM_<drapeau>
# (VM_retentionPeriod…).
ARG VM_TAG=v1.157.0

FROM golang:1.27.4-alpine3.23 AS setup
WORKDIR /src
COPY setup/ ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/bisorun-vm .

FROM victoriametrics/victoria-metrics:${VM_TAG} AS vm

FROM alpine:3.24
# Correctifs Alpine publiés depuis l'image de base.
RUN apk upgrade --no-cache \
    && install -d -o 1000 -g 1000 -m 0750 /storage
COPY --from=vm /victoria-metrics-prod /usr/local/bin/victoria-metrics
COPY --from=setup /out/bisorun-vm /usr/local/bin/bisorun-vm
USER 1000:1000
# Rétention par défaut : 1 mois (le client la change par VM_retentionPeriod).
ENV VM_retentionPeriod=1
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/bisorun-vm"]
