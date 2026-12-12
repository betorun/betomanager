# Uptime Kuma pour Bisorun (ADR 0023) : surveillance des sites et API, pages
# de statut, alertes. Image officielle « slim-rootless » (sans MariaDB
# embarquée ni navigateur), utilisateur 1000, port 8080, base MariaDB
# d'application imposée par l'environnement (pas d'écran de choix de base).
# La porte bisorun-gate.js (node -r) ferme tout tant que l'administrateur
# n'est pas créé, sauf au lien de la console (jeton BISORUN_SETUP_TOKEN).
ARG UPTIME_KUMA_TAG=2.5.13
FROM louislam/uptime-kuma:${UPTIME_KUMA_TAG}-slim-rootless AS fixed

USER root
WORKDIR /app
# Correctifs Debian publiés depuis l'image officielle.
RUN apt-get update \
    && apt-get -y upgrade \
    && apt-get clean \
    && rm -rf /var/lib/apt/lists/*
# Dépendances corrigées (failles HIGH/CRITICAL de l'image officielle 2.5.13).
# tar ne sert qu'à l'installation de sqlite3 (jamais à l'exécution) ;
# @azure/msal-node : supervision Azure SQL uniquement ; mongodb 7 (sonde
# MongoDB : connect, db().command, close, inchangés depuis 4.x). À retirer quand
# l'image officielle les embarque.
# (Script Node plutôt que « npm pkg set » : il lirait le point de
# « engine.io » comme un sous-champ.)
RUN node -e ' \
      const fs = require("fs"); const p = JSON.parse(fs.readFileSync("package.json")); \
      Object.assign(p.dependencies, { axios: "0.34.0", jsonata: "2.2.1", mysql2: "3.22.0", \
        nodemailer: "10.0.6", protobufjs: "7.6.1", tar: "8.0.2", ws: "8.23.0", "@grpc/grpc-js": "1.14.5", \
        mongodb: "7.8.0" }); \
      p.overrides = Object.assign(p.overrides || {}, { ws: "$ws", tar: "$tar", protobufjs: "$protobufjs", \
        axios: "$axios", "cross-spawn": "7.1.1", "engine.io": "6.6.13", "glob@^10": "10.5.0", \
        lodash: "4.18.1", "minimatch@^9": "9.0.7", "@azure/msal-node": "7.1.0" }); \
      fs.writeFileSync("package.json", JSON.stringify(p, null, 4) + "\n");' \
    && npm install --omit=dev --ignore-scripts --no-audit --no-fund \
    && npm ls --omit=dev ws tar mysql2 nodemailer engine.io mongodb >/dev/null
# Rien d'inutile à l'exécution : npm, yarn, corepack (et leurs dépendances),
# sonde Go de l'image officielle (remplacée par /_bisorun/health).
RUN rm -rf /usr/local/lib/node_modules /usr/local/bin/npm /usr/local/bin/npx \
        /usr/local/bin/corepack /usr/local/bin/yarn /usr/local/bin/yarnpkg /opt/yarn-* \
        /app/extra/healthcheck /app/extra/healthcheck.go /root/.npm /root/.cache /tmp/*
# Dossier créé d'abord : --chmod s'appliquerait aussi au dossier.
RUN install -d -m 0755 /bisorun
COPY --chown=root:root --chmod=0644 bisorun-gate.js /bisorun/gate.js
# Disque du client (configuration, logos des pages de statut) : monté par le
# cluster, aucun VOLUME déclaré.
RUN mkdir -p /app/data && chown 1000:1000 /app/data

# Image aplatie : les fichiers remplacés ne restent pas dans une couche.
FROM scratch
COPY --from=fixed / /
USER 1000:1000
WORKDIR /app
ENV PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin \
    NODE_ENV=production \
    UPTIME_KUMA_IS_CONTAINER=1 \
    UPTIME_KUMA_PORT=8080 \
    DATA_DIR=/app/data/ \
    UPTIME_KUMA_DB_TYPE=mariadb \
    UPTIME_KUMA_DB_PORT=3306
EXPOSE 8080
ENTRYPOINT ["/usr/bin/dumb-init", "--"]
CMD ["node", "-r", "/bisorun/gate.js", "server/server.js"]
