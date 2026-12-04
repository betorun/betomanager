# Image WordPress de Bisorun (ADR 0023) : dérivée de l'image officielle,
# Apache sur le port 8080, utilisateur www-data (33), jamais root ; wp-cli
# inclus. Construite par la CI, étiquette figée, reconstruite à chaque
# correctif de l'image officielle.
ARG WORDPRESS_TAG=7.1.5-php8.4-apache
FROM wordpress:${WORDPRESS_TAG}

ARG WP_CLI_VERSION=3.0.1
ARG WP_CLI_SHA512=1483f4d6e463633adf961044b8dee3d231e74a5b44351cc37705ae42d48314262bd8f026218347211fab8b515d270f678d9665b97359de90c050403c70b6b66d

# Correctifs de sécurité de Debian publiés après l'image officielle.
RUN set -eux; \
    apt-get update; \
    apt-get upgrade -y --no-install-recommends; \
    rm -rf /var/lib/apt/lists/*

# wp-cli, vérifié par son empreinte publiée.
RUN set -eux; \
    curl -fsSL -o /usr/local/bin/wp "https://github.com/wp-cli/wp-cli/releases/download/v${WP_CLI_VERSION}/wp-cli-${WP_CLI_VERSION}.phar"; \
    echo "${WP_CLI_SHA512}  /usr/local/bin/wp" | sha512sum -c -; \
    chmod 0755 /usr/local/bin/wp

# Apache sans root : port 8080, fichiers d'exécution à www-data.
RUN set -eux; \
    sed -ri 's/^Listen 80$/Listen 8080/; s/^(\s*)Listen 443$/\1Listen 8443/' /etc/apache2/ports.conf; \
    sed -ri 's/<VirtualHost \*:80>/<VirtualHost *:8080>/' /etc/apache2/sites-available/000-default.conf; \
    a2enmod remoteip headers; \
    mkdir -p /var/run/apache2 /var/lock/apache2 /var/log/apache2; \
    chown -R www-data:www-data /var/run/apache2 /var/lock/apache2 /var/log/apache2 /var/www/html

COPY apache-bisorun.conf /etc/apache2/conf-available/zz-bisorun.conf
COPY php-bisorun.ini /usr/local/etc/php/conf.d/zz-bisorun.ini
COPY health.txt /usr/local/share/bisorun/health.txt
COPY --chmod=0755 bisorun-entrypoint.sh /usr/local/bin/bisorun-entrypoint.sh
RUN a2enconf zz-bisorun

USER www-data
EXPOSE 8080
ENTRYPOINT ["bisorun-entrypoint.sh"]
CMD ["apache2-foreground"]
LABEL org.opencontainers.image.title="bisorun-wordpress" \
      org.opencontainers.image.description="WordPress pour Bisorun : Apache sur 8080, non root, wp-cli"
