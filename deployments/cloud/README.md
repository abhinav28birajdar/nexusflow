# Persistent single-server installation

This profile runs two Go gateways, the React console, two read-only upstreams, PostgreSQL, separate Redis instances for quotas and cache, Caddy, Prometheus, Grafana, Jaeger, the OpenTelemetry Collector and Loki. Docker restarts long-running services after a reboot. A single VM still has a single point of failure.

## Check capacity and access

On an existing [Oracle Always Free tenancy](https://docs.oracle.com/en-us/iaas/Content/FreeTier/freetier_topic-Always_Free_Resources.htm), check the home region, shape availability, existing compute and volume use and remaining network allowances. Only use resources confirmed free by the console. An eligible Ampere A1 VM with 2 OCPUs, 12 GB RAM and a 50 GB boot disk is a candidate when the full allowance is available. Oracle can reclaim idle instances. Keep independent encrypted backups. There is no uptime or lifetime guarantee.

Use a dedicated Linux host with an SSH key and an externally reachable IPv4 address or DNS record. Permit TCP 80 and 443 for public certificate validation and HTTPS. Restrict SSH to trusted management addresses. Block other inbound ports at the cloud firewall. Docker can bypass host firewall rules. Avoid overlapping 172.30.84.0/24. Use [current Docker Engine](https://docs.docker.com/engine/install/ubuntu/) 28 or newer with the Compose plugin 2.24.4 or newer, OpenSSL, Git and Python 3. Enable Docker at boot. Keep the checkout root-owned with no untrusted writers.

## Install

Place the reviewed Git revision in /opt/nexusflow. Replace the documentation address below with the VM's actual public IPv4 address or a DNS name pointing to it. A bare IP uses the [short-lived certificate profile](https://caddyserver.com/docs/caddyfile/directives/tls) with automatic renewal. No tunnel or laptop process is involved.

```sh
cd /opt/nexusflow
sudo env NF_DOMAIN=192.0.2.9 sh deployments/cloud/stack.sh install
sudo sh deployments/cloud/stack.sh ps
sudo sh deployments/cloud/stack.sh logs --tail 30 edge
```

The installer stores the selected address under .local/cloud. It generates the internal certificate, builds images, runs migrations and grants a separate application role limited privileges. Row security restricts deletion of audit entries to records older than 365 days. It creates an administrator only if the users table is empty and submits a configuration only on the pristine first revision. Repeating the install preserves existing routes and users. The edge receives the internal public certificate. The private key is available only to the gateways and server operator.

Install a root-owned daily cron entry for the internal certificate. Renewal recreates the gateway and edge containers once in the 30 days before expiry. Expect a short interruption and monitor the job. Caddy renews its own public certificate.

```cron
17 4 * * * root /bin/sh /opt/nexusflow/deployments/cloud/stack.sh renew
```

## Verify

From outside the VM, check the public home page, /demo, /hello and /api/v1/config with a certificate-verifying HTTPS client. Expect 200, 200, 401 and 404 respectively on a fresh deployment. Two /demo calls should show different instance IDs. The sixth call in the same shared 30-second window should return 429. A read-scoped key is required for /hello. Use only a trusted client and never put the key into a URL.

Use a private SSH forward from the workstation. Adjust the username and IP for the server.

```sh
ssh -N -L 127.0.0.1:8181:127.0.0.1:8181 -L 127.0.0.1:19090:127.0.0.1:9090 -L 127.0.0.1:13000:127.0.0.1:3000 -L 127.0.0.1:16687:127.0.0.1:16686 ubuntu@192.0.2.9
```

Open [the console on localhost](http://localhost:8181/) in Chrome. Use the exact hostname localhost. The browser connects over loopback and SSH encrypts the tunnel. Caddy authenticates the gateway's TLS certificate. The initial username is admin. Retrieve .local/cloud/admin.pass privately as the server operator and rotate it in Access control. Remove the initial password file after rotation. Never copy local development passwords to the VM. Check [Prometheus](http://localhost:19090/targets), [Grafana](http://localhost:13000/) and [Jaeger](http://localhost:16687/). Grafana uses its own secret in the gsecret volume.

The example upstreams expose no control ports. Only the two sample destinations are approved. Review the deployment-owned upstream rules before introducing other destinations. Check gateway readiness and persistent state again after reboot.

## Maintenance

Run the following from the installation directory. Store the backup in a protected, encrypted location. The dump contains credential verifiers and session data.

```sh
umask 077
sudo sh deployments/cloud/stack.sh exec -T postgres pg_dump -U nexus -Fc nexus > "$HOME/nexus-$(date +%Y%m%d-%H%M%S).dump"
sudo sh deployments/cloud/stack.sh exec -T gateway /gateway check
sudo sh deployments/cloud/stack.sh exec -T replica /gateway check
```

Before upgrades, record the current commit and image identifiers, back up state and verify a disposable restore using the [operations guide](../../docs/operations.md). Use the cloud wrapper in place of docker compose. Retain the quota and secret volumes and .local/cloud separately. Preserve the project name and installation directory. Run install from the reviewed new revision. For a compatible rollback restore the previous reviewed revision, rerun install and check both replicas. Reconcile revocations before switching to any restored database. The console's revision rollback is independent of application upgrades.

To stop without erasing state, run `sudo sh deployments/cloud/stack.sh stop`. Disable the renewal job during planned extended downtime. Use install to start again. Never remove named volumes as part of an upgrade.
