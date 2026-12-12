# Image Keycloak de Bisorun (ADR 0023) : dérivée de l'image officielle,
# utilisateur keycloak (1000), jamais root ; HTTP sur 8080 (TLS terminé par
# le cluster). Base PostgreSQL gérée (CloudNativePG) fournie par la
# plateforme, lue dans KC_DB_URL_HOST, KC_DB_URL_PORT, KC_DB_USERNAME,
# KC_DB_PASSWORD (variables : rien dans les arguments du processus).
# Une seule instance (KC_CACHE=local, réglé au démarrage). Construite par la CI, étiquette figée.
#
# Premier administrateur : aucun compte au démarrage. L'extension
# bisorun-setup sert /realms/master/bisorun-setup, ouverte par le jeton de la
# console (BISORUN_SETUP_TOKEN) : le client y choisit son identifiant et son
# mot de passe. La page de bienvenue de Keycloak ne crée un administrateur
# que depuis localhost : derrière le proxy, elle ne le peut pas.
ARG KEYCLOAK_TAG=26.8.2
# Guava de Keycloak 26.8.2 (33.6.0) : faille HIGH corrigée en 33.7.2.
# À retirer dès que Keycloak embarque une version corrigée.
ARG GUAVA_VERSION=33.7.2-jre

FROM maven:3.9-eclipse-temurin-21 AS setup
WORKDIR /src
COPY setup/pom.xml .
# Plugin par son nom complet : le raccourci « dependency: » passe par les
# métadonnées des groupes de plugins. Téléchargements réessayés : Maven
# Central a déjà coupé des transferts depuis la CI.
ENV MVN_RETRY="-Daether.transport.http.retryHandler.count=5 -Daether.connector.http.connectionMaxTtl=25"
RUN for i in 1 2 3; do mvn -q -B $MVN_RETRY org.apache.maven.plugins:maven-dependency-plugin:3.8.1:resolve org.apache.maven.plugins:maven-dependency-plugin:3.8.1:resolve-plugins && exit 0; sleep 15; done; exit 1
COPY setup/src src
RUN mvn -q -B package
ARG GUAVA_VERSION
RUN for i in 1 2 3; do mvn -q -B $MVN_RETRY org.apache.maven.plugins:maven-dependency-plugin:3.8.1:copy -Dartifact=com.google.guava:guava:${GUAVA_VERSION} -DoutputDirectory=/out && exit 0; sleep 15; done; exit 1

FROM quay.io/keycloak/keycloak:${KEYCLOAK_TAG} AS official

# Correctifs du système publiés après l'image officielle : elle est bâtie sur
# UBI micro, sans gestionnaire de paquets ; dnf travaille sur sa racine
# depuis une UBI complète (méthode de la documentation de Keycloak).
FROM registry.access.redhat.com/ubi9/ubi AS patch
COPY --from=official / /mnt/rootfs
RUN set -eux; \
    dnf --installroot /mnt/rootfs --releasever 9 --setopt install_weak_deps=false --nodocs -y update; \
    dnf --installroot /mnt/rootfs clean all; \
    rm -rf /mnt/rootfs/var/cache/dnf

FROM scratch AS base
COPY --from=patch /mnt/rootfs /
ENV PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin \
    LANG=en_US.UTF-8 \
    KC_RUN_IN_CONTAINER=true

FROM base AS build
COPY --from=setup /out/ /tmp/guava/
RUN set -eux; \
    old="$(ls /opt/keycloak/lib/lib/main/com.google.guava.guava-*.jar)"; \
    cp /tmp/guava/guava-*.jar "$old"; \
    chown 1000:0 "$old"; \
    rm -rf /tmp/guava
COPY --from=setup --chown=1000:0 /src/target/bisorun-setup.jar /opt/keycloak/providers/bisorun-setup.jar
USER 1000
ENV KC_DB=postgres \
    KC_HEALTH_ENABLED=true
RUN /opt/keycloak/bin/kc.sh build

FROM base
COPY --from=build /opt/keycloak/ /opt/keycloak/
# Adresse : déduite de la requête (en-têtes X-Forwarded-* du cluster), si
# bien que l'adresse automatique et le domaine du client fonctionnent tous
# deux sans reconfiguration. Le cluster ne route que les hôtes connus.
ENV KC_DB_URL_DATABASE=app \
    KC_HTTP_ENABLED=true \
    KC_HTTP_PORT=8080 \
    KC_PROXY_HEADERS=xforwarded \
    KC_HOSTNAME_STRICT=false \
    KC_CACHE=local
USER 1000
EXPOSE 8080
ENTRYPOINT ["/opt/keycloak/bin/kc.sh"]
CMD ["start", "--optimized"]
LABEL org.opencontainers.image.title="bisorun-keycloak" \
      org.opencontainers.image.description="Keycloak pour Bisorun : non root, base PostgreSQL gérée, mise en service protégée"
