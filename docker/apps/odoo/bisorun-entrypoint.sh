#!/usr/bin/env bash
# Démarrage d'Odoo sur Bisorun (ADR 0023), en utilisateur odoo, sans root.
#
# - Base : PostgreSQL gérée de la plateforme (HOST, PORT, USER, PASSWORD ;
#   base « app »). Configuration écrite à chaque démarrage dans /tmp (0600) :
#   le mot de passe n'apparaît pas dans les arguments du processus.
# - Gestionnaire de bases fermé (list_db = False) et mot de passe maître
#   aléatoire, jamais conservé : personne ne peut supprimer ni dupliquer la
#   base par l'API d'Odoo.
# - Premier démarrage : la base est initialisée ici (modules base et
#   bisorun_setup) ; le compte administrateur reçoit un mot de passe que
#   personne ne connaît. Le client choisit le sien sur /bisorun/setup, avec
#   le jeton de la console.
set -Eeuo pipefail

for v in HOST USER PASSWORD; do
	if [ -z "${!v:-}" ]; then echo >&2 "Bisorun : variable $v manquante"; exit 1; fi
done
PORT="${PORT:-5432}"
CONF="${ODOO_RC:-/tmp/bisorun-odoo.conf}"

umask 077
ADMIN_PASSWD="$(python3 -c 'import secrets; print(secrets.token_hex(32))')"
cat > "$CONF" <<CONF
[options]
addons_path = /usr/local/share/bisorun/odoo-addons,/mnt/extra-addons
data_dir = /var/lib/odoo
db_host = $HOST
db_port = $PORT
db_user = $USER
db_password = $PASSWORD
db_name = app
dbfilter = ^app\$
list_db = False
admin_passwd = $ADMIN_PASSWD
proxy_mode = True
http_interface = 0.0.0.0
http_port = 8069
workers = 0
max_cron_threads = 1
CONF
unset ADMIN_PASSWD

# Attendre la base, puis savoir si elle est initialisée (module
# bisorun_setup installé : l'initialisation est allée au bout).
state="$(python3 - <<'PY'
import os, sys, time
import psycopg2
deadline = time.time() + 300
while True:
    try:
        conn = psycopg2.connect(host=os.environ["HOST"], port=os.environ.get("PORT", "5432"),
                                user=os.environ["USER"], password=os.environ["PASSWORD"], dbname="app",
                                connect_timeout=5)
        break
    except psycopg2.OperationalError as e:
        if time.time() > deadline:
            print("unreachable"); sys.exit(0)
        print("Bisorun : base pas encore joignable", file=sys.stderr)
        time.sleep(3)
cur = conn.cursor()
cur.execute("SELECT to_regclass('public.ir_module_module') IS NOT NULL")
if not cur.fetchone()[0]:
    print("empty")
else:
    cur.execute("SELECT state FROM ir_module_module WHERE name = 'bisorun_setup'")
    row = cur.fetchone()
    print("ready" if row and row[0] == "installed" else "partial")
PY
)"
case "$state" in
	unreachable) echo >&2 "Bisorun : base injoignable"; exit 1 ;;
	empty|partial)
		echo >&2 "Bisorun : initialisation de la base Odoo ($state)"
		odoo -c "$CONF" -d app -i base,bisorun_setup --load-language=fr_FR --stop-after-init --no-http
		;;
esac

if [ "${1:-}" = odoo ]; then shift; fi
exec odoo -c "$CONF" "$@"
