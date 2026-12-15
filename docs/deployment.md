# Deployment

## Container

The image is distroless and runs as a non-root user. `compose.yaml` sets a read-only root filesystem, drops all capabilities, allows writes only to the `/data` volume and publishes both ports on `127.0.0.1` only. Inside the container the service binds `0.0.0.0`, as [`examples/comporta-container.yaml`](../examples/comporta-container.yaml) shows.

```sh
export ANTHROPIC_API_KEY=your-key   # or put it in a .env file next to compose.yaml
docker compose build
docker compose run --rm comporta keys create my-app --config /etc/comporta/comporta.yaml
docker compose up -d
curl http://127.0.0.1:8081/healthz
```

App keys, `hmac.key` and SQLite DB/WAL/SHM live in the volume and survive recreating the container. Stop the service before copying a backup, or use a consistent SQLite backup that includes WAL, and keep the matching identity key. Allow time for the accounting flush before stopping the container. `COMPORTA_CONFIG` selects another configuration file, which is mounted read-only. The image has no shell or curl, so check it from the host. Reaching the service from another machine means publishing the proxy port elsewhere and adding its name to `allowed_hosts`; never publish the admin port that way.

## Multiple replicas

With SQLite, limits live in the memory of one process, so two replicas would each grant the full budget and a 10 USD daily budget would become 20. For that reason a replica count above 1 with SQLite aborts at start with `SQLite storage does not support multiple replicas; configure redis and postgres`.

With `deployment.mode: distributed`, replicas share budgets, rate limits, concurrency, pauses, user deletions, loop guard counts, app keys and the admin credential through Postgres (durable journal, ledger and history) and a standalone Redis (the projection admissions decide on). The response cache stays local to each replica. Nothing is sent upstream before an admission is durable in Postgres, so the overshoot guarantee of a single instance holds across replicas under `fail_closed`. Redis unavailable refuses with 503 under `fail_closed`; under `fail_open` the cluster runs degraded and may exceed budgets until Redis is back and the spend is reconciled. Postgres unavailable refuses new requests at once, while completions already admitted wait in memory.

```sh
comporta storage migrate --config comporta.yaml
comporta admin reset-token --config comporta.yaml
comporta keys create my-app --config comporta.yaml
comporta serve --config comporta.yaml   # on every replica
helm install comporta ./deploy/helm -f examples/kubernetes/values.yaml
```

[`examples/distributed.yaml`](../examples/distributed.yaml) is a complete configuration and [`deploy/helm`](../deploy/helm) the official chart: two or more replicas, non-root, read-only root filesystem, no capabilities, secrets mounted as files, network policies and readiness on `/readyz`. There is no automatic migration of an existing SQLite installation: a distributed cluster starts with empty budgets. See [docs/multi-instance.md](multi-instance.md) for requirements, failures, recovery, rollouts and cutover.
