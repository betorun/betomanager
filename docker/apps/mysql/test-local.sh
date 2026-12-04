#!/usr/bin/env bash
# Essai local de l'image MySQL du catalogue des Services, dans les conditions
# du cluster et avec les réglages du modèle (internal/modules/addons/domain/
# catalog.go) : utilisateur 999, aucune capacité, pas d'élévation de
# privilèges, disque monté, mémoire plafonnée à la plus petite taille
# permise pour MySQL (small, 512 Mio : MinSize du modèle). Parcourt la création (base et utilisateur « app »), les refus
# (root à distance, anonyme), la sonde, la sauvegarde et la restauration par
# les commandes du modèle, puis la montée de version 8.4 → 9.7 sur le même
# disque. Journal binaire coupé (pas de réplication ; il remplirait le disque).
# Usage : ./test-local.sh <image 9.7> <image 8.4>
set -euo pipefail
NEW="${1:?image 9.7}"; OLD="${2:?image 8.4}"
NET=bmy-test; W=bmy; C=bmy-client; VOL=bmy-data
cleanup() { docker rm -f "$W" "$C" >/dev/null 2>&1 || true; docker volume rm "$VOL" >/dev/null 2>&1 || true; docker network rm "$NET" >/dev/null 2>&1 || true; }
trap cleanup EXIT; [ -n "${KEEP:-}" ] && trap - EXIT
cleanup
ok() { printf '  ✓ %s\n' "$*"; }
fail() { printf '  ✗ %s\n' "$*"; docker inspect "$W" --format 'état={{.State.Status}} manque de mémoire={{.State.OOMKilled}} code={{.State.ExitCode}}' 2>/dev/null; docker logs "$W" 2>&1 | tail -20; exit 1; }
secure=(--cap-drop ALL --security-opt no-new-privileges)
PASS="$(openssl rand -hex 32)"
MEM=536870912
WORK="$(mktemp -d)"

docker network create "$NET" >/dev/null
docker volume create "$VOL" >/dev/null
# Disque du cluster (local-path) : racine à root, groupe fsGroup 999, ouverte en écriture.
docker run --rm -v "$VOL":/v alpine sh -c 'chown 0:999 /v && chmod 2777 /v' >/dev/null

start() { # $1 : image
  docker run -d --name "$W" --network "$NET" --user 999:999 "${secure[@]}" --memory "$MEM" \
    --mount type=volume,src="$VOL",dst=/var/lib/mysql,volume-nocopy=true \
    -e ADDON_PASSWORD="$PASS" -e MYSQL_PASSWORD="$PASS" -e MYSQL_ROOT_PASSWORD="$PASS" \
    -e MYSQL_DATABASE=app -e MYSQL_USER=app -e MYSQL_ROOT_HOST=localhost \
    "$1" docker-entrypoint.sh mysqld --innodb-buffer-pool-size=$((MEM / 2)) \
    --max-connections=100 --skip-name-resolve --performance-schema=OFF --skip-log-bin --mysqlx=OFF >/dev/null
  for _ in $(seq 300); do
    # Sonde du modèle : ping répond sans identifiants.
    docker exec "$W" mysqladmin ping -h 127.0.0.1 --silent >/dev/null 2>&1 \
      && docker exec -e MYSQL_PWD="$PASS" "$W" mysql -h 127.0.0.1 -u app -e 'SELECT 1' app >/dev/null 2>&1 && return 0
    [ "$(docker inspect -f '{{.State.Running}}' "$W")" = true ] || fail "MySQL s'est arrêté ($1)"
    sleep 1
  done
  fail "MySQL ne répond pas ($1)"
}
# Client dans le réseau du projet (image du service, comme le Job de sauvegarde).
sql() { docker run --rm --network "$NET" -e MYSQL_PWD="$PASS" "$NEW" mysql -h "$W" -u app -N -B app -e "$1"; }

start "$OLD"
ok "8.4 : base app créée, sonde au vert, mémoire plafonnée à 512 Mio"
[ "$(docker exec "$W" id -u)" = 999 ] && ok "processus en utilisateur 999" || fail "pas en utilisateur 999"
docker exec "$W" sh -c 'command -v mysqlsh' >/dev/null 2>&1 && fail "MySQL Shell encore présent" || ok "MySQL Shell retiré"
docker exec "$W" ps -eo args 2>/dev/null | grep -q "$PASS" && fail "mot de passe dans les arguments" || ok "mot de passe absent des arguments"

# Refus.
docker run --rm --network "$NET" "$NEW" bash -c "</dev/tcp/$W/33060" >/dev/null 2>&1 \
  && fail "port 33060 (protocole X) ouvert" || ok "protocole X fermé (port 33060)"
docker run --rm --network "$NET" -e MYSQL_PWD="$PASS" "$NEW" mysql -h "$W" -u root -e 'SELECT 1' >/dev/null 2>&1 \
  && fail "root joignable depuis le réseau" || ok "root refusé depuis le réseau (localhost seulement)"
docker run --rm --network "$NET" "$NEW" mysql -h "$W" -u app -e 'SELECT 1' >/dev/null 2>&1 \
  && fail "connexion sans mot de passe acceptée" || ok "connexion sans mot de passe refusée"
[ "$(sql "SELECT COUNT(*) FROM mysql.user" 2>/dev/null || echo refus)" = refus ] && ok "app ne lit pas les comptes (droits sur app seulement)" || fail "app lit mysql.user"

sql "CREATE TABLE commandes (id INT PRIMARY KEY AUTO_INCREMENT, client VARCHAR(40)); INSERT INTO commandes (client) VALUES ('awa'),('kofi'),('moussa');
     CREATE TRIGGER t_bi BEFORE INSERT ON commandes FOR EACH ROW SET NEW.client = LOWER(NEW.client);
     CREATE PROCEDURE compte() SELECT COUNT(*) FROM commandes;"
[ "$(sql 'SELECT COUNT(*) FROM commandes')" = 3 ] && ok "écriture : table, déclencheur et procédure" || fail "écriture"

# Sauvegarde et restauration : commandes du modèle (Template.Backup).
# 9.x : politiques de masquage ignorées (app n'y a pas droit ; option absente en 8.4).
dump='mask=""; case "$(mysqldump --help)" in *--masking-policies*) mask="--skip-masking-policies" ;; esac; mysqldump -h "$ADDON_HOST" -u app --single-transaction --routines --triggers --events --no-tablespaces --set-gtid-purged=OFF $mask --add-drop-database --databases app | gzip -c > "$BACKUP_FILE"'
restore='gunzip -c "$BACKUP_FILE" | mysql -h "$ADDON_HOST" -u app'
job() { # $1 : image du service (le Job tourne dans l'image du service), $2 : script
  docker run --rm --name "$C" --network "$NET" --user 999:999 -e MYSQL_PWD="$PASS" -e ADDON_HOST="$W" \
    -e BACKUP_FILE=/backup/copie.sql.gz -v "$VOL-backup":/backup "$1" bash -c "set -o pipefail; $2"
}
backup() { # $1 : image
  job "$1" "$dump" 2>"$WORK/err" || { cat "$WORK/err"; fail "sauvegarde"; }
  grep -iv "warning" "$WORK/err" | grep -q . && { cat "$WORK/err"; fail "sauvegarde : messages inattendus"; }
  return 0
}
docker volume create "$VOL-backup" >/dev/null; docker run --rm -v "$VOL-backup":/b alpine chmod 777 /b
trap 'cleanup; docker volume rm "$VOL-backup" >/dev/null 2>&1 || true; rm -rf "$WORK"' EXIT
backup "$OLD"
ok "8.4 : sauvegarde cohérente (mysqldump, mot de passe par MYSQL_PWD)"
sql "DROP TABLE commandes; DROP PROCEDURE compte;"
job "$OLD" "$restore" || fail "restauration"
[ "$(sql 'SELECT COUNT(*) FROM commandes')" = 3 ] && [ "$(sql 'CALL compte()')" = 3 ] \
  && [ "$(sql "SELECT COUNT(*) FROM information_schema.TRIGGERS WHERE TRIGGER_SCHEMA='app'")" = 1 ] \
  && ok "restauration : table, procédure et déclencheur revenus" || fail "restauration incomplète"

# Montée de version sur le même disque (le serveur met le dictionnaire à jour seul).
docker rm -f "$W" >/dev/null
start "$NEW"
v="$(sql 'SELECT VERSION()')"
case "$v" in 9.7.*) ok "montée 8.4 → $v sur le même disque" ;; *) fail "version inattendue : $v" ;; esac
[ "$(sql 'SELECT COUNT(*) FROM commandes')" = 3 ] && [ "$(sql 'CALL compte()')" = 3 ] && ok "après la montée : données et procédure intactes" || fail "données après la montée"
sql "INSERT INTO commandes (client) VALUES ('ADJOA')"
backup "$NEW"
ok "9.7 : sauvegarde sans erreur (politiques de masquage ignorées)"
sql "DELETE FROM commandes"
job "$NEW" "$restore" || fail "restauration 9.7"
[ "$(sql 'SELECT COUNT(*) FROM commandes')" = 4 ] && [ "$(sql "SELECT client FROM commandes WHERE id=4")" = adjoa ] \
  && ok "9.7 : restauration complète (déclencheur appliqué : adjoa)" || fail "restauration 9.7 incomplète"
echo "Essai terminé."
