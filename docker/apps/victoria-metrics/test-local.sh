#!/usr/bin/env bash
# Essai local de l'image VictoriaMetrics (ADR 0023), dans les conditions du
# cluster : non root (1000), aucune capacité, pas d'élévation de privilèges,
# disque monté. Parcourt la génération des identifiants comme le client (avec
# le jeton), l'envoi et la lecture de métriques, la régénération, les
# réglages VM_* et un redémarrage.
# Usage : ./test-local.sh [image]  (défaut bisorun-vm:dev)
set -euo pipefail
IMAGE="${1:-bisorun-vm:dev}"
NET=bvm-test; W=bvm-web; VOL=bvm-data; PORT=18096
WORK="$(mktemp -d)"
cleanup() { docker rm -f "$W" >/dev/null 2>&1 || true; docker volume rm "$VOL" >/dev/null 2>&1 || true; docker network rm "$NET" >/dev/null 2>&1 || true; rm -rf "$WORK"; }
trap cleanup EXIT; [ -n "${KEEP:-}" ] && trap - EXIT
cleanup; mkdir -p "$WORK"
ok() { printf '  ✓ %s\n' "$*"; }
fail() { printf '  ✗ %s\n' "$*"; docker logs "$W" 2>&1 | tail -15; exit 1; }
secure=(--cap-drop ALL --security-opt no-new-privileges)
umask 077
SETUP="$(openssl rand -hex 32)"
# Le client tente d'ouvrir VictoriaMetrics en direct : sans effet (la ligne
# de commande prime) ; rétention réglée à 3 mois.
printf 'BISORUN_SETUP_TOKEN=%s\nVM_httpListenAddr=0.0.0.0:8428\nVM_retentionPeriod=3\n' "$SETUP" > "$WORK/env"

docker network create "$NET" >/dev/null
docker volume create "$VOL" >/dev/null
# Disque du cluster (local-path) : racine à root, groupe fsGroup 1000, ouverte en écriture.
docker run --rm -v "$VOL":/v alpine sh -c 'chown 0:1000 /v && chmod 2777 /v' >/dev/null

U="http://127.0.0.1:$PORT"
code() { curl -s -o /dev/null -w '%{http_code}' "$@" || true; }
start() {
  docker run -d --name "$W" --network "$NET" --user 1000:1000 "${secure[@]}" --memory 256m \
    --mount type=volume,src="$VOL",dst=/storage,volume-nocopy=true -p 127.0.0.1:$PORT:8080 \
    --env-file "$WORK/env" "$IMAGE" >/dev/null
  for _ in $(seq 60); do [ "$(code "$U/_bisorun/health")" = 200 ] && return 0; sleep 1; done
  fail "VictoriaMetrics ne répond pas"
}
start
ok "VictoriaMetrics répond (/_bisorun/health), mémoire plafonnée à 256 Mio"
[ "$(docker exec "$W" id -u)" = 1000 ] && ok "processus en utilisateur 1000" || fail "pas en utilisateur 1000"
[ -z "$(docker image inspect -f '{{range $k, $v := .Config.Volumes}}{{$k}} {{end}}' "$IMAGE")" ] && ok "aucun VOLUME déclaré" || fail "VOLUME déclaré"
vpid="$(docker exec "$W" pgrep -f /usr/local/bin/victoria-metrics | head -1)"
docker exec "$W" sh -c "tr '\0' '\n' < /proc/$vpid/environ" | grep -q BISORUN_SETUP_TOKEN \
  && fail "jeton transmis à VictoriaMetrics" || ok "jeton gardé hors de VictoriaMetrics"
[ "$(docker run --rm --network "$NET" curlimages/curl:8.17.0 -s -o /dev/null -w '%{http_code}' --max-time 3 "http://$W:8428/health" || true)" = 000 ] \
  && ok "VictoriaMetrics injoignable en direct (127.0.0.1, VM_httpListenAddr sans effet)" || fail "VictoriaMetrics joignable sans authentification"

[ "$(code "$U/api/v1/query?query=1")" = 401 ] && ok "requêtes fermées avant les identifiants (401)" || fail "requêtes ouvertes"
[ "$(code "$U/metrics")" = 401 ] && ok "métriques internes fermées" || fail "métriques internes ouvertes"
S="$U/_bisorun/setup"
[ "$(code "$S")" = 403 ] && ok "page fermée sans jeton (403)" || fail "page ouverte sans jeton"
[ "$(code "$S?bisorun_setup=$(openssl rand -hex 32)")" = 403 ] && ok "mauvais jeton refusé" || fail "mauvais jeton accepté"
curl -fsS "$S?bisorun_setup=$SETUP" | grep -q 'Générer les identifiants' && ok "page avec le jeton" || fail "page"
curl -s -D "$WORK/h" -o "$WORK/p" -H 'X-Forwarded-Proto: https' -H 'Host: metriques.example.com' --data-urlencode "bisorun_setup=$SETUP" "$S"
grep -qi '^cache-control: no-store' "$WORK/h" && ok "page non mise en cache" || fail "page en cache"
PW="$(sed -n 's/.*<code id="pw">\([^<]*\)<.*/\1/p' "$WORK/p")"
[ "${#PW}" -ge 40 ] && ok "identifiants générés (mot de passe de ${#PW} caractères, affiché une fois)" || fail "pas de mot de passe"
grep -q 'https://metriques.example.com/api/v1/write' "$WORK/p" && ok "adresse publique https dans les instructions" || fail "adresse publique"
[ "$(docker exec "$W" stat -c '%a' /storage/.bisorun-auth)" = 600 ] && ok "empreinte sur le disque (0600)" || fail "droits du fichier"
docker exec "$W" grep -q "$PW" /storage/.bisorun-auth && fail "mot de passe en clair sur le disque" || ok "mot de passe absent du disque"
curl -fsS "$S?bisorun_setup=$SETUP" | grep -q 'existent déjà' && ok "page : identifiants déjà créés" || fail "page après création"
[ "$(code --data-urlencode "bisorun_setup=$SETUP" "$S")" = 422 ] && ok "régénération refusée sans confirmation" || fail "régénération sans confirmation"

A=(-u "metrics:$PW")
[ "$(code -u "metrics:x$PW" "$U/api/v1/query?query=1")" = 401 ] && ok "mauvais mot de passe refusé" || fail "mauvais mot de passe accepté"
# Horodatée d'une minute plus tôt : les 30 dernières secondes ne sont pas
# encore lisibles (-search.latencyOffset).
curl -fsS "${A[@]}" --data-binary "commandes_total{boutique=\"dakar\"} 42 $(( ($(date +%s) - 60) * 1000 ))" "$U/api/v1/import/prometheus" && ok "métrique envoyée (import Prometheus)" || fail "envoi"
curl -fsS "${A[@]}" "$U/internal/force_flush" >/dev/null
q() { curl -fsS "${A[@]}" --get --data-urlencode "query=$1" "$U/api/v1/query"; }
q 'commandes_total{boutique="dakar"}' | grep -q '"42"' && ok "métrique relue en PromQL (source Prometheus de Grafana)" || fail "lecture PromQL"
curl -fsS "${A[@]}" "$U/flags" | grep -q 'retentionPeriod="3"' && ok "réglage VM_retentionPeriod appliqué" || fail "réglage VM_*"

# Arrêt comme sur le cluster (SIGTERM transmis par le relais) : arrêt propre.
docker stop -t 30 "$W" >/dev/null; docker rm "$W" >/dev/null
start
docker logs "$W" 2>&1 | grep -q 'unclean' && fail "arrêt précédent non propre" || ok "arrêt propre (SIGTERM transmis)"
q 'commandes_total{boutique="dakar"}' | grep -q '"42"' && ok "après redémarrage : données et identifiants intacts" || fail "après redémarrage"

curl -s -o "$WORK/p2" --data-urlencode "bisorun_setup=$SETUP" -d replace=1 "$S"
PW2="$(sed -n 's/.*<code id="pw">\([^<]*\)<.*/\1/p' "$WORK/p2")"
[ -n "$PW2" ] && [ "$PW2" != "$PW" ] && ok "nouveau mot de passe généré" || fail "régénération"
[ "$(code "${A[@]}" "$U/api/v1/query?query=1")" = 401 ] && ok "ancien mot de passe coupé" || fail "ancien mot de passe encore valable"
[ "$(code -u "metrics:$PW2" "$U/api/v1/query?query=1")" = 200 ] && ok "nouveau mot de passe accepté" || fail "nouveau mot de passe refusé"
echo "Essai terminé."
