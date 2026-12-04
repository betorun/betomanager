#!/usr/bin/env bash
# Démarrage de Dolibarr sur Bisorun (ADR 0023), en www-data, sans root.
#
# - Disque (/var/www/documents) : documents, modules externes (custom/) et
#   configuration (.bisorun/conf.php, lien depuis /var/www/html/conf).
# - Base : celle créée par la plateforme (variables DOLI_DB_*). L'assistant
#   d'installation de Dolibarr la trouve pré-remplie et non modifiable
#   (/etc/dolibarr/install.forced.php) : le client n'y choisit que son
#   compte administrateur, que Bisorun ne connaît jamais.
# - L'assistant n'est ouvert qu'avec le jeton de la console (réglage
#   Apache) ; après l'installation, install.lock le ferme pour de bon.
set -Eeuo pipefail

for v in DOLI_DB_HOST DOLI_DB_NAME DOLI_DB_USER DOLI_DB_PASSWORD DOLI_INSTANCE_UNIQUE_ID; do
	if [ -z "${!v:-}" ]; then echo >&2 "Bisorun : variable $v manquante"; exit 1; fi
done
DOLI_DB_PORT="${DOLI_DB_PORT:-3306}"

# Chaîne PHP entre apostrophes.
php_str() { local v="${1//\\/\\\\}"; printf "'%s'" "${v//\'/\\\'}"; }

D=/var/www/documents
B="$D/.bisorun"
umask 027
# Disque créé par une image précédente : custom monté à root par containerd
# (VOLUME de l'image officielle), resté vide. Le disque est ouvert en
# écriture au groupe : on le recrée à www-data.
if [ -d "$D/custom" ] && [ ! -w "$D/custom" ]; then
	rmdir "$D/custom" 2>/dev/null || echo >&2 "Bisorun : $D/custom n'est pas inscriptible"
fi
mkdir -p "$D/custom" "$B"
chmod 0700 "$B"

# Configuration initiale (avant l'installation) ; l'assistant la réécrit
# ensuite sur le disque, et on la garde telle quelle.
if [ ! -s "$B/conf.php" ]; then
	echo >&2 "Bisorun : configuration initiale de Dolibarr"
	(umask 077; cat > "$B/conf.php" <<PHP
<?php
\$dolibarr_main_url_root='http://localhost';
\$dolibarr_main_document_root='/var/www/html';
\$dolibarr_main_url_root_alt='/custom';
\$dolibarr_main_document_root_alt='/var/www/html/custom';
\$dolibarr_main_data_root='/var/www/documents';
\$dolibarr_main_db_host=$(php_str "$DOLI_DB_HOST");
\$dolibarr_main_db_port=$(php_str "$DOLI_DB_PORT");
\$dolibarr_main_db_name=$(php_str "$DOLI_DB_NAME");
\$dolibarr_main_db_prefix='llx_';
\$dolibarr_main_db_user=$(php_str "$DOLI_DB_USER");
\$dolibarr_main_db_pass=$(php_str "$DOLI_DB_PASSWORD");
\$dolibarr_main_db_type='mysqli';
\$dolibarr_main_db_character_set='utf8mb4';
\$dolibarr_main_db_collation='utf8mb4_unicode_ci';
\$dolibarr_main_authentication='dolibarr';
\$dolibarr_main_prod='1';
\$dolibarr_main_instance_unique_id=$(php_str "$DOLI_INSTANCE_UNIQUE_ID");
PHP
	)
fi

# Valeurs imposées à l'assistant (réécrites à chaque démarrage, hors disque).
(umask 077; cat > /etc/dolibarr/install.forced.php <<PHP
<?php
\$force_install_distrib = 'bisorun';
\$force_install_noedit = 2;
\$force_install_nophpinfo = true;
\$force_install_type = 'mysqli';
\$force_install_dbserver = $(php_str "$DOLI_DB_HOST");
\$force_install_port = $(php_str "$DOLI_DB_PORT");
\$force_install_database = $(php_str "$DOLI_DB_NAME");
\$force_install_prefix = 'llx_';
\$force_install_createdatabase = false;
\$force_install_databaselogin = $(php_str "$DOLI_DB_USER");
\$force_install_databasepass = $(php_str "$DOLI_DB_PASSWORD");
\$force_install_createuser = false;
\$force_install_main_data_root = '/var/www/documents';
\$force_install_mainforcehttps = false;
\$force_install_lockinstall = 1;
\$force_install_module = 'modCron';
PHP
)

if [ -e "$D/install.lock" ]; then
	# Installé : mode production (l'assistant écrit « 0 »), configuration
	# en lecture seule.
	if grep -q "^\$dolibarr_main_prod='0';" "$B/conf.php"; then
		sed -i "s/^\$dolibarr_main_prod='0';/\$dolibarr_main_prod='1';/" "$B/conf.php"
	fi
	chmod 0400 "$B/conf.php"
fi

exec "$@"
