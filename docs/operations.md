# Operations

## Private local console

Use an SSH local forward on a server. For example, `ssh -N -L 8081:127.0.0.1:8081 -L 9090:127.0.0.1:9090 -L 3000:127.0.0.1:3000 user@host`. Restrict host access and keep Grafana, Prometheus, Loki, Jaeger and the administration API off public networks. The local Grafana administrator password is stored in the gsecret volume. Retrieve it in a private terminal with `docker compose exec grafana cat /run/grafana/pass`. Avoid screen sharing and shell transcripts.

## Local configuration

| Value | Meaning |
| --- | --- |
| NF_ENV | development for local HTTP, production requires TLS, Redis password, upstream rules and disables the loopback exception |
| NF_DATA / NF_ADMIN / NF_MGMT | Default 127.0.0.1 with ports 8080, 8081 and 8082. Docker publishes them on host loopback. Management relies on private network isolation. |
| DATABASE_URL / REDIS_PASSWORD | Supply each value or a readable path via the same name with _FILE. File takes precedence. Pool maximum 24 PostgreSQL connections per replica. |
| REDIS_ADDR / CACHE_ADDR | Distinct mandatory host and port pairs. Use non-evicting, persistent quota storage and a separate evictable cache. Isolate Redis on a private network. |
| TLS_CERT / TLS_KEY | Certificate chain and private key for data and admin HTTPS. Mount read-only. Restart after rotation. |
| UPSTREAM_RULES | Comma-separated exact origin and CIDR pairs such as `https://orders:8443=10.96.0.0/12`. Grant narrowly. No user info, paths or dynamic destinations. All DNS answers must be approved. |
| NF_LAB | Only the isolated native launcher sets 1 for demo ports 19001 and 19002 on 127.0.0.1. Leave unset on servers. |
| JWT_KEYS | Comma-separated pairs of key ID and base64 Ed25519 public key separated by a colon. Empty disables bearer authorization. |
| JWT_ISSUER / JWT_AUDIENCE | Defaults nexusflow and gateway. Require subject, scope, nbf and exp with a validity period no longer than 15 minutes. No private signing key is required by the gateway. |
| NF_CORS | Optional single allowed origin on the traffic listener. No credentialed wildcard. Clients use the socket peer address. No forwarding proxies are trusted. |
| NF_PROMETHEUS | Base address for fixed, server-side PromQL queries. No client-supplied query expressions. |
| NF_LOKI / OTEL_EXPORTER_OTLP_ENDPOINT | Optional private Loki base URL and Collector OTLP HTTP endpoint. Both send asynchronously. |

Transport defaults are in internal/gateway/server.go, proxy.go and upstream.go. Headers are limited to 32 KiB, data requests to 8 MiB, management JSON to 1 MiB and transformed JSON objects to 64 KiB. Header read, body read and idle budgets are 5, 20 and 60 seconds. Upstream connect, TLS handshake and response headers have budgets of 2, 3 and 10 seconds. The default total is 15 seconds. Route timeout_ms can extend this to 120 seconds, including streams. Upgrades are unsupported. All retries share the deadline.

## Publishing and request processing

Use JSON and the header `X-Nexusflow: 1` on authenticated mutations. Login and refresh rotate HTTP-only same-site cookies. Production adds Secure. Access lasts 10 minutes and refresh lasts eight hours per issuance. Replaying a refresh token removes its session family. Use an admin to add accounts. Operator scope is a service identifier. Users are deactivated on deletion. The last active administrator cannot be removed.

Configuration changes require the quoted ETag from a current GET as If-Match. On 412 reload and reconcile the edit. A mutation, normalized resources, a full configuration revision and the audit event commit together. LISTEN/NOTIFY accelerates a one-second reconciliation loop. A failed refresh retains the last snapshot for at most 15 seconds. API keys are checked against PostgreSQL on every protected request. Configuration rollback creates a new revision and leaves credentials alone.

The highest priority wins, then explicit host, longest path, exact match, number of header/version conditions and identifier in lexical order. Conflicting equal-specificity matches are rejected. Prefixes respect segment boundaries. A trailing slash matters for exact paths. Encoded separators, ambiguous escaping, dot segments, duplicate separators and malformed queries are refused. Query pairs are preserved unless a transform explicitly changes them. Custom headers must be canonical X- names outside the protected namespaces. Treat configuration as non-secret. Do not put credentials into header or query transforms.

Use round_robin, weighted, least or random. Instance weight defaults to 1 and caps at 100. Enable dns for address membership refresh approximately every 10 seconds. Active probes run about every two seconds with jitter. Failures include connection errors, deadlines and 502/503/504. Client cancellations are excluded. Defaults are three failures, five seconds open and two successful recovery probes. Open and half-open instances receive no application traffic. Up to two retries are allowed on bodyless GET or HEAD before response commitment.

Fixed windows align to Unix time. Sliding windows count the most recent window seconds. Token policies add count/window tokens per second up to burst or count. Redis supplies the clock. Policies charge in configured order. Earlier charges survive a later rejection. Missing required identity is forbidden. Limits run before cache lookup, including hits. Redis quota failure returns 503 for affected requests. Opt-in caching requires public GET and explicit upstream public freshness. The object limit is 256 KiB. Only Accept, Accept-Encoding and Accept-Language variations are supported. Configuration revisions and service generations isolate fills. Purge affects related routes. Writes rotate the generation before and after forwarding. A failed post-write invalidation is counted and requires an operator purge.

## Incident response

1. Compare /health and /ready on the private management listener. A failing database, stale revision or unavailable required limiter removes readiness. Review desired versus applied revisions in Health and compare both replicas.
2. Check Grafana's NexusFlow dashboard and Prometheus alerts. HTTP counts are client requests. Attempts and retries count separately. Success is 2xx/3xx and failures are 4xx/5xx. Histogram units are seconds. Aggregate bucket rates across replicas before computing p50, p95 or p99. Percentage hits divide hits by hits plus misses. Bypasses are excluded. Prometheus increases over the selected interval are estimates and can be fractional.
3. Look up the X-Request-Id in Request logs, filter Loki by `{app="nexusflow"}` and the request ID, then open its trace in Jaeger if sampled. The log queue holds 1,024 records. One quarter of successes and all errors are eligible. Retention sweeps run roughly every minute with a target of seven days or 100,000 rows. Audit retention is 365 days. Tracing samples 10% of roots with a 512-span queue. Jaeger is memory-only. Unavailable telemetry can lose events.
4. For 429 check the policy and Retry-After. For 502 check origin connectivity and certificates. For 503 check eligible instances and dependencies. For 504 compare upstream response time to the deadline. Restart only the failed component. If the response cache is unavailable, observe bypass metrics. Restore quota storage before resuming protected traffic. Never flush critical counters to fix a cache issue.
5. On suspected key exposure revoke immediately under API keys. Rotation invalidates the old key in the issuing transaction. Record the replacement once in the client's secret store. Check both replicas reject the old key. For JWT rotation deploy old and new public keys together, switch the external issuer and remove the old key after the maximum lifetime. On compromise remove trust immediately and reload every replica.

## Backup and restore

On Linux in the deployment directory, keep backups private and outside source control. Use an encrypted backup location owned by the operator. A dump contains password hashes and session verifiers.

```sh
umask 077
docker compose exec -T postgres pg_dump -U nexus -Fc nexus > "$HOME/nexusflow.dump"
docker compose exec -T postgres createdb -U nexus nexus_restore_check
docker compose exec -T postgres pg_restore -U nexus -d nexus_restore_check --single-transaction < "$HOME/nexusflow.dump"
docker compose exec -T postgres psql -U nexus -d nexus_restore_check -c 'select revision from gateway_settings'
```

Use a new database name for each rehearsal. Compare user, key, policy and audit counts, check migration checksums and verify the latest revision. Protect persistent quota storage and secret volumes separately. Before restoring an older snapshot reconcile revocations and invalidate stale sessions. Keep traffic closed until regression tests pass. Do not overwrite an existing database.

## Existing Linux server

Use a dedicated unprivileged operator, Docker Engine with Compose v2 or later and a private administrative connection. Check disk, memory, port availability and the demo subnet before starting. The bundled Compose configuration is a development deployment. For a public host build the non-root gateway image, keep the state and management networks private, disable lab mode and test profiles, provide production TLS and approved origins, and isolate Postgres roles. Give the migration identity schema ownership. Give the runtime identity only required DML, use a separate retention task for protected audit data and move critical data off ephemeral disks.

Run the migration once before starting new replicas. Verify certificates, firewall and DNS. Expose only HTTPS for data traffic, restrict SSH to the management network, block direct database, cache, administration, metrics and test ports and verify network isolation from outside. When using a reverse proxy verify its upstream TLS and budget. The gateway intentionally ignores untrusted forwarded IP headers, so peer quotas apply to the proxy. Never forward public requests to 8081 or 8082. Before upgrading save a backup, the previous image digest and configuration revision. Check schema compatibility in a disposable restore. If readiness fails, keep the old deployment serving, inspect startup logs, then roll back to the saved image for a compatible schema. For incompatible changes restore into a new database and reconcile writes before switching traffic.

## Kubernetes dry run

Use `kubeconform -strict -summary -kubernetes-version 1.34.0 deployments/kubernetes`. This is schema validation. No current cluster is selected. A rehearsal requires kind, Docker, a separate kubeconfig, a policy-enforcing CNI, metrics-server for HPA, a TLS-capable ingress controller for the optional example, and existing PostgreSQL plus two isolated Redis services with persistent storage for state. Replace the example hostname, image, approved service CIDR and namespace selectors. Supply nexusflow-secrets with MIGRATION_URL, DATABASE_URL and REDIS_PASSWORD plus nexusflow-tls and the ingress CA secret through the operator's secret store. Label approved dependency pods. Run the Job to completion before applying the Deployment. Check rollout and readiness, test traffic via a private port forward, deliberately fail readiness in the disposable cluster and use rollout undo. Never run these steps against an implicit kubeconfig.
