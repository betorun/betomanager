#!/bin/sh
# Démarrage de NATS pour le catalogue des Services (ADR 0026).
#
# La configuration est écrite ici, jamais par le client :
#   ADDON_PASSWORD          mot de passe de l'utilisateur « app » (obligatoire,
#                           hexadécimal) ; écrit dans un fichier lisible par
#                           le seul processus, jamais en argument ;
#   NATS_MODE               persistent (JetStream sur /data) ou memory (rien
#                           sur disque) ;
#   NATS_MAX_MEMORY_STORE   octets permis aux flux en mémoire ;
#   GOMEMLIMIT              posé par la plateforme (≈ 80 % de la limite) ;
#   ADDON_DISK_BYTES        taille du disque choisi (posée par la plateforme,
#                           suivie à l'agrandissement) : le stockage du cluster
#                           (local-path) ne l'impose pas, df voit le disque du
#                           nœud entier.
# Supervision sur 127.0.0.1:8222 seulement (sonde), jamais sur le réseau.
# Fermés : grappe, passerelles, nœuds feuilles, WebSocket, MQTT.
set -eu

: "${ADDON_PASSWORD:?ADDON_PASSWORD manquant}"
case "$ADDON_PASSWORD" in
  *[!0-9a-f]*) echo "ADDON_PASSWORD doit être hexadécimal" >&2; exit 1 ;;
esac
[ "${#ADDON_PASSWORD}" -ge 32 ] || { echo "ADDON_PASSWORD trop court" >&2; exit 1; }

mode="${NATS_MODE:-persistent}"
mem="${NATS_MAX_MEMORY_STORE:-67108864}"
case "$mem" in ''|*[!0-9]*) echo "NATS_MAX_MEMORY_STORE invalide" >&2; exit 1 ;; esac

case "$mode" in
  persistent)
    [ -w /data ] || { echo "/data non inscriptible" >&2; exit 1; }
    store=/data
    # 90 % du disque : NATS refuse une écriture au lieu de remplir le disque.
    # Disque = le plus petit entre la taille choisie et ce que voit df.
    kb=$(df -Pk /data | awk 'NR==2 {print $2}')
    disk=$((kb * 1024))
    case "${ADDON_DISK_BYTES:-}" in
      '') ;;
      *[!0-9]*) echo "ADDON_DISK_BYTES invalide" >&2; exit 1 ;;
      *) [ "$ADDON_DISK_BYTES" -lt "$disk" ] && disk=$ADDON_DISK_BYTES ;;
    esac
    file=$((disk / 10 * 9))
    ;;
  memory)
    store=/tmp
    # Aucun flux sur disque : 0 octet permis (refus explicite à la création).
    file=0
    ;;
  *) echo "NATS_MODE inconnu : $mode" >&2; exit 1 ;;
esac

umask 077
conf=$(mktemp /tmp/nats.XXXXXX)
cat > "$conf" <<CONF
server_name: bisorun
listen: 0.0.0.0:4222
http: 127.0.0.1:8222
max_payload: 1MB
authorization {
  user: app
  password: "$ADDON_PASSWORD"
}
jetstream {
  store_dir: "$store"
  max_memory_store: $mem
  max_file_store: $file
}
CONF
unset ADDON_PASSWORD

exec /usr/local/bin/nats-server -c "$conf"
