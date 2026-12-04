# Image Dolibarr de Bisorun (ADR 0023) : dérivée de l'image officielle
# (dolibarr/dolibarr), Apache sur le port 8080, utilisateur www-data (33),
# jamais root. Le code est en lecture seule pour l'application ; seuls le
# disque (/var/www/documents) et /etc/dolibarr lui appartiennent.
# Construite par la CI, étiquette figée.
ARG DOLIBARR_TAG=23.0.4-php8.4
FROM dolibarr/dolibarr:${DOLIBARR_TAG} AS official

USER root

# Correctifs de sécurité de Debian publiés après l'image officielle.
RUN set -eux; \
    apt-get update; \
    apt-get upgrade -y --no-install-recommends; \
    rm -rf /var/lib/apt/lists/*

RUN set -eux; \
    # Apache sans root : port 8080, fichiers d'exécution à www-data.
    sed -ri 's/^Listen 80$/Listen 8080/; s/^(\s*)Listen 443$/\1Listen 8443/' /etc/apache2/ports.conf; \
    sed -ri 's/<VirtualHost \*:80>/<VirtualHost *:8080>/' /etc/apache2/sites-available/000-default.conf; \
    a2enmod alias remoteip headers; \
    mkdir -p /var/run/apache2 /var/lock/apache2 /var/log/apache2 /etc/dolibarr; \
    chown -R www-data:www-data /var/run/apache2 /var/lock/apache2 /var/log/apache2 /etc/dolibarr; \
    chmod 0700 /etc/dolibarr; \
    # Code à root, en lecture seule pour www-data.
    chown -R root:root /var/www/html /var/www/scripts; \
    find /var/www/html /var/www/scripts -type d -exec chmod 0755 {} +; \
    find /var/www/html /var/www/scripts -type f -exec chmod go-w {} +; \
    # Modules externes sur le disque (custom est un VOLUME de l'image
    # officielle : le cluster n'en tient pas compte, le lien reste).
    rm -rf /var/www/html/custom; \
    ln -s /var/www/documents/custom /var/www/html/custom; \
    # Configuration sur le disque : écrite par l'installation de Dolibarr,
    # elle survit aux redémarrages (identifiant de l'instance compris).
    rm -rf /var/www/html/conf; \
    mkdir /var/www/html/conf; \
    ln -s /var/www/documents/.bisorun/conf.php /var/www/html/conf/conf.php; \
    # Valeurs imposées à l'assistant d'installation (écrites au démarrage).
    ln -s /etc/dolibarr/install.forced.php /var/www/html/install/install.forced.php

# Manifestes composer fidèles au contenu : Dolibarr livre des
# installed.json qui listent des dépendances de développement absentes du
# dossier vendor (phpunit, symfony/yaml…) ; Trivy les prendrait pour
# installées. On ne garde que les paquets présents.
COPY prune-composer.php /tmp/prune-composer.php
RUN find /var/www/html -path '*/vendor/composer/installed.json' -exec php /tmp/prune-composer.php {} + \
    && rm /tmp/prune-composer.php

COPY apache-bisorun.conf /etc/apache2/conf-available/zz-bisorun.conf
COPY php-bisorun.ini /usr/local/etc/php/conf.d/zz-bisorun.ini
COPY health.txt /usr/local/share/bisorun/health.txt
COPY cron.php /usr/local/share/bisorun/cron.php
COPY --chmod=0755 bisorun-entrypoint.sh /usr/local/bin/bisorun-entrypoint.sh
RUN a2enconf zz-bisorun

# Image aplatie : l'image officielle déclare VOLUME /var/www/html/custom et
# /var/www/documents. containerd (k3s) monte alors un dossier à root sur
# ces chemins — à travers le lien custom, sur le disque — et Dolibarr ne
# peut plus y installer de modules. Une instruction VOLUME ne s'annule pas :
# on repart de zéro avec le système de fichiers, sans la configuration.
FROM scratch
COPY --from=official / /
ENV PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin \
    PHP_INI_DIR=/usr/local/etc/php \
    APACHE_CONFDIR=/etc/apache2 \
    APACHE_ENVVARS=/etc/apache2/envvars
WORKDIR /var/www/html
STOPSIGNAL SIGWINCH
USER www-data
EXPOSE 8080
ENTRYPOINT ["bisorun-entrypoint.sh"]
CMD ["apache2-foreground"]
LABEL org.opencontainers.image.title="bisorun-dolibarr" \
      org.opencontainers.image.description="Dolibarr pour Bisorun : Apache sur 8080, non root"
