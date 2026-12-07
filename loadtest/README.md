# KubeManager — load testing (k6)

> Baseline perf + régression detection. Cible : **P95 < 500 ms globalement**, 1% errors max.

## Pré-requis

- `make dev-up` — stack complète up (Postgres, Redis, Keycloak, Temporal, Centrifugo, kubemanager).
- [`k6`](https://k6.io/docs/get-started/installation/) installé.
- Au moins un cluster K3s enrollé si tu veux exercer `create_workload` en e2e (sinon le workflow reste PENDING — le test reste valide pour mesurer la latence d'acceptation).

## Lancer

```sh
bash scripts/loadtest.sh                          
SCENARIO=read_workloads bash scripts/loadtest.sh  
```

Le script bootstrap automatiquement un projet + un workload de seed, puis exporte `PROJECT_ID` / `WORKLOAD_ID` à k6.

## Scenarios

| Nom | Executor | Charge cible | SLO P95 |
|-----|----------|--------------|---------|
| `read_workloads` | ramping-arrival-rate | 10 → 200 req/s | < 150 ms |
| `realtime_token` | constant-arrival-rate | 100 req/s (1 min) | < 200 ms |
| `create_workload` | ramping-vus | 2 → 10 VUs (2 min) | < 800 ms (ack) |

Thresholds définis dans `scenarios.js` → `options.thresholds`. Tout dépassement fait échouer le run.

## Baseline attendue (laptop dev, 1 replica)

Mesures à reproduire (et à figer dans un `baseline.json`) :

| Métrique | Cible |
|----------|-------|
| P50 `/realtime/token` | < 30 ms |
| P95 `/realtime/token` | < 120 ms |
| P50 `GET /workloads/:id` | < 15 ms |
| P95 `GET /workloads/:id` | < 80 ms |
| P95 `POST /workloads` (ack submit) | < 400 ms |
| Error rate | < 0.5% |

En prod (HPA 2-6 replicas, HA Redis/Postgres) on attend x3 sur le RPS max.

## Profil de run CI (à câbler)

Job GitHub Actions hebdomadaire :

1. Démarre la stack via docker-compose.
2. Lance `scripts/loadtest.sh` avec `SCENARIO=read_workloads`.
3. Archive le JSON output.
4. Script à écrire : compare le P95 vs baseline, flag si > +20 %.

## Interpréter les résultats

- `http_req_duration.p(95)` global > 500 ms → regarder **par scenario** quel endpoint tire.
- `non_ok_responses` > 1% → logs backend, vérifier DB pool / rate limit Redis.
- `iteration_duration` qui explose sur `create_workload` → Temporal saturé (check task queue lag).

## TODO

- [ ] Baseline.json versionné.
- [ ] Dashboard Grafana (k6 → Prometheus) pour historique.
- [ ] Scenario `watcher_onpodevent` (simuler le trafic entrant watcher).
