<?php
// Garde, dans chaque vendor/composer/installed.json, les seuls paquets
// présents sur le disque (voir le Dockerfile).
foreach (array_slice($argv, 1) as $f) {
	$j = json_decode(file_get_contents($f), true);
	$list = isset($j['packages']) ? $j['packages'] : $j;
	$kept = array_values(array_filter($list, function ($p) use ($f) {
		return isset($p['install-path']) && is_dir(dirname($f).'/'.$p['install-path']);
	}));
	if (isset($j['packages'])) {
		$j['packages'] = $kept;
	} else {
		$j = $kept;
	}
	file_put_contents($f, json_encode($j, JSON_PRETTY_PRINT | JSON_UNESCAPED_SLASHES)."\n");
	printf("%s : %d paquets sur %d\n", $f, count($kept), count($list));
}
