#!/usr/bin/env bash
# Essai local de l'image NATS du catalogue des Services (ADR 0026), dans les
# conditions du cluster : non root (1000), aucune capacité, pas d'élévation
# de privilèges, disque monté, mémoire plafonnée. Parcourt ce que fait un
# client avec NATS_URL (publication, clé-valeur, flux), les refus
# (anonyme, mauvais mot de passe, supervision fermée), un redémarrage et le
# mode sans disque.
# Usage : ./test-local.sh [image]  (défaut bisorun-nats:dev)
set -euo pipefail
IMAGE="${1:-bisorun-nats:dev}"
BOX=natsio/nats-box:0.20.2-nonroot
NET=bnats-test; W=bnats; VOL=bnats-data
cleanup() { docker rm -f "$W" >/dev/null 2>&1 || true; docker volume rm "$VOL" >/dev/null 2>&1 || true; docker network rm "$NET" >/dev/null 2>&1 || true; }
trap cleanup EXIT; [ -n "${KEEP:-}" ] && trap - EXIT
cleanup
ok() { printf '  ✓ %s\n' "$*"; }
fail() { printf '  ✗ %s\n' "$*"; docker logs "$W" 2>&1 | tail -15; exit 1; }
secure=(--cap-drop ALL --security-opt no-new-privileges)
PASS="$(openssl rand -hex 32)"
MEM=$((64 * 1024 * 1024))
# Disque choisi (1 Gi) : le volume Docker, comme local-path, ne l'impose pas.
DISK=1073741824
URL="nats://app:$PASS@$W:4222"

docker network create "$NET" >/dev/null
docker volume create "$VOL" >/dev/null
# Disque du cluster (local-path) : racine à root, groupe fsGroup 1000, ouverte en écriture.
docker run --rm -v "$VOL":/v alpine sh -c 'chown 0:1000 /v && chmod 2777 /v' >/dev/null
docker pull -q "$BOX" >/dev/null

nats() { docker run --rm --network "$NET" "$BOX" nats "$@"; }
start() { # $1 : mode
  local disk=()
  [ "$1" = persistent ] && disk=(--mount type=volume,src="$VOL",dst=/data,volume-nocopy=true)
  docker run -d --name "$W" --network "$NET" --user 1000:1000 "${secure[@]}" --memory 256m \
    "${disk[@]}" -e ADDON_PASSWORD="$PASS" -e NATS_MODE="$1" -e NATS_MAX_MEMORY_STORE="$MEM" -e ADDON_DISK_BYTES="$DISK" \
    -e GOMEMLIMIT=200MiB "$IMAGE" >/dev/null
  for _ in $(seq 30); do
    docker exec "$W" wget -q -O /dev/null 'http://127.0.0.1:8222/healthz?js-enabled-only=true' 2>/dev/null && return 0
    sleep 1
  done
  fail "NATS ne répond pas (mode $1)"
}

# Refus au démarrage.
docker run --rm --user 1000:1000 "$IMAGE" >/dev/null 2>&1 && fail "démarre sans mot de passe" || ok "refus de démarrer sans mot de passe"
docker run --rm --user 1000:1000 -e ADDON_PASSWORD='abc"} x' "$IMAGE" >/dev/null 2>&1 && fail "mot de passe non hexadécimal accepté" || ok "mot de passe non hexadécimal refusé"

start persistent
ok "sonde de santé (JetStream compris) au vert, mémoire plafonnée à 256 Mio"
[ "$(docker exec "$W" id -u)" = 1000 ] && ok "processus en utilisateur 1000" || fail "pas en utilisateur 1000"
[ -z "$(docker image inspect -f '{{range $k, $v := .Config.Volumes}}{{$k}} {{end}}' "$IMAGE")" ] && ok "aucun VOLUME déclaré" || fail "VOLUME déclaré"
docker exec "$W" ps -o args | grep -q "$PASS" && fail "mot de passe dans les arguments" || ok "mot de passe absent des arguments"
docker exec "$W" sh -c 'tr "\0" "\n" < /proc/1/environ' | grep -q ADDON_PASSWORD && fail "mot de passe dans l'environnement du serveur" || ok "mot de passe absent de l'environnement du serveur"
[ "$(docker exec "$W" sh -c 'stat -c %a /tmp/nats.*')" = 600 ] && ok "configuration lisible par le seul processus (600)" || fail "droits de la configuration"
jsz="$(docker exec "$W" wget -qO- http://127.0.0.1:8222/jsz)"
echo "$jsz" | grep -q "\"max_memory\": $MEM" && ok "mémoire des flux calée sur la taille ($MEM octets)" || fail "max_memory inattendu"
echo "$jsz" | grep -q "\"max_storage\": $((DISK / 10 * 9))," && ok "flux sur disque bornés à 90 % du disque choisi, pas du disque du nœud" || fail "max_storage inattendu : $(echo "$jsz" | grep max_storage)"
echo "$jsz" | grep -q '"store_dir": "/data/jetstream"' && ok "flux rangés sur le disque (/data/jetstream)" || fail "store_dir inattendu"

# Réseau : seul 4222 est ouvert, l'authentification est obligatoire.
docker run --rm --network "$NET" "$BOX" wget -q -T 3 -O /dev/null "http://$W:8222/varz" 2>/dev/null && fail "supervision joignable depuis le réseau" || ok "supervision fermée au réseau (127.0.0.1 seulement)"
nats -s "nats://$W:4222" pub x y >/dev/null 2>&1 && fail "connexion anonyme acceptée" || ok "connexion anonyme refusée"
nats -s "nats://app:$(openssl rand -hex 32)@$W:4222" pub x y >/dev/null 2>&1 && fail "mauvais mot de passe accepté" || ok "mauvais mot de passe refusé"

# Ce que fait un client avec NATS_URL.
nats -s "$URL" pub essai.bonjour salut >/dev/null 2>&1 && ok "publication avec NATS_URL (identifiants dans l'adresse)" || fail "publication"
nats -s "$URL" kv add config >/dev/null && nats -s "$URL" kv put config cle valeur >/dev/null \
  && [ "$(nats -s "$URL" kv get config cle --raw)" = valeur ] && ok "clé-valeur JetStream" || fail "clé-valeur"
nats -s "$URL" stream add EVENTS --subjects 'events.>' --storage file --defaults >/dev/null && ok "flux sur disque créé" || fail "création du flux"
for i in 1 2 3; do nats -s "$URL" pub events.commande "n$i" >/dev/null 2>&1; done
msgs() { nats -s "$URL" stream info EVENTS -j | sed -n 's/.*"messages": \([0-9]*\).*/\1/p' | head -1; }
[ "$(msgs)" = 3 ] && ok "3 messages gardés dans le flux" || fail "messages du flux : $(msgs)"

docker rm -f "$W" >/dev/null
start persistent
[ "$(msgs)" = 3 ] && ok "après redémarrage : 3 messages toujours là" || fail "après redémarrage : $(msgs) messages"
[ "$(nats -s "$URL" kv get config cle --raw)" = valeur ] && ok "après redémarrage : clé-valeur intact" || fail "clé-valeur perdu"
docker rm -f "$W" >/dev/null

# Mode sans disque : rien ne doit s'écrire.
start memory
nats -s "$URL" stream add DISK --subjects 'd.>' --storage file --defaults >/dev/null 2>&1 && fail "flux sur disque accepté en mode mémoire" || ok "mode mémoire : flux sur disque refusé"
nats -s "$URL" stream add RAM --subjects 'r.>' --storage memory --defaults >/dev/null && nats -s "$URL" pub r.a b >/dev/null 2>&1 && ok "mode mémoire : flux en mémoire accepté" || fail "flux en mémoire"
echo "Essai terminé."
