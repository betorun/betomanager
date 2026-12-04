#!/usr/bin/env bash
# Disque du cluster (stockage local-path) : sa racine appartient à root.
# La copie de l'image officielle échoue alors en voulant changer les droits
# de cette racine (« tar: .: Cannot change mode »), et le conteneur
# redémarre. On copie d'abord le contenu, sans la racine ; le script
# officiel trouve WordPress en place et poursuit (wp-config.php, Apache).
set -Eeuo pipefail
cd /var/www/html
if [ "$(id -u)" != 0 ] && [ ! -e index.php ] && [ ! -e wp-includes/version.php ]; then
	echo >&2 "Bisorun : copie de WordPress sur le disque"
	(cd /usr/src/wordpress && find . -mindepth 1 -maxdepth 1 -printf '%P\n' | tar --create --file - --files-from -) \
		| tar --extract --file - --no-overwrite-dir
fi
exec docker-entrypoint.sh "$@"
