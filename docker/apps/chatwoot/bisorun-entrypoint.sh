#!/bin/sh
# Démarrage de Chatwoot (Bisorun) : prépare la base (schéma au premier
# démarrage, migrations ensuite), puis lance Rails et Sidekiq ; si l'un
# s'arrête, le conteneur s'arrête (Kubernetes le relance).
set -eu

for v in POSTGRES_HOST POSTGRES_USERNAME POSTGRES_PASSWORD POSTGRES_DATABASE REDIS_URL SECRET_KEY_BASE FRONTEND_URL; do
  eval "val=\${$v:-}"
  [ -n "$val" ] || { echo "bisorun: variable $v manquante" >&2; exit 1; }
done
export POSTGRES_PORT="${POSTGRES_PORT:-5432}"

echo "bisorun: attente de la base ${POSTGRES_HOST}:${POSTGRES_PORT}"
i=0
until pg_isready -q -h "$POSTGRES_HOST" -p "$POSTGRES_PORT" -U "$POSTGRES_USERNAME" -d "$POSTGRES_DATABASE"; do
  i=$((i + 1)); [ "$i" -lt 150 ] || { echo "bisorun: base injoignable" >&2; exit 1; }
  sleep 2
done

rm -f /app/tmp/pids/server.pid
# Schéma et données initiales au premier démarrage, migrations ensuite.
POSTGRES_STATEMENT_TIMEOUT=600s bundle exec rails db:chatwoot_prepare

bundle exec sidekiq -C config/sidekiq.yml &
SIDEKIQ=$!
bundle exec rails server -p 3000 -b 0.0.0.0 &
WEB=$!

stop() { kill -TERM "$WEB" "$SIDEKIQ" 2>/dev/null || true; wait; exit 0; }
trap stop TERM INT

while kill -0 "$WEB" 2>/dev/null && kill -0 "$SIDEKIQ" 2>/dev/null; do
  sleep 2
done
echo "bisorun: Rails ou Sidekiq s'est arrêté" >&2
kill -TERM "$WEB" "$SIDEKIQ" 2>/dev/null || true
wait || true
exit 1
