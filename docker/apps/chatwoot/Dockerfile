# Image Chatwoot de Bisorun (ADR 0023) : dérivée de l'image officielle
# (édition communautaire, MIT), utilisateur chatwoot (1000), jamais root ;
# port 3000. Rails et Sidekiq tournent dans le même conteneur : ils
# partagent le disque des pièces jointes (/app/storage, un seul pod peut le
# monter). Base PostgreSQL gérée (CloudNativePG, extensions créées par la
# plateforme) et Valkey fournis par la plateforme.
# Construite par la CI, étiquette figée.
ARG CHATWOOT_TAG=v4.20.3-ce
FROM chatwoot/chatwoot:${CHATWOOT_TAG} AS official

USER root

# Correctifs d'Alpine publiés après l'image officielle ; utilisateur dédié.
# Rails n'écrit que dans tmp/ et log/ ; les pièces jointes vont sur le disque.
RUN set -eux; \
    apk upgrade --no-cache; \
    addgroup -S -g 1000 chatwoot; \
    adduser -S -D -H -u 1000 -G chatwoot -h /app -s /sbin/nologin chatwoot; \
    mkdir -p /app/storage /app/tmp/pids /app/tmp/cache /app/log; \
    chown -R chatwoot:chatwoot /app/tmp /app/log /app/storage

# Gems corrigées après la version de Chatwoot (Trivy) : rack (analyse
# multipart), oauth2 (fuite d'identifiants sur redirection), image_processing
# (exécution de code par nom d'opération ; 2.x, mêmes appels pour libvips),
# websocket-driver (Action Cable, 0.9.2 et plus).
# Clé de test (specs de web-push) retirée : jamais chargée, prise pour un
# secret.
RUN set -eux; \
    cd /app; \
    bundle config set --local frozen false; \
    bundle update --conservative rack oauth2 image_processing websocket-driver; \
    bundle config unset --local frozen; \
    bundle clean --force; \
    grep -qE '^    rack \(3\.2\.(9|[1-9][0-9])' Gemfile.lock; \
    grep -qE '^    image_processing \(2\.' Gemfile.lock; \
    grep -qE '^    websocket-driver \(0\.(9\.([2-9]|[1-9][0-9])|[1-9][0-9]*\.)' Gemfile.lock; \
    rm -rf /gems/ruby/*/gems/web-push-*/spec /gems/ruby/*/cache /root/.bundle /root/.cache

# Page de mise en service fermée sans le jeton de la console (middleware Rack).
COPY --chmod=0644 bisorun_setup.rb /app/config/initializers/zz_bisorun_setup.rb
COPY --chmod=0755 bisorun-entrypoint.sh /usr/local/bin/bisorun-entrypoint.sh

# Image aplatie : sans elle, les fichiers retirés ci-dessus (anciennes gems,
# clé de test) restent dans les couches de l'image officielle.
FROM scratch
COPY --from=official / /
ENV PATH=/usr/local/bundle/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin \
    LANG=C.UTF-8 \
    GEM_HOME=/usr/local/bundle \
    BUNDLE_SILENCE_ROOT_WARNING=1 \
    BUNDLE_APP_CONFIG=/usr/local/bundle \
    BUNDLE_WITHOUT=development:test \
    BUNDLE_FORCE_RUBY_PLATFORM=1 \
    BUNDLE_PATH=/gems \
    EXECJS_RUNTIME=Disabled \
    RAILS_SERVE_STATIC_FILES=true \
    VIPS_BLOCK_UNTRUSTED=1 \
    CW_EDITION=ce
ENV RAILS_ENV=production \
    NODE_ENV=production \
    RAILS_LOG_TO_STDOUT=true \
    INSTALLATION_ENV=docker \
    ACTIVE_STORAGE_SERVICE=local \
    ENABLE_ACCOUNT_SIGNUP=false \
    WEB_CONCURRENCY=0 \
    RAILS_MAX_THREADS=5 \
    SIDEKIQ_CONCURRENCY=5 \
    DEFAULT_LOCALE=fr

USER chatwoot
WORKDIR /app
EXPOSE 3000
ENTRYPOINT ["bisorun-entrypoint.sh"]
LABEL org.opencontainers.image.title="bisorun-chatwoot" \
      org.opencontainers.image.description="Chatwoot pour Bisorun : non root, base PostgreSQL gérée, mise en service protégée"
