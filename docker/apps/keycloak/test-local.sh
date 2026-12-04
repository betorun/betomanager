#!/usr/bin/env bash
# Essai local de l'image Keycloak (ADR 0023), dans les conditions du cluster :
# non root (1000), aucune capacité, pas d'élévation de privilèges, disque
# monté ; PostgreSQL comme CloudNativePG (base « app », propriétaire « app »
# sans droits de superutilisateur). Parcourt la mise en service comme le
# client (avec le jeton), puis la connexion, l'adresse derrière le proxy et
# un redémarrage.
# Usage : ./test-local.sh [image]  (défaut bisorun-keycloak:dev)
set -euo pipefail
IMAGE="${1:-bisorun-keycloak:dev}"
NET=bkc-test; DB=bkc-db; W=bkc-web; VOL=bkc-data; DBVOL=bkc-pg; PORT=18094
WORK="$(mktemp -d)"
cleanup() { docker rm -f "$W" "$DB" >/dev/null 2>&1 || true; docker volume rm "$VOL" "$DBVOL" >/dev/null 2>&1 || true; docker network rm "$NET" >/dev/null 2>&1 || true; rm -rf "$WORK"; }
trap cleanup EXIT; [ -n "${KEEP:-}" ] && trap - EXIT
cleanup; mkdir -p "$WORK"
ok() { printf '  ✓ %s\n' "$*"; }
fail() { printf '  ✗ %s\n' "$*"; docker logs "$W" 2>&1 | tail -15; exit 1; }
secure=(--cap-drop ALL --security-opt no-new-privileges)
umask 077
DBPASS="$(openssl rand -hex 24)"; SETUP="$(openssl rand -hex 32)"; ADMINPW="$(openssl rand -hex 12)"
printf 'KC_DB_URL_HOST=%s\nKC_DB_URL_PORT=5432\nKC_DB_USERNAME=app\nKC_DB_PASSWORD=%s\nBISORUN_SETUP_TOKEN=%s\n' "$DB" "$DBPASS" "$SETUP" > "$WORK/env"
cat > "$WORK/init.sql" <<SQL
CREATE ROLE app LOGIN PASSWORD '$DBPASS';
CREATE DATABASE app OWNER app;
SQL
chmod 0644 "$WORK/init.sql"; chmod 0755 "$WORK"

docker network create "$NET" >/dev/null
docker volume create "$VOL" >/dev/null; docker volume create "$DBVOL" >/dev/null
# Disque du cluster (local-path) : racine à root, groupe fsGroup 1000, ouverte en écriture.
docker run --rm -v "$VOL":/v alpine sh -c 'chown 0:1000 /v && chmod 2777 /v' >/dev/null
docker run -d --name "$DB" --network "$NET" -v "$DBVOL":/var/lib/postgresql \
  -e POSTGRES_PASSWORD="$(openssl rand -hex 16)" -v "$WORK/init.sql":/docker-entrypoint-initdb.d/init.sql:ro \
  postgres:18 >/dev/null
for _ in $(seq 60); do docker exec "$DB" pg_isready -U postgres -d app >/dev/null 2>&1 && break; sleep 1; done
sleep 2
ok "PostgreSQL prêt (base app, propriétaire app non superutilisateur)"

U="http://127.0.0.1:$PORT"
start() {
  docker run -d --name "$W" --network "$NET" --user 1000:1000 "${secure[@]}" --memory 1g \
    --mount type=volume,src="$VOL",dst=/opt/keycloak/data,volume-nocopy=true -p 127.0.0.1:$PORT:8080 \
    --env-file "$WORK/env" "$IMAGE" >/dev/null
  for _ in $(seq 300); do curl -fsS "$U/realms/master" >/dev/null 2>&1 && return 0; sleep 1; done
  fail "Keycloak ne répond pas"
}
start
ok "schéma créé, Keycloak répond (/realms/master), mémoire plafonnée à 1 Gio"
[ "$(docker exec "$W" id -u)" = 1000 ] && ok "processus en utilisateur 1000" || fail "pas en utilisateur 1000"
[ -z "$(docker image inspect -f '{{range $k, $v := .Config.Volumes}}{{$k}} {{end}}' "$IMAGE")" ] && ok "aucun VOLUME déclaré" || fail "VOLUME déclaré"
docker exec "$W" bash -c 'for f in /proc/[0-9]*/cmdline; do tr "\0" " " < "$f"; echo; done' | grep -q "$DBPASS" \
  && fail "mot de passe de la base dans les arguments" || ok "mot de passe de la base absent des arguments"

code() { curl -s -o /dev/null -w '%{http_code}' "$@"; }
token() { # $1 identifiant, $2 mot de passe : jeton d'accès du realm master (admin-cli)
  curl -s -d grant_type=password -d client_id=admin-cli --data-urlencode "username=$1" --data-urlencode "password=$2" \
    "$U/realms/master/protocol/openid-connect/token" | sed -n 's/.*"access_token":"\([^"]*\)".*/\1/p'
}
[ -z "$(token admin admin)" ] && ok "admin/admin refusé (aucun compte par défaut)" || fail "admin/admin accepté"
S="$U/realms/master/bisorun-setup"
[ "$(code "$S")" = 403 ] && ok "mise en service fermée sans jeton (403)" || fail "mise en service ouverte sans jeton"
[ "$(code "$S?bisorun_setup=$(openssl rand -hex 32)")" = 403 ] && ok "mauvais jeton refusé" || fail "mauvais jeton accepté"
curl -fsS "$S?bisorun_setup=$SETUP" | grep -q "name='password'" && ok "formulaire avec le jeton" || fail "formulaire"
curl -s -D - -o /dev/null "$S?bisorun_setup=$SETUP" | grep -qi '^cache-control: no-store' && ok "page non mise en cache" || fail "page en cache"
curl -s --data-urlencode "bisorun_setup=$SETUP" -d username=gerant \
  --data-urlencode "password=$ADMINPW" --data-urlencode "confirm=x$ADMINPW" "$S?bisorun_setup=$SETUP" | grep -q 'diffèrent' \
  && ok "mots de passe différents refusés" || fail "confirmation non vérifiée"
curl -s --data-urlencode "bisorun_setup=$SETUP" -d username=gerant -d password=court -d confirm=court "$S?bisorun_setup=$SETUP" | grep -q 'au moins' \
  && ok "mot de passe trop court refusé" || fail "mot de passe court accepté"
curl -s --data-urlencode "bisorun_setup=$SETUP" -d 'username=<b>x' \
  --data-urlencode "password=$ADMINPW" --data-urlencode "confirm=$ADMINPW" "$S?bisorun_setup=$SETUP" | grep -q 'Identifiant :' \
  && ok "identifiant invalide refusé" || fail "identifiant invalide accepté"
curl -fsS --data-urlencode "bisorun_setup=$SETUP" -d username=Gerant \
  --data-urlencode "password=$ADMINPW" --data-urlencode "confirm=$ADMINPW" "$S?bisorun_setup=$SETUP" | grep -q 'Keycloak est prêt' \
  && ok "mise en service faite" || fail "mise en service"
curl -fsS "$S?bisorun_setup=$SETUP" | grep -q 'déjà faite' && ok "mise en service refermée" || fail "mise en service encore ouverte"
[ "$(code --data-urlencode "bisorun_setup=$SETUP" -d username=second \
  --data-urlencode "password=$ADMINPW" --data-urlencode "confirm=$ADMINPW" "$S?bisorun_setup=$SETUP")" = 200 ] \
  && [ -z "$(token second "$ADMINPW")" ] && ok "pas de second administrateur par la page" || fail "second administrateur créé"
AT="$(token gerant "$ADMINPW")"
[ -n "$AT" ] && ok "connexion de l'administrateur choisi" || fail "connexion refusée"
[ "$(code -H "Authorization: Bearer $AT" "$U/admin/realms")" = 200 ] && ok "API d'administration ouverte à l'administrateur" || fail "administrateur sans droits"

# Derrière le proxy du cluster : l'adresse suit l'hôte demandé (adresse
# automatique ou domaine du client), en https.
iss="$(curl -fsS -H 'X-Forwarded-Host: auth.example.com' -H 'X-Forwarded-Proto: https' \
  "$U/realms/master/.well-known/openid-configuration" | sed -n 's/.*"issuer":"\([^"]*\)".*/\1/p')"
[ "$iss" = "https://auth.example.com/realms/master" ] && ok "émetteur derrière le proxy : $iss" || fail "émetteur inattendu : $iss"

docker rm -f "$W" >/dev/null
start
[ -n "$(token gerant "$ADMINPW")" ] && ok "après redémarrage : connexion intacte" || fail "connexion après redémarrage"
curl -fsS "$S?bisorun_setup=$SETUP" | grep -q 'déjà faite' && ok "après redémarrage : mise en service toujours fermée" || fail "mise en service rouverte"
echo "Essai terminé."
