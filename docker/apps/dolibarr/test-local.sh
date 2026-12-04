#!/usr/bin/env bash
# Essai local de l'image Dolibarr (ADR 0023), dans les conditions du
# cluster : non root (33), aucune capacité, pas d'élévation de privilèges,
# disque monté. Parcourt l'assistant d'installation comme le client (avec le
# jeton), puis la connexion, le cron et un redémarrage.
# Usage : ./test-local.sh [image]  (défaut bisorun-dolibarr:dev)
set -euo pipefail
IMAGE="${1:-bisorun-dolibarr:dev}"
NET=bdl-test; DB=bdl-db; W=bdl-web; VOL=bdl-docs; DBVOL=bdl-mysql; PORT=18092
WORK="$(mktemp -d)"
cleanup() { docker rm -f "$W" "$DB" >/dev/null 2>&1 || true; docker volume rm "$VOL" "$DBVOL" >/dev/null 2>&1 || true; docker network rm "$NET" >/dev/null 2>&1 || true; rm -rf "$WORK"; }
trap cleanup EXIT
cleanup; mkdir -p "$WORK"
ok() { printf '  ✓ %s\n' "$*"; }
fail() { printf '  ✗ %s\n' "$*"; exit 1; }
secure=(--cap-drop ALL --security-opt no-new-privileges)
umask 077
DBPASS="$(openssl rand -hex 24)"; SETUP="$(openssl rand -hex 32)"; CRON="$(openssl rand -hex 32)"; ADMINPW="$(openssl rand -hex 12)"
cat > "$WORK/env" <<ENV
DOLI_DB_HOST=$DB
DOLI_DB_PORT=3306
DOLI_DB_NAME=app
DOLI_DB_USER=app
DOLI_DB_PASSWORD=$DBPASS
DOLI_INSTANCE_UNIQUE_ID=$(openssl rand -hex 32)
BISORUN_SETUP_TOKEN=$SETUP
BISORUN_CRON_TOKEN=$CRON
ENV

docker network create "$NET" >/dev/null
docker volume create "$VOL" >/dev/null; docker volume create "$DBVOL" >/dev/null
# Disque du cluster (local-path) : racine à root, groupe fsGroup 33, ouverte en écriture.
docker run --rm -v "$VOL":/v -v "$DBVOL":/d alpine sh -c 'chown 0:33 /v && chmod 2777 /v && chown 999:999 /d' >/dev/null
docker run -d --name "$DB" --network "$NET" --user 999:999 "${secure[@]}" -v "$DBVOL":/var/lib/mysql \
  -e MARIADB_DATABASE=app -e MARIADB_USER=app -e MARIADB_PASSWORD="$DBPASS" -e MARIADB_RANDOM_ROOT_PASSWORD=1 \
  mariadb:11.8.9 >/dev/null
for _ in $(seq 60); do docker exec "$DB" mariadb-admin ping -h 127.0.0.1 --silent 2>/dev/null && break; sleep 1; done
ok "MariaDB prête (utilisateur 999)"

start() {
  docker run -d --name "$W" --network "$NET" --user 33:33 "${secure[@]}" \
    --mount type=volume,src="$VOL",dst=/var/www/documents,volume-nocopy=true -p 127.0.0.1:$PORT:8080 \
    --env-file "$WORK/env" "$IMAGE" >/dev/null
  for _ in $(seq 60); do curl -fsS "http://127.0.0.1:$PORT/_bisorun/health" >/dev/null 2>&1 && return 0; sleep 1; done
  docker logs "$W" | tail -20; fail "Dolibarr ne répond pas"
}
start
U="http://127.0.0.1:$PORT"; I="$U/install"
ok "Apache répond sur 8080, sonde /_bisorun/health"
[ "$(docker exec "$W" id -u)" = 33 ] && ok "processus en utilisateur 33" || fail "pas en utilisateur 33"
code() { curl -s -o /dev/null -w '%{http_code}' "$@"; }
[ "$(code "$I/")" = 403 ] && ok "assistant fermé sans jeton (403)" || fail "assistant ouvert sans jeton"
[ "$(code "$I/?bisorun_setup=$(openssl rand -hex 32)")" = 403 ] && ok "mauvais jeton refusé" || fail "mauvais jeton accepté"
[ "$(code -c "$WORK/cj" "$I/?bisorun_setup=$SETUP")" = 302 ] && ok "assistant ouvert avec le jeton" || fail "jeton refusé"
[ "$(code "$U/_bisorun/cron")" = 403 ] && ok "cron refusé sans clé" || fail "cron ouvert sans clé"
cron() { printf 'X-Bisorun-Cron: %s\n' "$CRON" | curl -fsS -H @- "$U/_bisorun/cron"; }
cron | grep -q "not installed" && ok "cron sans effet avant l'installation" || fail "cron avant l'installation"

page() { curl -fsS -b "$WORK/cj" -m 600 "$@"; }
page "$I/fileconf.php?selectlang=fr_FR" | tr -s " \t\n" " " > "$WORK/fc.html"
grep -q 'name="db_host"[^>]*disabled' "$WORK/fc.html" && ok "base imposée, non modifiable" || fail "base modifiable"
grep -q "$DBPASS" "$WORK/fc.html" && fail "mot de passe de la base dans la page" || ok "mot de passe de la base absent de la page"
page -d 'testpost=ok&action=set&selectlang=fr_FR' "$I/step1.php" >/dev/null
page -d 'testpost=ok&action=set&selectlang=fr_FR' "$I/step2.php" >/dev/null
page -d 'testpost=ok&action=set&selectlang=fr_FR&dolibarrpingno=checked' "$I/step4.php" > "$WORK/s4.html"
grep -q 'name="login"' "$WORK/s4.html" && ok "assistant : choix du compte administrateur" || fail "étape du compte"
page --data-urlencode "pass=$ADMINPW" --data-urlencode "pass_verif=$ADMINPW" \
  -d 'testpost=ok&action=set&selectlang=fr_FR&login=essai' "$I/step5.php" >/dev/null
docker exec "$W" test -e /var/www/documents/install.lock && ok "installation terminée, install.lock posé" || fail "install.lock absent"
page -L "$I/?bisorun_setup=$SETUP" | grep -q "install.lock" && ok "assistant verrouillé après l'installation" || fail "assistant encore ouvert"

login() {
  rm -f "$WORK/lc"
  tok=$(curl -fsS -c "$WORK/lc" -b "$WORK/lc" "$U/index.php" | grep -o 'name="token" value="[^"]*"' | head -1 | sed 's/.*value="//;s/"//')
  code -c "$WORK/lc" -b "$WORK/lc" --data-urlencode "password=$ADMINPW" \
    -d "token=$tok&actionlogin=login&loginfunction=loginfunction&username=essai" "$U/index.php"
}
[ "$(login)" = 302 ] && ok "connexion de l'administrateur choisi" || fail "connexion refusée"
out=$(cron); echo "$out" | grep -q "0 KO" && ok "tâches planifiées lancées ($(echo "$out" | tail -1))" || fail "cron : $out"
srv=$(curl -sI "$U/_bisorun/health" | tr -d '\r' | awk -F': ' 'tolower($1)=="server"{print $2}')
[ "$srv" = "Apache" ] && ok "version d'Apache masquée" || fail "en-tête Server : $srv"
curl -sI "$U/index.php" | grep -qi '^x-powered-by' && fail "version de PHP exposée" || ok "version de PHP masquée"
docker exec "$W" sh -c 'touch /var/www/html/index.php' 2>/dev/null && fail "code modifiable" || ok "code en lecture seule"
[ -z "$(docker image inspect -f '{{range $k, $v := .Config.Volumes}}{{$k}} {{end}}' "$IMAGE")" ] && ok "aucun VOLUME déclaré" || fail "VOLUME déclaré dans l'image"
docker exec "$W" sh -c 'echo module > /var/www/html/custom/bisorun-essai.txt' && ok "modules externes : dossier custom inscriptible" || fail "custom en lecture seule"
[ "$(curl -fsS "$U/custom/bisorun-essai.txt")" = module ] && ok "custom servi sous /custom" || fail "custom non servi"

docker rm -f "$W" >/dev/null
start
docker exec "$W" grep -q "^\$dolibarr_main_prod='1';" /var/www/documents/.bisorun/conf.php && ok "après redémarrage : mode production" || fail "mode production"
[ "$(docker exec "$W" stat -c %a /var/www/documents/.bisorun/conf.php)" = 400 ] && ok "configuration en lecture seule" || fail "droits de conf.php"
[ "$(login)" = 302 ] && ok "après redémarrage : connexion intacte" || fail "connexion après redémarrage"
[ "$(curl -fsS "$U/custom/bisorun-essai.txt")" = module ] && ok "après redémarrage : custom conservé (disque)" || fail "custom perdu"
echo "Essai terminé."
