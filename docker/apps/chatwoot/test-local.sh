#!/usr/bin/env bash
# Essai local de l'image Chatwoot (ADR 0023), dans les conditions du
# cluster : non root (1000), aucune capacité, pas d'élévation de privilèges,
# disque monté sur /app/storage ; PostgreSQL comme CloudNativePG (base
# « app », propriétaire « app » sans superutilisateur, extensions créées par
# la plateforme), Valkey avec mot de passe comme le service du catalogue.
# Parcourt la mise en service comme le client (avec le jeton), la connexion
# et un redémarrage.
# Usage : ./test-local.sh [image]  (défaut bisorun-chatwoot:dev)
set -euo pipefail
IMAGE="${1:-bisorun-chatwoot:dev}"
NET=bcw-test; DB=bcw-db; KV=bcw-kv; W=bcw-web; VOL=bcw-data; DBVOL=bcw-pg; PORT=18094
WORK="$(mktemp -d)"
cleanup() { docker rm -f "$W" "$DB" "$KV" >/dev/null 2>&1 || true; docker volume rm "$VOL" "$DBVOL" >/dev/null 2>&1 || true; docker network rm "$NET" >/dev/null 2>&1 || true; rm -rf "$WORK"; }
trap cleanup EXIT; [ -n "${KEEP:-}" ] && trap - EXIT
cleanup; mkdir -p "$WORK"
ok() { printf '  ✓ %s\n' "$*"; }
fail() { printf '  ✗ %s\n' "$*"; docker logs "$W" 2>&1 | tail -25; exit 1; }
secure=(--cap-drop ALL --security-opt no-new-privileges)
umask 077
DBPASS="$(openssl rand -hex 24)"; KVPASS="$(openssl rand -hex 24)"; SETUP="$(openssl rand -hex 32)"
ADMINPW="Aa1!$(openssl rand -hex 10)"
U="http://127.0.0.1:$PORT"
cat > "$WORK/env" <<ENV
POSTGRES_HOST=$DB
POSTGRES_PORT=5432
POSTGRES_USERNAME=app
POSTGRES_DATABASE=app
POSTGRES_PASSWORD=$DBPASS
REDIS_URL=redis://$KV:6379
REDIS_PASSWORD=$KVPASS
SECRET_KEY_BASE=$(openssl rand -hex 64)
FRONTEND_URL=$U
BISORUN_SETUP_TOKEN=$SETUP
ENV
# Comme CloudNativePG : extensions créées par le superutilisateur (initdb),
# la base appartient à « app ».
cat > "$WORK/init.sql" <<SQL
CREATE ROLE app LOGIN PASSWORD '$DBPASS';
CREATE DATABASE app OWNER app;
\c app
CREATE EXTENSION IF NOT EXISTS vector;
CREATE EXTENSION IF NOT EXISTS pg_trgm;
CREATE EXTENSION IF NOT EXISTS pgcrypto;
CREATE EXTENSION IF NOT EXISTS pg_stat_statements;
SQL
chmod 0644 "$WORK/init.sql"; chmod 0755 "$WORK"

docker network create "$NET" >/dev/null
docker volume create "$VOL" >/dev/null; docker volume create "$DBVOL" >/dev/null
# Disque du cluster (local-path) : racine à root, groupe fsGroup 1000, ouverte en écriture.
docker run --rm -v "$VOL":/v alpine sh -c 'chown 0:1000 /v && chmod 2777 /v' >/dev/null
docker run -d --name "$DB" --network "$NET" -v "$DBVOL":/var/lib/postgresql \
  -e POSTGRES_PASSWORD="$(openssl rand -hex 16)" -v "$WORK/init.sql":/docker-entrypoint-initdb.d/init.sql:ro \
  pgvector/pgvector:pg18 >/dev/null
docker run -d --name "$KV" --network "$NET" valkey/valkey:9.1.4 valkey-server --requirepass "$KVPASS" --appendonly yes >/dev/null
for _ in $(seq 60); do docker exec "$DB" pg_isready -U postgres -d app >/dev/null 2>&1 && break; sleep 1; done
sleep 2
ok "PostgreSQL (app non superutilisateur, extensions créées) et Valkey prêts"

start() {
  docker run -d --name "$W" --network "$NET" --user 1000:1000 "${secure[@]}" \
    --mount type=volume,src="$VOL",dst=/app/storage,volume-nocopy=true -p 127.0.0.1:$PORT:3000 \
    --env-file "$WORK/env" "$IMAGE" >/dev/null
  for _ in $(seq 400); do curl -fsS "$U/health" >/dev/null 2>&1 && return 0
    [ "$(docker inspect -f '{{.State.Running}}' "$W")" = true ] || fail "conteneur arrêté"; sleep 1; done
  fail "Chatwoot ne répond pas"
}
start
ok "base préparée, Chatwoot répond (/health)"
[ -z "$(docker image inspect -f '{{range $k, $v := .Config.Volumes}}{{$k}} {{end}}' "$IMAGE")" ] && ok "aucun VOLUME déclaré" || fail "VOLUME déclaré"
[ "$(docker exec "$W" id -u)" = 1000 ] && ok "processus en utilisateur 1000" || fail "pas en utilisateur 1000"
docker exec "$W" sh -c 'ps -o args' | grep -q '[s]idekiq' && ok "Sidekiq tourne dans le conteneur" || fail "Sidekiq absent"
docker exec "$W" sh -c 'ps -o args' | grep -qE "$DBPASS|$KVPASS" && fail "mot de passe dans les arguments" || ok "mots de passe absents des arguments"
code() { curl -s -o /dev/null -w '%{http_code}' "$@"; }
[ "$(code "$U/installation/onboarding")" = 403 ] && ok "mise en service fermée sans jeton (403)" || fail "mise en service ouverte sans jeton"
[ "$(code "$U/installation/onboarding?bisorun_setup=$(openssl rand -hex 32)")" = 403 ] && ok "mauvais jeton refusé" || fail "mauvais jeton accepté"
J="$WORK/jar"
loc=$(curl -s -c "$J" -o /dev/null -w '%{redirect_url}' "$U/installation/onboarding?bisorun_setup=$SETUP")
[ "$loc" = "$U/installation/onboarding" ] && ok "jeton accepté, renvoi sans le jeton dans l'adresse" || fail "renvoi : $loc"
grep -q "$SETUP" "$J" && fail "jeton en clair dans le cookie" || ok "cookie sans le jeton en clair"
curl -s -b "$J" -c "$J" "$U/installation/onboarding" > "$WORK/form.html"
grep -q 'user\[company\]' "$WORK/form.html" && ok "formulaire de mise en service" || fail "formulaire"
csrf=$(grep -o 'name="authenticity_token" value="[^"]*"' "$WORK/form.html" | head -1 | sed 's/.*value="//; s/"$//')
curl -s -b "$J" -c "$J" -o /dev/null --data-urlencode "authenticity_token=$csrf" \
  --data-urlencode "user[company]=Essai SARL" --data-urlencode "user[name]=Awa Diallo" \
  --data-urlencode "user[email]=awa@example.com" --data-urlencode "user[password]=$ADMINPW" "$U/installation/onboarding"
login() { curl -s -o /dev/null -w '%{http_code}' -H 'Content-Type: application/json' \
  -d "{\"email\":\"$1\",\"password\":\"$2\"}" "$U/auth/sign_in"; }
[ "$(login awa@example.com "$ADMINPW")" = 200 ] && ok "mise en service faite, connexion de l'administrateur choisi" || fail "connexion refusée"
[ "$(code -b "$J" "$U/installation/onboarding")" = 302 ] && ok "mise en service refermée" || fail "mise en service encore ouverte"
[ "$(code -H 'Content-Type: application/json' -d '{"user":{"email":"x@example.com","password":"Aa1!aaaaaaaa"}}' "$U/api/v1/accounts")" != 200 ] \
  && ok "inscription publique fermée" || fail "inscription publique ouverte"

# Pièce jointe (photo de profil) : écrite sur le disque par Rails.
curl -s -D "$WORK/h" -o /dev/null -H 'Content-Type: application/json' \
  -d "{\"email\":\"awa@example.com\",\"password\":\"$ADMINPW\"}" "$U/auth/sign_in"
hdr() { grep -i "^$1:" "$WORK/h" | head -1 | cut -d' ' -f2- | tr -d '\r'; }
printf '\x89PNG\r\n\x1a\n\0\0\0\rIHDR\0\0\0\x01\0\0\0\x01\x08\x06\0\0\0\x1f\x15\xc4\x89\0\0\0\rIDATx\x9cc\xf8\xff\xff?\0\x05\xfe\x02\xfe\xa7\x35\x81\x84\0\0\0\0IEND\xaeB`\x82' > "$WORK/a.png"
[ "$(code -X PUT -H "access-token: $(hdr access-token)" -H "client: $(hdr client)" -H "uid: $(hdr uid)" \
  -F "profile[avatar]=@$WORK/a.png;type=image/png" "$U/api/v1/profile")" = 200 ] || fail "envoi de la photo"
[ -n "$(docker exec "$W" find /app/storage -type f | head -1)" ] && ok "pièce jointe écrite sur le disque" || fail "rien sur le disque"
docker exec "$W" bundle exec rails runner 'b = ActiveStorage::Blob.last; v = b.variant(resize_to_fill: [32, 32]).processed; puts v.key.present?' 2>/dev/null | grep -q true \
  && ok "vignette générée (libvips)" || fail "vignette"

docker rm -f "$W" >/dev/null
start
[ "$(login awa@example.com "$ADMINPW")" = 200 ] && ok "après redémarrage : connexion intacte" || fail "connexion après redémarrage"
[ -n "$(docker exec "$W" find /app/storage -type f | head -1)" ] && ok "après redémarrage : pièces jointes intactes" || fail "disque vide"
echo "Essai terminé."
