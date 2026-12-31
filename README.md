# NexusFlow

A Go API gateway with a private React console. Route traffic to multiple instances, issue scoped credentials, enforce Redis quotas, inspect request samples and roll back routing changes.

For a Linux server, see the [persistent installation guide](deployments/cloud/README.md). The server profile includes public HTTPS, private administration over SSH, separate database privileges and a restart policy. See [verification results](docs/verification.md) for current test coverage and deployment limits.

## Windows demo on the prepared computer

The foreground launcher uses Go 1.27.5, Node 26, Chrome and portable dependencies outside Git. From PowerShell in the repository root, run the following when the demo is stopped.

```powershell
npm.cmd --prefix frontend ci --ignore-scripts --no-audit
npm.cmd --prefix frontend run build
go build -o ./bin/ ./cmd/...
node scripts/windows.mjs --observe
```

Open the [local demo](http://127.0.0.1:18085) and press **Send request**. The sample returns only a server identifier and its counter. The sixth request in a shared 30-second window receives 429. The [private console](http://127.0.0.1:18081) uses the username `admin`. The launcher generates the initial password once in `%LOCALAPPDATA%\NexusFlow-preview\admin.pass`. Read that file privately. Keep it out of screenshots and source control. This is a local development credential.

The launcher configures two instances, the public sample and the protected route `/hello`. In a second PowerShell window, run the first-request script to log in, create a temporary read-scoped key, exercise both instances, revoke it and sign out. It uses the initial credential file.

```powershell
.\scripts\first-request.ps1
curl.exe http://127.0.0.1:18082/ready
```

Use the [Prometheus targets](http://127.0.0.1:19090/targets), [Jaeger](http://127.0.0.1:16686) and [private Swagger UI](http://127.0.0.1:18081/api/v1/docs/). The console's Settings page lists previous revisions. Select **Roll back** and confirm to publish a previous configuration. Revoke exposed credentials separately.

Stop an existing demo, run the standalone acceptance checks against isolated data, then restart with an optional public preview.

```powershell
node scripts/windows.mjs --stop
# Wait for the running instance to exit and release its ports.
node scripts/windows.mjs --test --observe
node scripts/windows.mjs --observe --share
```

Use `--share` only for a demonstration. It starts a [Cloudflare Quick Tunnel](https://developers.cloudflare.com/tunnel/get-started/quick-tunnels/) for the dedicated preview server on 18085. Everyone with the URL can access the sample. It cannot forward arbitrary paths or credentials. The temporary hostname is printed and stored in `%LOCALAPPDATA%\NexusFlow-preview\public-url.txt`. Keep the computer online and awake. Restarting the tunnel changes the URL. No startup task is installed. Never send private data to the preview or run load tests against it.

The Windows launcher expects `NF_TOOLS` or `%LOCALAPPDATA%\Nexusflow-lab` to contain PostgreSQL 18.7 in `pgsql/bin`, the third-party MSYS2 Redis 8.12.2 Windows build in `redis`, and Prometheus 3.17.0 in `bin`. Optional binaries in `bin` are jaeger.exe 2.23.0, otelcol-contrib.exe 0.151.0, loki-windows-amd64.exe 3.7.11 and cloudflared.exe 2026.12.2. Test data uses a separate NexusFlow-checks directory. These executables are not distributed in Git.

## Linux or WSL2 with Docker Engine and Compose

The following configurations passed Compose validation. Runtime startup on Docker remains unverified. The default stack starts PostgreSQL, quota Redis, cache Redis, migrations, a gateway, Prometheus and Grafana. Use the demo profile when following the route setup below.

```sh
docker compose --profile demo up --build -d --wait
docker compose exec gateway /gateway bootstrap admin
```

The bootstrap command prompts for a new password. It refuses to replace an existing administrator. For two gateways, demo services, Jaeger, the Collector and Loki use the full stack command instead of the first line.

```sh
docker compose -f compose.yaml -f compose.full.yaml --profile full up --build -d --wait
```

1. Sign in at [the console](http://127.0.0.1:8081). Under **Services** create `echo` with round_robin and health path `/health`.
2. Choose **Instances** and add `one` at `http://demo1:9000` and `two` at `http://demo2:9000`.
3. Under **Routes**, add `hello` pointing to service `echo`. Set path `/hello`, method GET and scope `read`. Leave public access off.
4. Under **API keys**, create a key with scope `read`. Save it immediately. On Bash, use a hidden prompt and run the request twice.

```bash
read -rs -p 'NexusFlow key: ' NEXUS_KEY
for i in 1 2; do
  curl -fsS -H "X-Api-Key: $NEXUS_KEY" http://127.0.0.1:8080/hello
done
unset NEXUS_KEY
```

5. Under **Rate limits**, set identifier `five`, route `hello`, scope `key`, kind `fixed`, count 5 and window 30 seconds. Test six calls within the same window on loopback. Revoke the key and verify 401. Use a separate public GET route to exercise caching.
6. Inspect [Prometheus](http://127.0.0.1:9090), [Grafana](http://127.0.0.1:3000) and [the authenticated API reference](http://127.0.0.1:8081/api/v1/docs/). See [operations](docs/operations.md) for credentials, troubleshooting and restore procedures.

Stop without deleting persistent storage.

```sh
docker compose --profile full down
```

## Architecture

```mermaid
flowchart LR
    client[API client] --> data[Data listener]
    operator[Private browser] --> admin[Admin listener]
    admin --> pg[(PostgreSQL)]
    pg -->|Revision| snapshot[Routing snapshot]
    data --> snapshot
    data --> quota[(Quota Redis)]
    data --> cache[(Response Redis)]
    data --> upstream[HTTP instances]
    metrics[Prometheus] --> internal[Management listener]
    grafana[Grafana] --> metrics
    data --> logs[Loki]
    data --> collector[OTel Collector] --> jaeger[Jaeger]
```

```mermaid
flowchart LR
    limits[Transport limits] --> match[Match route] --> auth[Verify credentials and scope] --> charge[Charge policies] --> transform[Transform] --> lookup{Cache hit}
    lookup -->|Yes| finish[Record request]
    lookup -->|No| choose[Healthy instance] --> proxy[Reverse proxy] --> response[Response and optional fill] --> finish
```

| Location | Responsibility |
| --- | --- |
| cmd/gateway, internal/gateway | Three HTTP listeners, private CLI, policy enforcement and telemetry |
| cmd/migrate, migrations | Transactional SQL installation with advisory lock and checksums |
| cmd/demo, cmd/preview | Two controllable test processes and the restricted Windows preview |
| frontend, api/openapi.yaml | Local UI assets, browser tests and OpenAPI 3.1.1 |
| monitoring, deployments/kubernetes | Scrape configuration, dashboards, alerts, log and trace pipelines, cluster manifests |
| scripts, tests | Startup, isolated acceptance, smoke and load tests |

## Verification

Run `make verify` with Go, a 64-bit C compiler, Node, npm dependencies, Docker Compose, staticcheck, govulncheck, kubeconform, Gitleaks and Trivy. Use `mingw32-make.exe COMPOSE=compose.exe verify` with the standalone Compose binary on Windows. The Makefile lists direct equivalents. To run the Linux acceptance stack install Playwright Chromium under frontend and run `make acceptance` from the root with the local ports free. The workflow is manual and read-only.

```sh
go mod verify
go vet ./...
go test ./...
go test -race ./...
go build ./...
go test ./internal/gateway -bench . -benchmem
govulncheck ./...
npm --prefix frontend run lint
npm --prefix frontend run contract
docker compose config --quiet
```

Run `node scripts/load.mjs` only on an isolated two-replica lab with k6, the disposable admin password supplied through LAB_PASS, NF_DISPOSABLE=yes and K6_NO_USAGE_REPORT=true. Set NF_LAB=1 for native ports. It changes the test configuration temporarily and restores the previous revision. See [verification results and limits](docs/verification.md) and the [operations guide](docs/operations.md) before deploying.
