#!/usr/bin/env bash
# Essai local de l'image Grafana (ADR 0023), dans les conditions du cluster :
# non root (472), aucune capacité, pas d'élévation de privilèges, disque
# monté ; PostgreSQL comme CloudNativePG (base « app », propriétaire « app »
# sans droits de superutilisateur). Parcourt la mise en service comme le
# client (avec le jeton), puis la connexion, une source de données
# PostgreSQL, Grafana Live (WebSocket) et un redémarrage.
# Usage : ./test-local.sh [image]  (défaut bisorun-grafana:dev)
set -euo pipefail
IMAGE="${1:-bisorun-grafana:dev}"
NET=bgf-test; DB=bgf-db; W=bgf-web; VOL=bgf-data; DBVOL=bgf-pg; PORT=18095
WORK="$(mktemp -d)"
cleanup() { docker rm -f "$W" "$DB" >/dev/null 2>&1 || true; docker volume rm "$VOL" "$DBVOL" >/dev/null 2>&1 || true; docker network rm "$NET" >/dev/null 2>&1 || true; rm -rf "$WORK"; }
trap cleanup EXIT; [ -n "${KEEP:-}" ] && trap - EXIT
cleanup; mkdir -p "$WORK"
ok() { printf '  ✓ %s\n' "$*"; }
fail() { printf '  ✗ %s\n' "$*"; docker logs "$W" 2>&1 | tail -15; exit 1; }
secure=(--cap-drop ALL --security-opt no-new-privileges)
umask 077
DBPASS="$(openssl rand -hex 24)"; SETUP="$(openssl rand -hex 32)"; ADMINPW="$(openssl rand -hex 12)"
# Base locale sans TLS (les bases gérées du cluster l'exigent : défaut require).
printf 'GF_DATABASE_HOST=%s:5432\nGF_DATABASE_NAME=app\nGF_DATABASE_USER=app\nGF_DATABASE_PASSWORD=%s\nGF_DATABASE_SSL_MODE=disable\nGF_SERVER_ROOT_URL=https://grafana.example.com/\nBISORUN_SETUP_TOKEN=%s\n' \
  "$DB" "$DBPASS" "$SETUP" > "$WORK/env"
cat > "$WORK/init.sql" <<SQL
CREATE ROLE app LOGIN PASSWORD '$DBPASS';
CREATE DATABASE app OWNER app;
SQL
chmod 0644 "$WORK/init.sql"; chmod 0755 "$WORK"

docker network create "$NET" >/dev/null
docker volume create "$VOL" >/dev/null; docker volume create "$DBVOL" >/dev/null
# Disque du cluster (local-path) : racine à root, groupe fsGroup 472, ouverte en écriture.
docker run --rm -v "$VOL":/v alpine sh -c 'chown 0:472 /v && chmod 2777 /v' >/dev/null
docker run -d --name "$DB" --network "$NET" -v "$DBVOL":/var/lib/postgresql \
  -e POSTGRES_PASSWORD="$(openssl rand -hex 16)" -v "$WORK/init.sql":/docker-entrypoint-initdb.d/init.sql:ro \
  postgres:18 >/dev/null
for _ in $(seq 60); do docker exec "$DB" pg_isready -U postgres -d app >/dev/null 2>&1 && break; sleep 1; done
sleep 2
ok "PostgreSQL prêt (base app, propriétaire app non superutilisateur)"

U="http://127.0.0.1:$PORT"
code() { curl -s -o /dev/null -w '%{http_code}' "$@" || true; }
start() {
  docker run -d --name "$W" --network "$NET" --user 472:472 "${secure[@]}" --memory 512m \
    --mount type=volume,src="$VOL",dst=/var/lib/grafana,volume-nocopy=true -p 127.0.0.1:$PORT:8080 \
    --env-file "$WORK/env" "$IMAGE" >/dev/null
  for _ in $(seq 300); do [ "$(code "$U/_bisorun/health")" = 200 ] && return 0; sleep 1; done
  fail "Grafana ne répond pas"
}
start
ok "schéma créé, Grafana répond (/_bisorun/health), mémoire plafonnée à 512 Mio"
[ "$(docker exec "$W" id -u)" = 472 ] && ok "processus en utilisateur 472" || fail "pas en utilisateur 472"
[ -z "$(docker image inspect -f '{{range $k, $v := .Config.Volumes}}{{$k}} {{end}}' "$IMAGE")" ] && ok "aucun VOLUME déclaré" || fail "VOLUME déclaré"
docker exec "$W" sh -c 'for f in /proc/[0-9]*/cmdline; do tr "\0" " " < "$f"; echo; done' | grep -q -e "$DBPASS" -e "$SETUP" \
  && fail "secret dans les arguments" || ok "secrets absents des arguments"
gpid="$(docker exec "$W" pgrep -f 'grafana server' | head -1)"
docker exec "$W" sh -c "tr '\0' '\n' < /proc/$gpid/environ" | grep -q BISORUN_SETUP_TOKEN \
  && fail "jeton de mise en service transmis à Grafana" || ok "jeton de mise en service gardé hors de Grafana"
docker exec "$W" sh -c 'touch /usr/share/grafana/x 2>/dev/null || touch /usr/share/grafana/data/plugins-bundled/x 2>/dev/null' \
  && fail "code de Grafana modifiable" || ok "code et greffons en lecture seule"
[ "$(docker exec "$W" stat -c '%a' /var/lib/grafana/.bisorun-initial-admin)" = 600 ] && ok "mot de passe initial sur le disque (0600)" || fail "mot de passe initial"

[ "$(code -u admin:admin "$U/api/user")" = 401 ] && ok "admin/admin refusé (aucun compte par défaut)" || fail "admin/admin accepté"
S="$U/_bisorun/setup"
[ "$(code "$S")" = 403 ] && ok "mise en service fermée sans jeton (403)" || fail "mise en service ouverte sans jeton"
[ "$(code "$S?bisorun_setup=$(openssl rand -hex 32)")" = 403 ] && ok "mauvais jeton refusé" || fail "mauvais jeton accepté"
curl -fsS "$S?bisorun_setup=$SETUP" | grep -q 'name="password"' && ok "formulaire avec le jeton" || fail "formulaire"
curl -s -D - -o /dev/null "$S?bisorun_setup=$SETUP" | grep -qi '^cache-control: no-store' && ok "page non mise en cache" || fail "page en cache"
post() { curl -s --data-urlencode "bisorun_setup=$SETUP" "$@" "$S"; }
post -d login=gerant --data-urlencode "password=$ADMINPW" --data-urlencode "confirm=x$ADMINPW" | grep -q 'diffèrent' \
  && ok "mots de passe différents refusés" || fail "confirmation non vérifiée"
post -d login=gerant -d password=court -d confirm=court | grep -q 'au moins' \
  && ok "mot de passe trop court refusé" || fail "mot de passe court accepté"
post -d 'login=<b>x' --data-urlencode "password=$ADMINPW" --data-urlencode "confirm=$ADMINPW" | grep -q 'Identifiant :' \
  && ok "identifiant invalide refusé" || fail "identifiant invalide accepté"
post -d login=gerant --data-urlencode "password=$ADMINPW" --data-urlencode "confirm=$ADMINPW" | grep -q 'Grafana est prêt' \
  && ok "mise en service faite" || fail "mise en service"
curl -fsS "$S?bisorun_setup=$SETUP" | grep -q 'déjà faite' && ok "mise en service refermée" || fail "mise en service encore ouverte"
docker exec "$W" test ! -e /var/lib/grafana/.bisorun-initial-admin && ok "mot de passe initial effacé" || fail "mot de passe initial encore là"
[ "$(code -u admin:admin "$U/api/user")" = 401 ] && ok "plus aucun compte « admin »" || fail "compte admin encore là"

A=(-u "gerant:$ADMINPW")
curl -fsS "${A[@]}" "$U/api/user" | grep -q '"isGrafanaAdmin":true' && ok "connexion de l'administrateur choisi (administrateur Grafana)" || fail "connexion refusée"
[ "$(curl -fsS "${A[@]}" "$U/api/users/search" | sed -n 's/.*"totalCount":\([0-9]*\).*/\1/p')" = 1 ] && ok "un seul compte" || fail "comptes en trop"
curl -fsS "${A[@]}" "$U/api/frontend/settings" | grep -q '"appUrl":"https://grafana.example.com/"' && ok "adresse publique (GF_SERVER_ROOT_URL)" || fail "adresse publique"
curl -fsS "${A[@]}" "$U/api/plugins?type=datasource" | grep -o '"id":"[^"]*"' | tr '\n' ' ' > "$WORK/plugins"
for p in grafana-postgresql-datasource mysql loki prometheus; do grep -q "\"id\":\"$p\"" "$WORK/plugins" || fail "greffon $p absent"; done
ok "greffons PostgreSQL, MySQL, Loki, Prometheus présents"

# Source de données PostgreSQL (greffon du catalogue, version corrigée) : la base de l'application elle-même.
uid="$(curl -fsS "${A[@]}" -H 'Content-Type: application/json' "$U/api/datasources" -d "{\"name\":\"essai\",\"type\":\"grafana-postgresql-datasource\",\"access\":\"proxy\",\"url\":\"$DB:5432\",\"user\":\"app\",\"jsonData\":{\"database\":\"app\",\"sslmode\":\"disable\"},\"secureJsonData\":{\"password\":\"$DBPASS\"}}" \
  | sed -n 's/.*"uid":"\([^"]*\)".*/\1/p')"
[ -n "$uid" ] || fail "source de données non créée"
curl -fsS "${A[@]}" -H 'Content-Type: application/json' "$U/api/ds/query" \
  -d "{\"queries\":[{\"refId\":\"A\",\"datasource\":{\"uid\":\"$uid\"},\"rawSql\":\"SELECT 41+1 AS v\",\"format\":\"table\"}],\"from\":\"now-1h\",\"to\":\"now\"}" \
  | grep -q '\[\[42\]\]' && ok "source PostgreSQL : requête SELECT exécutée" || fail "requête PostgreSQL"

# Grafana Live : la WebSocket traverse le relais.
ws="$(curl -s -o /dev/null -w '%{http_code}' --max-time 3 --http1.1 "${A[@]}" -H 'Connection: Upgrade' -H 'Upgrade: websocket' \
  -H 'Sec-WebSocket-Version: 13' -H 'Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==' -H "Origin: $U" "$U/api/live/ws" || true)"
[ "$ws" = 101 ] && ok "WebSocket Grafana Live relayée (101)" || fail "WebSocket : $ws"

docker rm -f "$W" >/dev/null
start
curl -fsS "${A[@]}" "$U/api/user" | grep -q '"login":"gerant"' && ok "après redémarrage : connexion intacte" || fail "connexion après redémarrage"
curl -fsS "$S?bisorun_setup=$SETUP" | grep -q 'déjà faite' && ok "après redémarrage : mise en service toujours fermée" || fail "mise en service rouverte"
[ "$(curl -fsS "${A[@]}" "$U/api/users/search" | sed -n 's/.*"totalCount":\([0-9]*\).*/\1/p')" = 1 ] && ok "après redémarrage : aucun compte recréé" || fail "compte recréé"
echo "Essai terminé."
