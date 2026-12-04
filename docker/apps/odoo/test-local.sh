#!/usr/bin/env bash
# Essai local de l'image Odoo (ADR 0023), dans les conditions du cluster :
# non root (100), aucune capacité, pas d'élévation de privilèges, disque
# monté ; PostgreSQL comme CloudNativePG (base « app », propriétaire « app »
# sans droits de superutilisateur). Parcourt la mise en service comme le
# client (avec le jeton), puis la connexion et un redémarrage.
# Usage : ./test-local.sh [image]  (défaut bisorun-odoo:dev)
set -euo pipefail
IMAGE="${1:-bisorun-odoo:dev}"
NET=bod-test; DB=bod-db; W=bod-web; VOL=bod-data; DBVOL=bod-pg; PORT=18093
WORK="$(mktemp -d)"
cleanup() { docker rm -f "$W" "$DB" >/dev/null 2>&1 || true; docker volume rm "$VOL" "$DBVOL" >/dev/null 2>&1 || true; docker network rm "$NET" >/dev/null 2>&1 || true; rm -rf "$WORK"; }
trap cleanup EXIT; [ -n "${KEEP:-}" ] && trap - EXIT
cleanup; mkdir -p "$WORK"
ok() { printf '  ✓ %s\n' "$*"; }
fail() { printf '  ✗ %s\n' "$*"; docker logs "$W" 2>&1 | tail -15; exit 1; }
secure=(--cap-drop ALL --security-opt no-new-privileges)
umask 077
DBPASS="$(openssl rand -hex 24)"; SETUP="$(openssl rand -hex 32)"; ADMINPW="$(openssl rand -hex 12)"
printf 'HOST=%s\nPORT=5432\nUSER=app\nPASSWORD=%s\nBISORUN_SETUP_TOKEN=%s\n' "$DB" "$DBPASS" "$SETUP" > "$WORK/env"
cat > "$WORK/init.sql" <<SQL
CREATE ROLE app LOGIN PASSWORD '$DBPASS';
CREATE DATABASE app OWNER app;
SQL
chmod 0644 "$WORK/init.sql"; chmod 0755 "$WORK"

docker network create "$NET" >/dev/null
docker volume create "$VOL" >/dev/null; docker volume create "$DBVOL" >/dev/null
# Disque du cluster (local-path) : racine à root, groupe fsGroup 100, ouverte en écriture.
docker run --rm -v "$VOL":/v alpine sh -c 'chown 0:100 /v && chmod 2777 /v' >/dev/null
docker run -d --name "$DB" --network "$NET" -v "$DBVOL":/var/lib/postgresql \
  -e POSTGRES_PASSWORD="$(openssl rand -hex 16)" -v "$WORK/init.sql":/docker-entrypoint-initdb.d/init.sql:ro \
  postgres:18 >/dev/null
for _ in $(seq 60); do docker exec "$DB" pg_isready -U postgres -d app >/dev/null 2>&1 && break; sleep 1; done
sleep 2
ok "PostgreSQL prêt (base app, propriétaire app non superutilisateur)"

start() {
  docker run -d --name "$W" --network "$NET" --user 100:100 "${secure[@]}" \
    --mount type=volume,src="$VOL",dst=/var/lib/odoo,volume-nocopy=true -p 127.0.0.1:$PORT:8069 \
    --env-file "$WORK/env" "$IMAGE" >/dev/null
  for _ in $(seq 300); do curl -fsS "http://127.0.0.1:$PORT/web/health" >/dev/null 2>&1 && return 0; sleep 1; done
  fail "Odoo ne répond pas"
}
start
U="http://127.0.0.1:$PORT"
ok "base initialisée, Odoo répond (/web/health)"
[ "$(docker exec "$W" id -u)" = 100 ] && ok "processus en utilisateur 100" || fail "pas en utilisateur 100"
[ -z "$(docker image inspect -f '{{range $k, $v := .Config.Volumes}}{{$k}} {{end}}' "$IMAGE")" ] && ok "aucun VOLUME déclaré" || fail "VOLUME déclaré"
docker exec "$W" sh -c 'ps -eo args' | grep -q "$DBPASS" && fail "mot de passe de la base dans les arguments" || ok "mot de passe de la base absent des arguments"
code() { curl -s -o /dev/null -w '%{http_code}' "$@"; }
rpc() { curl -s -H 'Content-Type: application/json' -d "$1" "$U/jsonrpc"; }
rpc '{"jsonrpc":"2.0","method":"call","params":{"service":"db","method":"drop","args":["admin","app"]}}' | grep -q '"error"' \
  && ok "suppression de la base par l'API d'Odoo refusée (mot de passe maître)" || fail "base supprimable"
curl -s -o /dev/null -d master_pwd=admin -d name=app "$U/web/database/drop"
curl -fsS "$U/web/health" >/dev/null && docker exec "$DB" psql -U postgres -tAc "SELECT 1 FROM pg_database WHERE datname='app'" | grep -q 1 \
  && ok "gestionnaire de bases sans effet (suppression refusée)" || fail "base supprimée par le gestionnaire"
login() { # $1 identifiant, $2 mot de passe : session ouverte ?
  rm -f "$WORK/lc"
  curl -s -c "$WORK/lc" -b "$WORK/lc" -H 'Content-Type: application/json' \
    -d "{\"jsonrpc\":\"2.0\",\"params\":{\"db\":\"app\",\"login\":\"$1\",\"password\":\"$2\"}}" "$U/web/session/authenticate" | grep -q '"uid": *[0-9]'
}
login admin admin && fail "admin/admin accepté" || ok "admin/admin refusé"
[ "$(code "$U/bisorun/setup")" = 403 ] && ok "mise en service fermée sans jeton (403)" || fail "mise en service ouverte sans jeton"
[ "$(code "$U/bisorun/setup?bisorun_setup=$(openssl rand -hex 32)")" = 403 ] && ok "mauvais jeton refusé" || fail "mauvais jeton accepté"
curl -fsS "$U/bisorun/setup?bisorun_setup=$SETUP" | grep -q "name='password'" && ok "formulaire avec le jeton" || fail "formulaire"
curl -fsS --data-urlencode "bisorun_setup=$SETUP" -d company=Essai -d name=Gérant -d login=gerant@example.com \
  --data-urlencode "password=$ADMINPW" --data-urlencode "confirm=x$ADMINPW" "$U/bisorun/setup" | grep -q 'diffèrent' \
  && ok "mots de passe différents refusés" || fail "confirmation non vérifiée"
curl -fsS --data-urlencode "bisorun_setup=$SETUP" -d company=Essai -d name=Gérant -d login=gerant@example.com -d lang=fr_FR \
  --data-urlencode "password=$ADMINPW" --data-urlencode "confirm=$ADMINPW" "$U/bisorun/setup" | grep -q 'Odoo est prêt' \
  && ok "mise en service faite" || fail "mise en service"
curl -fsS "$U/bisorun/setup?bisorun_setup=$SETUP" | grep -q 'déjà faite' && ok "mise en service refermée" || fail "mise en service encore ouverte"
login gerant@example.com "$ADMINPW" && ok "connexion de l'administrateur choisi" || fail "connexion refusée"

docker rm -f "$W" >/dev/null
start
login gerant@example.com "$ADMINPW" && ok "après redémarrage : connexion intacte" || fail "connexion après redémarrage"
docker exec "$W" sh -c 'ls /var/lib/odoo/filestore/app >/dev/null' && ok "fichiers (filestore) sur le disque" || fail "filestore absent"
echo "Essai terminé."
