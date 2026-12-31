# Verification and deployment record

The tested installation is a Windows development host running native processes. The two-gateway demonstration works with real PostgreSQL, two Redis processes, and two HTTP upstreams. A separate read-only HTTPS preview was exercised in Chrome. There is no always-on hosting guarantee. The container and cluster deployments still require runtime testing.

## Checks and outstanding work

| Area | Status | Evidence and follow-up |
| --- | --- | --- |
| Source and baseline | PASS | The initial checkout of abhinav28birajdar/nexusflow had no commits, application, license, tests or workflows. Development started on feature/gateway. The publication branches are master and main. |
| Attribution | PASS | Effective author and committer match the verified repository owner and use the GitHub ID-based noreply address. |
| Cost and CI | BLOCKED | CLI and native service checks used local resources. No paid service, trial or hosted job was started. Remaining hosted runner allowance is unverified. Check that first. The manual workflow has read-only contents permission and no deployment job. |
| Migration and bootstrap | PASS | Two runs of migrate, repeat bootstrap rejection, fresh isolated data directories and a second clean export. 16 tables including migration history. |
| Go and frontend | PASS | go mod verify, go vet, go test, race detector, go build, staticcheck, gofmt, npm ci, TypeScript, Prettier and Vite. Vite warned about lucide-react client directives. The client bundle rendered in Chrome. |
| Routing and balancing | PASS | Unit tests and tests/accept.mjs exercised prefix, host, header, version, query, conflicting and exact routes, round robin, weighted, random, held-request least connections, proxy headers, payloads and streaming. |
| Snapshots | PASS | In-flight edit, stale If-Match rejection, second-replica application, concurrent swap and restoration as a new revision passed. |
| Administrative access | PASS | Registration denial, viewer restrictions in direct requests and Chrome, login, logout, rotating refresh and reuse revocation passed. Invalid, expired and wrong-audience JWTs were rejected by unit tests. |
| Credentials | PASS | Missing credentials returned 401 and wrong scopes returned 403. Rotation and revocation worked on both replicas. Both rejected the revoked test credential after restart. |
| Quotas | PASS | Five successes and one 429 with Retry-After across two replicas in a fixed window, followed by recovery. Token refill and sliding expiry passed. |
| Cache | PASS | Same-host miss then hit with the same upstream counter, cross-host isolation, TTL, language variation, auth and cookie bypass, purge and write invalidation passed. |
| Failure handling | PASS | Individual and dual upstream failures, stopped processes, breaker exclusion, recovery, 503 and delayed 504 passed. Cache shutdown allowed bypass. Quota shutdown denied the protected route with 503. PostgreSQL loss denied key checks immediately, then all traffic after the staleness budget. Readiness recovered. Requests continued during Collector outage. |
| Deeper fault tests | NOT RUN | Add DNS churn, split-brain revision and revocation tests, cancellation during body streaming, graceful shutdown under load, transport replay checks for failed writes and cache pressure tests. |
| Management contract | PASS | OpenAPI 3.1.1 parsed with 40 path templates. frontend/contract.mjs --live checked successful non-parameterized collection responses except events. Authenticated Swagger assets and the specification returned 200. |
| Contract completeness | NOT RUN | Exercise every parameterized operation, mutation, error and SSE response against stricter per-operation schemas. Some responses have only an object schema. |
| Observability | PASS | Prometheus showed both targets up. promtool test rules monitoring/alerts.test.yml checked alert firing and clearing. A sampled trace contained gateway and demo2 in Jaeger through the Collector. Its request ID was found in Loki. |
| Console | PASS | Playwright on Chrome exercised create, edit, disable, enable, key issuance, rotation, revocation, rollback, navigation, reload, mobile layout at 375 px and viewer permissions. A stale mobile drawer after logout failed the added viewer test, then passed after state cleanup. |
| Backup | PASS | pg_dump custom archive restored into a new database with pg_restore --single-transaction. Compared revision, users, keys, audit and request counts including 52,909 request rows. Migration checksums passed after restore. |
| Security tools | PASS | govulncheck, npm audit, Gitleaks directory scan and Trivy HIGH/CRITICAL filesystem dependency scan reported no matching findings. This scope excludes image packages and runtime penetration testing. |
| Compose, Grafana and image | BLOCKED | Both Compose configurations parsed using v5.8.1. Engine startup failed on the missing docker_engine pipe. WSL failed with REGDB_E_CLASSNOTREG. Run default and full startup, inspect Grafana, scan the built image and test rollback on a Docker host. |
| Kubernetes schema | PASS | kubeconform strict mode against 1.34.0 reported eight valid resources in two files with no skips. |
| Linux Arm64 build | PASS | Cross-compiled all five commands with CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o out/ ./cmd/... and confirmed Linux arm64 manifests for the pinned images. |
| Server configuration | PASS | node tests/cloud.mjs compose.exe verified only public ports 80 and 443, isolated networks, production flags, restricted sample targets, runtime secret volumes and restart policies. Caddy 2.11.9 validated the configuration with an example IP and DNS name. |
| Private server path | PASS | On isolated Windows ports, two production-mode gateways ran behind Caddy with test certificates. PostgreSQL accepted the grants twice. Bootstrap, login, route seeding, logout, retention protection and readiness passed. The home page returned 200, /hello returned 401, and management requests returned 404. This test used a local certificate and did not exercise Docker DNS, public certificate issuance or VM restart. |
| Kubernetes runtime and Linux | BLOCKED | No working Docker Engine or reachable Linux server was available. Test kind and a Linux deployment with TLS, private ingress, readiness failure and rollout undo. |
| Public demo | PASS | Chrome returned 200 from both instances through a temporary Quick Tunnel. Private paths returned 404 and a query-bearing sample request returned 400. |
| Persistent hosting | BLOCKED | A reachable authorized host, deployment user, private access and confirmed zero-cost operational environment are still required. |
| Capacity | FAIL | The 500-user throttled stage hit the CPU stop condition. No 1,000-user result. Repeat on isolated hardware with independent generator monitoring. |

## Local load measurements

Windows x64, AMD Ryzen 5 3550H, 8 logical processors, approximately 13.9 GiB physical memory. Go 1.27.5, PostgreSQL 18.7, Redis 8.12.2, k6 2.4.0. The generator and services shared this computer. Two gateways served two HTTP echo instances returning a small JSON identifier and counters. The direct scenario used one instance. Requests were GETs with empty bodies and a 200 ms pause. Each scenario ramped up for four seconds, held ten seconds and ramped down for two seconds. The ramp was the only warm-up. Results include the ramp and come from the local test build before the final preview and telemetry changes.

Cache was disabled except for the 30-second cache scenario. Throttling allowed 50 requests per second globally in fixed windows. Abort criteria were one percent unexpected failures or p95 at least 1,500 ms after five seconds, three consecutive one-second host CPU samples above 95 percent, or under 1,024 MiB free memory. These runs measure host-level pressure. They do not isolate generator CPU, per-process memory or independent saturation.

| Users | Scenario | req/s | p50 ms | p95 ms | p99 ms | Expected 429 | Other errors | Peak CPU | Min free MiB |
| ---: | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 100 | Direct | 401.5 | 0.53 | 2.51 | 12.18 | 0 | 0 | 97% | 3066 |
| 100 | Proxy | 399.5 | 1.11 | 3.95 | 32.53 | 0 | 0 | 93% | 2914 |
| 100 | Cached | 400.2 | 1.39 | 3.24 | 5.71 | 0 | 0 | 70% | 3077 |
| 100 | Limited | 401.5 | 1.16 | 2.80 | 4.55 | 5692 | 0 | 84% | 3245 |
| 500 | Direct | 2006.9 | 0.54 | 3.03 | 15.50 | 0 | 0 | 73% | 3090 |
| 500 | Proxy | 1976.2 | 2.12 | 15.22 | 35.84 | 0 | 0 | 99% | 2779 |
| 500 | Cached | 1886.2 | 9.31 | 41.81 | 80.45 | 0 | 0 | 92% | 2930 |

The interrupted 500-user stage reached 100% host CPU with 2,688 MiB free. The harness restored the previous configuration and readiness returned 200. Keep all load tests on disposable local installations.

## Remaining production risks

The local development database user owns its schema. The cloud overlay separates the runtime role and restricts audit deletion. Use distinct hostnames and management network isolation to prevent browser cookie overlap. Verify Caddy renewal and schedule the private certificate check on the actual server. Approval rules and egress policies must reflect the deployment network. Existing operators can publish routes for their authorized service. Never put secrets in route metadata. Test credential rotation, log retention under pressure, configuration growth and changes during upstream outages. Validate backup recovery points against a documented revocation policy. The development Redis build on Windows is a third-party port. Use maintained Linux server images for production and review dependency and image licenses before redistribution.

See [Go release downloads](https://go.dev/dl/), [Go reverse proxy](https://pkg.go.dev/net/http/httputil), [Redis licensing](https://redis.io/legal/licenses/), [PostgreSQL backup](https://www.postgresql.org/docs/current/backup.html), [HTTP caching](https://www.rfc-editor.org/rfc/rfc9111.html), [JWT best practices](https://www.rfc-editor.org/rfc/rfc8725.html), [GitHub Actions billing](https://docs.github.com/en/billing/concepts/product-billing/github-actions) and [Cloudflare Quick Tunnels](https://developers.cloudflare.com/tunnel/get-started/quick-tunnels/).
