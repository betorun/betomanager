<?php
/*
 * Tâches planifiées de Dolibarr, appelées toutes les 5 minutes par le cron
 * de la plateforme (ADR 0023), sur le réseau privé du projet.
 *
 * Le cron s'authentifie par l'en-tête X-Bisorun-Cron (BISORUN_CRON_TOKEN,
 * variable secrète). On lance ensuite le script officiel
 * public/cron/cron_run_jobs_by_url.php avec la clé CRON_KEY de Dolibarr
 * (créée si vide) et le premier administrateur actif : le nom de connexion
 * choisi à l'installation, ou changé depuis, n'a pas à être connu.
 */
$expected = (string) getenv('BISORUN_CRON_TOKEN');
$given = isset($_SERVER['HTTP_X_BISORUN_CRON']) ? (string) $_SERVER['HTTP_X_BISORUN_CRON'] : '';
if ($expected === '' || !hash_equals($expected, $given)) {
	http_response_code(403);
	exit("forbidden\n");
}
header('Content-Type: text/plain; charset=utf-8');
if (!is_file('/var/www/documents/install.lock')) {
	exit("not installed yet\n"); // rien à faire avant l'installation
}

chdir('/var/www/html/public/cron');
require '/var/www/html/master.inc.php';
require_once DOL_DOCUMENT_ROOT.'/core/lib/admin.lib.php';

if (!isModEnabled('cron')) {
	exit("cron module disabled\n"); // désactivé par le client : pas une erreur
}
$key = getDolGlobalString('CRON_KEY');
if ($key === '') {
	$key = bin2hex(random_bytes(16));
	dolibarr_set_const($db, 'CRON_KEY', $key, 'chaine', 0, '', 0);
}
$res = $db->query("SELECT login FROM ".MAIN_DB_PREFIX."user WHERE admin = 1 AND statut = 1 ORDER BY entity, rowid LIMIT 1");
$admin = $res ? $db->fetch_object($res) : null;
if (!$admin) {
	http_response_code(500);
	exit("no active administrator\n");
}

$_GET = array('securitykey' => $key, 'userlogin' => $admin->login);
$_POST = array();
$_REQUEST = $_GET;
$_SERVER['REQUEST_METHOD'] = 'GET';
require '/var/www/html/public/cron/cron_run_jobs_by_url.php';
