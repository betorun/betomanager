# NATS (avec JetStream) du catalogue des Services (ADR 0026).
#
# Binaire de l'image officielle « scratch » (aucune faille connue), posé sur
# un Alpine mis à jour à la construction : l'image officielle « alpine »
# traîne des correctifs (busybox, openssl) que la reconstruction hebdomadaire
# reprend ici. Le shell et wget servent au script de démarrage et à la sonde.
# Étiquette publiée : <NATS_TAG>-<date>-<commit>, jamais réécrite.
ARG NATS_TAG=2.15.3
ARG ALPINE_TAG=3.22

FROM nats:${NATS_TAG}-scratch AS official

FROM alpine:${ALPINE_TAG}
RUN apk upgrade --no-cache \
 && addgroup -g 1000 nats \
 && adduser -D -H -u 1000 -G nats -s /sbin/nologin nats \
 && mkdir -p /data \
 && chown 1000:1000 /data
COPY --from=official /nats-server /usr/local/bin/nats-server
COPY --chmod=0755 bisorun-nats.sh /usr/local/bin/bisorun-nats
USER 1000
WORKDIR /data
EXPOSE 4222
ENTRYPOINT ["/usr/local/bin/bisorun-nats"]
