# Image Odoo de Bisorun (ADR 0023) : dérivée de l'image officielle (odoo),
# utilisateur odoo (100), jamais root ; port 8069 (HTTP et websocket, mode
# sans workers). Base PostgreSQL gérée (CloudNativePG) fournie par la
# plateforme ; fichiers (filestore) sur le disque /var/lib/odoo.
# Construite par la CI, étiquette figée.
ARG ODOO_TAG=20.0-20261203
FROM odoo:${ODOO_TAG} AS official

USER root

# Correctifs de sécurité de Debian/Ubuntu publiés après l'image officielle.
RUN set -eux; \
    apt-get update; \
    apt-get upgrade -y --no-install-recommends; \
    rm -rf /var/lib/apt/lists/*

COPY bisorun_setup /usr/local/share/bisorun/odoo-addons/bisorun_setup
COPY --chmod=0755 bisorun-entrypoint.sh /usr/local/bin/bisorun-entrypoint.sh
RUN set -eux; \
    chown -R root:root /usr/local/share/bisorun; \
    chmod -R go-w /usr/local/share/bisorun

# Image aplatie : l'image officielle déclare VOLUME /var/lib/odoo et
# /mnt/extra-addons ; containerd (k3s) y monterait des dossiers à root.
FROM scratch
COPY --from=official / /
ENV PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin \
    LANG=en_US.UTF-8 \
    ODOO_VERSION=20.0 \
    ODOO_RC=/tmp/bisorun-odoo.conf
USER odoo
EXPOSE 8069
ENTRYPOINT ["bisorun-entrypoint.sh"]
CMD ["odoo"]
LABEL org.opencontainers.image.title="bisorun-odoo" \
      org.opencontainers.image.description="Odoo pour Bisorun : non root, base PostgreSQL gérée, mise en service protégée"
