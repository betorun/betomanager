#!/usr/bin/env bash
# Essai local de l'image WordPress (ADR 0023), dans les conditions du
# cluster : non root (33), aucune capacité, pas d'élévation de privilèges,
# disque monté. Usage : ./test-local.sh [image]  (défaut bisorun-wordpress:dev)
set -euo pipefail
IMAGE="${1:-bisorun-wordpress:dev}"
NET=bwp-test; DB=bwp-db; WP=bwp-web; VOL=bwp-html; DBVOL=bwp-mysql; PORT=18090
DBPASS="$(openssl rand -hex 24)"
SETUP="$(openssl rand -hex 32)"
cleanup() { docker rm -f "$WP" "$DB" >/dev/null 2>&1 || true; docker volume rm "$VOL" "$DBVOL" >/dev/null 2>&1 || true; docker network rm "$NET" >/dev/null 2>&1 || true; }
trap cleanup EXIT
cleanup
ok() { printf '  ✓ %s\n' "$*"; }
fail() { printf '  ✗ %s\n' "$*"; exit 1; }
secure=(--cap-drop ALL --security-opt no-new-privileges)

docker network create "$NET" >/dev/null
docker volume create "$VOL" >/dev/null; docker volume create "$DBVOL" >/dev/null
# Disque du cluster (local-path) : racine à root, groupe fsGroup 33, ouverte en écriture.
docker run --rm -v "$VOL":/v -v "$DBVOL":/d alpine sh -c 'chown 0:33 /v && chmod 2777 /v && chown 999:999 /d' >/dev/null

docker run -d --name "$DB" --network "$NET" --user 999:999 "${secure[@]}" -v "$DBVOL":/var/lib/mysql \
  -e MARIADB_DATABASE=app -e MARIADB_USER=app -e MARIADB_PASSWORD="$DBPASS" -e MARIADB_RANDOM_ROOT_PASSWORD=1 \
  mariadb:11.8.9 >/dev/null
for _ in $(seq 60); do docker exec "$DB" mariadb-admin ping -h 127.0.0.1 --silent 2>/dev/null && break; sleep 1; done
ok "MariaDB prête (utilisateur 999)"

start_wp() {
  docker run -d --name "$WP" --network "$NET" --user 33:33 "${secure[@]}" --mount type=volume,src="$VOL",dst=/var/www/html,volume-nocopy=true -p 127.0.0.1:$PORT:8080 \
    -e WORDPRESS_DB_HOST="$DB" -e WORDPRESS_DB_USER=app -e WORDPRESS_DB_PASSWORD="$DBPASS" -e WORDPRESS_DB_NAME=app \
    -e WORDPRESS_AUTH_KEY="$(openssl rand -hex 32)" -e WORDPRESS_SECURE_AUTH_KEY="$(openssl rand -hex 32)" \
    -e WORDPRESS_LOGGED_IN_KEY="$(openssl rand -hex 32)" -e WORDPRESS_NONCE_KEY="$(openssl rand -hex 32)" \
    -e WORDPRESS_CONFIG_EXTRA="define('DISABLE_WP_CRON', true);" -e BISORUN_SETUP_TOKEN="$SETUP" \
    "$IMAGE" >/dev/null
  for _ in $(seq 60); do curl -fsS "http://127.0.0.1:$PORT/_bisorun/health" >/dev/null 2>&1 && return 0; sleep 1; done
  docker logs "$WP" | tail -20; fail "WordPress ne répond pas"
}
start_wp
ok "Apache répond sur 8080, sonde /_bisorun/health"
[ "$(docker exec "$WP" id -u)" = 33 ] && ok "processus en utilisateur 33" || fail "pas en utilisateur 33"
code=$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:$PORT/")
[ "$code" = 302 ] && ok "site neuf : redirection vers l'installation" || fail "site neuf : $code"
inst="http://127.0.0.1:$PORT/wp-admin/install.php"
[ "$(curl -s -o /dev/null -w '%{http_code}' "$inst")" = 403 ] && ok "installation fermée sans jeton (403)" || fail "installation ouverte sans jeton"
[ "$(curl -s -o /dev/null -w '%{http_code}' "$inst?bisorun_setup=$(openssl rand -hex 32)")" = 403 ] && ok "mauvais jeton refusé" || fail "mauvais jeton accepté"
[ "$(curl -s -o /dev/null -w '%{http_code}' "$inst?bisorun_setup=$SETUP")" = 200 ] && ok "installation ouverte avec le jeton" || fail "jeton refusé"
[ "$(curl -s -o /dev/null -w '%{http_code}' -b "bisorun_setup=$SETUP" "$inst?step=1")" = 200 ] && ok "étapes suivantes par le cookie" || fail "cookie refusé"

wp() { docker exec "$WP" wp --path=/var/www/html "$@"; }
wp core install --url="http://127.0.0.1:$PORT" --title="Essai Bisorun" --admin_user=essai \
  --admin_password="$(openssl rand -hex 16)" --admin_email=essai@example.com --skip-email >/dev/null
ok "installation (wp core install)"
[ "$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:$PORT/")" = 200 ] && ok "page d'accueil 200" || fail "accueil"

# Derrière l'Ingress (https terminé avant le pod).
curl -s -H 'X-Forwarded-Proto: https' "http://127.0.0.1:$PORT/wp-login.php" | grep -q 'https://127.0.0.1' \
  && ok "X-Forwarded-Proto https reconnu" || echo "  ! liens https non vérifiés (adresse du site en http dans l'essai)"

wp media import /usr/src/wordpress/wp-admin/images/wordpress-logo.png --title="Logo" >/dev/null
ok "envoi d'une image (wp media import)"
wp plugin install hello-dolly --activate >/dev/null 2>&1 && ok "extension installée et activée (réseau requis)" || echo "  ! extension non installée (réseau ?)"
for f in wp-config.php readme.html xmlrpc.php; do
  c=$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:$PORT/$f")
  [ "$c" = 403 ] && ok "$f refusé (403)" || fail "$f : $c"
done
srv=$(curl -sI "http://127.0.0.1:$PORT/" | tr -d '\r' | awk -F': ' 'tolower($1)=="server"{print $2}')
[ "$srv" = "Apache" ] && ok "version d'Apache masquée" || fail "en-tête Server : $srv"
curl -sI "http://127.0.0.1:$PORT/" | grep -qi '^x-powered-by' && fail "version de PHP exposée" || ok "version de PHP masquée"

docker rm -f "$WP" >/dev/null
start_wp
[ "$(wp option get blogname)" = "Essai Bisorun" ] && ok "après redémarrage : site, base et réglages intacts" || fail "redémarrage"
file=$(wp post list --post_type=attachment --field=guid | head -1)
[ -n "$file" ] && [ "$(curl -s -o /dev/null -w '%{http_code}' "$file")" = 200 ] && ok "après redémarrage : image toujours servie" || fail "image perdue ($file)"
wp plugin is-active hello-dolly 2>/dev/null && ok "après redémarrage : extension toujours active" || echo "  ! extension non vérifiée"
wp cron event run --due-now >/dev/null && ok "tâches planifiées (wp cron event run)"
echo "Essai terminé."
