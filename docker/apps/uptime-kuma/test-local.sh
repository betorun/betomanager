#!/usr/bin/env bash
# Essai local de l'image Uptime Kuma (ADR 0023), dans les conditions du
# cluster : non root (1000), aucune capacité, pas d'élévation de privilèges,
# disque monté, MariaDB d'application (base « app », utilisateur « app »).
# Parcourt la mise en service comme le client (lien avec le jeton, puis
# création de l'administrateur par le socket), la connexion et un redémarrage.
# Usage : ./test-local.sh [image]  (défaut bisorun-uptime-kuma:dev)
set -euo pipefail
IMAGE="${1:-bisorun-uptime-kuma:dev}"
NET=buk-test; DB=buk-db; W=buk-web; MAIL=buk-mail; VOL=buk-data; DBVOL=buk-maria; PORT=18095
WORK="$(mktemp -d)"
cleanup() { docker rm -f "$W" "$DB" "$MAIL" >/dev/null 2>&1 || true; docker volume rm "$VOL" "$DBVOL" >/dev/null 2>&1 || true; docker network rm "$NET" >/dev/null 2>&1 || true; rm -rf "$WORK"; }
trap cleanup EXIT; [ -n "${KEEP:-}" ] && trap - EXIT
cleanup; mkdir -p "$WORK"
ok() { printf '  ✓ %s\n' "$*"; }
fail() { printf '  ✗ %s\n' "$*"; docker logs "$W" 2>&1 | tail -15; exit 1; }
secure=(--cap-drop ALL --security-opt no-new-privileges)
umask 077
DBPASS="$(openssl rand -hex 24)"; SETUP="$(openssl rand -hex 32)"; ADMINPW="Kuma-$(openssl rand -hex 10)"
cat > "$WORK/env" <<ENV
UPTIME_KUMA_DB_HOSTNAME=$DB
UPTIME_KUMA_DB_PORT=3306
UPTIME_KUMA_DB_NAME=app
UPTIME_KUMA_DB_USERNAME=app
UPTIME_KUMA_DB_PASSWORD=$DBPASS
BISORUN_SETUP_TOKEN=$SETUP
ENV
chmod 0755 "$WORK"; chmod 0644 "$WORK/env"

docker network create "$NET" >/dev/null
docker volume create "$VOL" >/dev/null; docker volume create "$DBVOL" >/dev/null
# Disque du cluster (local-path) : racine à root, groupe fsGroup 1000, ouverte en écriture.
docker run --rm -v "$VOL":/v -v "$DBVOL":/d alpine sh -c 'chown 0:1000 /v && chmod 2777 /v && chown 999:999 /d' >/dev/null
docker run -d --name "$DB" --network "$NET" --user 999:999 "${secure[@]}" -v "$DBVOL":/var/lib/mysql \
  -e MARIADB_DATABASE=app -e MARIADB_USER=app -e MARIADB_PASSWORD="$DBPASS" -e MARIADB_RANDOM_ROOT_PASSWORD=1 \
  mariadb:11.8.9 >/dev/null
for _ in $(seq 60); do docker exec "$DB" mariadb-admin ping -h 127.0.0.1 --silent 2>/dev/null && break; sleep 1; done
ok "MariaDB prête (base app, utilisateur app)"
# Serveur SMTP d'essai (alertes par e-mail) et cible HTTP de la surveillance.
docker run -d --name "$MAIL" --network "$NET" axllent/mailpit:v1.29 >/dev/null

U="http://127.0.0.1:$PORT"
code() { curl -s -o /dev/null -w '%{http_code}' "$@" || true; }
start() {
  docker run -d --name "$W" --network "$NET" --user 1000:1000 "${secure[@]}" --memory 512m \
    --mount type=volume,src="$VOL",dst=/app/data,volume-nocopy=true -p 127.0.0.1:$PORT:8080 \
    --env-file "$WORK/env" "$IMAGE" >/dev/null
  # Prêt quand Uptime Kuma lui-même répond (la porte ne répond qu'une fois le serveur lancé).
  for _ in $(seq 180); do
    c="$(code "$U/")"; case "$c" in 403|200|302) return 0;; esac; sleep 1
  done
  fail "Uptime Kuma ne répond pas"
}
# Client socket.io d'Uptime Kuma, lancé dans l'image : $1 action, $2 cookie.
sock() {
  docker run --rm --network "$NET" "${secure[@]}" -e ACTION="$1" -e COOKIE="${2:-}" -e PW="$ADMINPW" -e TARGET="http://$W:8080" -e MAIL="$MAIL" \
    --entrypoint node "$IMAGE" -e '
const { io } = require("/app/node_modules/socket.io-client");
const s = io(process.env.TARGET, { transports: ["websocket"], reconnection: false, timeout: 8000,
  extraHeaders: process.env.COOKIE ? { Cookie: process.env.COOKIE } : {} });
const done = (m) => { console.log(m); s.close(); process.exit(0); };
setTimeout(() => done("timeout"), 15000);
s.on("connect_error", () => done("refused"));
// Le serveur enregistre ses gestionnaires après un premier envoi (info) : attendre.
s.on("connect", () => setTimeout(() => {
  const a = process.env.ACTION, pw = process.env.PW;
  if (a === "setup") s.emit("setup", "gerant", pw, (r) => done(r.ok ? "ok" : "ko:" + r.msg));
  if (a === "setup2") s.emit("setup", "intrus", pw, (r) => done(r.ok ? "ok" : "ko:" + r.msg));
  if (a === "login") s.emit("login", { username: "gerant", password: pw, token: "" }, (r) => done(r.ok ? "ok" : "ko"));
  const login = (next) => s.emit("login", { username: "gerant", password: pw, token: "" }, (r) => r.ok ? next() : done("login"));
  if (a === "mail") login(() => s.emit("testNotification", { type: "smtp", name: "essai", smtpHost: process.env.MAIL, smtpPort: 1025,
    smtpSecure: false, smtpIgnoreTLSError: true, smtpFrom: "kuma@example.com", smtpTo: "gerant@example.com" },
    (r) => done(r.ok ? "ok" : "ko:" + r.msg)));
  if (a === "monitor") login(() => {
    s.on("heartbeat", (h) => { if (h.status === 1) done("up"); else if (h.status === 0) done("down:" + h.msg); });
    s.emit("add", { name: "essai", type: "http", url: "http://" + process.env.MAIL + ":8025/", method: "GET", interval: 20,
      retryInterval: 20, resendInterval: 0, maxretries: 0, timeout: 16, maxredirects: 10, accepted_statuscodes: ["200-299"],
      notificationIDList: {}, ignoreTls: false, upsideDown: false, expiryNotification: false, conditions: [] },
      (r) => { if (!r.ok) done("ko:" + r.msg); });
  });
  if (a === "badlogin") s.emit("login", { username: "gerant", password: "x" + pw, token: "" }, (r) => done(r.ok ? "ok" : "ko"));
}, 1500));'
}

start
ok "schéma créé dans MariaDB, Uptime Kuma répond, mémoire plafonnée à 512 Mio"
[ "$(curl -fsS "$U/_bisorun/health")" = ok ] && ok "sonde /_bisorun/health" || fail "sonde"
[ "$(docker exec "$W" id -u)" = 1000 ] && ok "processus en utilisateur 1000" || fail "pas en utilisateur 1000"
[ -z "$(docker image inspect -f '{{range $k, $v := .Config.Volumes}}{{$k}} {{end}}' "$IMAGE")" ] && ok "aucun VOLUME déclaré" || fail "VOLUME déclaré"
docker exec "$W" sh -c 'for f in /proc/[0-9]*/cmdline; do tr "\0" " " < "$f"; echo; done' | grep -q "$DBPASS" \
  && fail "mot de passe de la base dans les arguments" || ok "mot de passe de la base absent des arguments"

[ "$(code "$U/")" = 403 ] && [ "$(code "$U/setup")" = 403 ] && ok "tout fermé sans le lien (403)" || fail "ouvert sans le lien"
[ "$(code "$U/socket.io/?EIO=4&transport=polling")" = 403 ] && ok "socket fermé sans le lien (polling)" || fail "socket ouvert (polling)"
[ "$(sock setup)" = refused ] && ok "création d'administrateur refusée sans le lien (websocket)" || fail "création possible sans le lien"
[ "$(code "$U/?bisorun_setup=$(openssl rand -hex 32)")" = 403 ] && ok "mauvais jeton refusé" || fail "mauvais jeton accepté"
H="$(curl -s -D - -o /dev/null "$U/?bisorun_setup=$SETUP")"
echo "$H" | grep -qi '^location: /setup' && ok "lien de la console : renvoi vers /setup" || fail "pas de renvoi vers /setup"
echo "$H" | grep -i '^set-cookie: bisorun_setup=' | grep -qi 'httponly' && echo "$H" | grep -i '^set-cookie:' | grep -qi 'secure' \
  && echo "$H" | grep -i '^set-cookie:' | grep -qi 'samesite=strict' && ok "cookie HttpOnly, Secure, SameSite=Strict" || fail "cookie mal protégé"
C="$(echo "$H" | sed -n 's/^[Ss]et-[Cc]ookie: \(bisorun_setup=[^;]*\).*/\1/p' | tr -d '\r')"
[ "$(code -H "Cookie: $C" "$U/setup")" = 200 ] && ok "page de création ouverte avec le cookie" || fail "page fermée avec le cookie"
[ "$(code -H "Cookie: bisorun_setup=$(openssl rand -hex 32)" "$U/")" = 403 ] && ok "cookie forgé refusé" || fail "cookie forgé accepté"
r="$(sock setup "$C")"; [ "$r" = ok ] && ok "administrateur créé par le lien" || fail "création de l'administrateur : $r"
sleep 3
[ "$(code "$U/dashboard")" = 200 ] && ok "porte effacée une fois le compte créé" || fail "porte encore fermée"
[ "$(sock setup2)" != ok ] && ok "pas de second administrateur" || fail "second administrateur créé"
curl -s -D - -o /dev/null "$U/?bisorun_setup=$SETUP" | tr -d '\r' | grep -qi '^location: /$' && ok "lien réutilisé : renvoi vers la connexion" || fail "lien réutilisé"
[ "$(sock login)" = ok ] && ok "connexion de l'administrateur choisi" || fail "connexion refusée"
[ "$(sock badlogin)" = ko ] && ok "mauvais mot de passe refusé" || fail "mauvais mot de passe accepté"
r="$(sock mail)"; [ "$r" = ok ] && ok "alerte e-mail envoyée (SMTP, nodemailer)" || fail "alerte e-mail : $r"
docker exec "$W" node -e 'fetch("http://'"$MAIL"':8025/api/v1/messages").then(r=>r.json()).then(j=>process.exit(j.total>0?0:1),()=>process.exit(1))' \
  && ok "e-mail reçu par le serveur SMTP" || fail "e-mail non reçu"
r="$(sock monitor)"; [ "$r" = up ] && ok "surveillance HTTP : cible en ligne" || fail "surveillance HTTP : $r"

docker rm -f "$W" >/dev/null
start
[ "$(code "$U/dashboard")" = 200 ] && ok "après redémarrage : porte toujours effacée" || fail "porte refermée après redémarrage"
[ "$(sock login)" = ok ] && ok "après redémarrage : connexion intacte" || fail "connexion après redémarrage"
echo "Essai terminé."
