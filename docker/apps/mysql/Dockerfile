# MySQL du catalogue des Services (le vrai MySQL, à côté de MariaDB).
#
# Image officielle corrigée : elle embarque MySQL Shell (mysqlsh, inutile au
# service, avec ses bibliothèques Python en retard de correctifs) et un gosu
# compilé avec un Go ancien. On retire le premier, on recompile le second
# avec un Go à jour, et on applique les mises à jour d'Oracle Linux.
# Rien d'autre ne change : point d'entrée, variables et utilisateur 999 de
# l'image officielle.
# Étiquette publiée : <MYSQL_TAG>-<date>-<commit>, jamais réécrite ; la CI
# construit chaque version maintenue (9.7, 8.4) avec --build-arg MYSQL_TAG.
ARG MYSQL_TAG=9.7.4
ARG GO_TAG=1.27.4-alpine
ARG GOSU_VERSION=1.20

FROM golang:${GO_TAG} AS gosu
ARG GOSU_VERSION
RUN CGO_ENABLED=0 GOBIN=/out go install -trimpath -ldflags="-s -w" github.com/tianon/gosu@${GOSU_VERSION}

FROM mysql:${MYSQL_TAG}
RUN microdnf -y remove mysql-shell \
 && microdnf -y update \
 && microdnf clean all \
 && rm -rf /var/cache/yum /var/cache/dnf
COPY --from=gosu /out/gosu /usr/local/bin/gosu
RUN gosu --version && gosu nobody true
