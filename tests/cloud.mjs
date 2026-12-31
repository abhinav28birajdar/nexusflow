// Validate the rendered configuration. No Docker daemon or live cloud account is used.
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";

const [command, ...prefix] = process.argv.slice(2);
const files = ["compose.yaml", "compose.full.yaml", "compose.cloud.yaml"];
const config = JSON.parse(
  execFileSync(
    command ?? "docker",
    [
      ...(command ? prefix : ["compose"]),
      ...files.flatMap((f) => ["-f", f]),
      "--profile",
      "full",
      "config",
      "--format",
      "json",
    ],
    {
      env: { ...process.env, NF_DOMAIN: "gateway.example.org" },
      encoding: "utf8",
    },
  ),
);
const { services } = config;
const publicPorts = [];
for (const [name, service] of Object.entries(services)) {
  if (service.image) assert.match(service.image, /@sha256:[a-f0-9]{64}$/);
  if (!["init", "access", "migrate"].includes(name))
    assert.equal(service.restart, "unless-stopped", name);
  for (const port of service.ports ?? []) {
    if (port.host_ip !== "127.0.0.1") {
      assert.equal(name, "edge");
      assert.equal(+port.published, port.target);
      publicPorts.push(port.target);
    }
  }
}
assert.deepEqual(
  publicPorts.sort((a, b) => a - b),
  [80, 443],
);
assert.deepEqual(Object.keys(services.edge.networks), ["edge"]);
assert.equal(config.networks.state.internal, true);
assert.equal(
  services.access.depends_on.migrate.condition,
  "service_completed_successfully",
);
for (const name of ["gateway", "replica"]) {
  const s = services[name];
  assert.equal(s.environment.NF_ENV, "production");
  assert.equal(s.environment.NF_LAB, "0");
  assert.equal(s.depends_on.access.condition, "service_completed_successfully");
  assert.equal(
    s.volumes.find((v) => v.target === "/run/nf").source,
    "appsecret",
  );
  assert.ok(s.volumes.every((v) => v.read_only));
  assert.deepEqual(Object.keys(s.networks).sort(), [
    "edge",
    "management",
    "state",
    "upstreams",
  ]);
  assert.equal(s.ports?.length ?? 0, 0);
}
for (const name of ["demo1", "demo2"]) {
  const s = services[name];
  assert.equal(s.build.target, "sample");
  assert.equal(s.environment.CONTROL, undefined);
  assert.equal(s.ports?.length ?? 0, 0);
}
console.log(
  "Cloud configuration passed. Only the edge publishes public TCP ports 80 and 443.",
);
