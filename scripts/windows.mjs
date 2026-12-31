// Foreground Windows lab. All binaries stay outside the checkout.
import { spawn, spawnSync } from "node:child_process";
import { createServer } from "node:net";
import {
  existsSync,
  mkdirSync,
  writeFileSync,
  readFileSync,
  openSync,
  closeSync,
  unlinkSync,
} from "node:fs";
import { join, resolve } from "node:path";
import { randomBytes } from "node:crypto";
import { setTimeout as wait } from "node:timers/promises";
import { once } from "node:events";
import assert from "node:assert/strict";

assert(process.platform === "win32");
const root = resolve(".");
const tools =
  process.env.NF_TOOLS || join(process.env.LOCALAPPDATA, "Nexusflow-lab");
const test = process.argv.includes("--test");
const share = process.argv.includes("--share");
assert(!test || !share, "Never expose acceptance data");
const home = join(
  process.env.LOCALAPPDATA,
  test ? "NexusFlow-checks" : "NexusFlow-preview",
);
const file = (name) => join(home, name);
const bin = (name) => join(tools, "bin", name + ".exe");
const db = (name) => join(tools, "pgsql", "bin", name + ".exe");
const redis = (name) => join(tools, "redis", "redis-" + name + ".exe");
const app = (name) => join(root, "bin", name + ".exe");
const host = "127.0.0.1";
const children = new Map();
let ending = false;
const permissions = { mode: 0o600 };
const text = (p) => readFileSync(p, "utf8").trim();
const secret = (name) => {
  const f = file(name);
  if (!existsSync(f))
    writeFileSync(f, randomBytes(32).toString("hex"), {
      ...permissions,
      flag: "wx",
    });
  return text(f);
};
const run = (exe, args, env = {}, input) => {
  const p = spawnSync(exe, args, {
    cwd: home,
    env: { ...process.env, ...env },
    input,
    encoding: "utf8",
    windowsHide: true,
  });
  if (p.status !== 0)
    throw Error(
      "Command failed: " + exe + " " + args[0] + " (exit " + p.status + ")",
    );
  return p.stdout.trim();
};
function start(name, exe, args = [], env = {}, cwd = home) {
  const std = openSync(file(name + ".log"), "w", 0o600);
  const child = spawn(exe, args, {
    cwd,
    env: { ...process.env, ...env },
    stdio: ["ignore", std, std],
    windowsHide: true,
  });
  closeSync(std);
  children.set(name, child);
  child.on("error", () => {
    console.error(name + " failed to start");
    stop(1);
  });
  child.on("exit", () => {
    if (!ending) {
      console.error(name + " stopped. See " + file(name + ".log"));
      stop(1);
    }
  });
  return child;
}
const checkPort = async (port) => {
  const s = createServer();
  s.listen(port, host);
  await once(s, "listening");
  s.close();
};
async function ready(url) {
  for (let i = 0; i < 90; i++) {
    try {
      const r = await fetch(url, { signal: AbortSignal.timeout(1000) });
      if (r.ok) return;
    } catch {}
    await wait(500);
  }
  throw Error("Timed out waiting for " + url);
}
async function stop(code) {
  if (ending) return;
  ending = true;
  for (const [name, child] of [...children].reverse()) {
    if (!child.pid || child.exitCode !== null) continue;
    try {
      if (name === "postgres") {
        run(db("pg_ctl"), ["-D", file("data"), "-m", "fast", "-w", "stop"]);
        continue;
      }
      if (name.startsWith("redis")) {
        run(redis("cli"), ["-p", name.slice(5), "shutdown", "save"], {
          REDISCLI_AUTH: text(file("redis.pass")),
        });
        continue;
      }
      child.kill();
    } catch {
      child.kill();
    }
  }
  if (existsSync(file("public-url.txt"))) unlinkSync(file("public-url.txt"));
  if (
    existsSync(file("run.pid")) &&
    text(file("run.pid")) === String(process.pid)
  )
    unlinkSync(file("run.pid"));
  process.exit(code);
}
process.on("SIGINT", () => stop(0));
process.on("SIGTERM", () => stop(0));
async function main() {
  mkdirSync(home, { recursive: true, mode: 0o700 });
  if (process.argv.includes("--stop")) {
    assert(existsSync(file("run.pid")), "No running preview");
    writeFileSync(file("stop"), text(file("run.pid")));
    return;
  }
  for (const port of [
    55439, 56380, 56381, 18080, 18081, 18082, 18090, 18091, 18092, 19001, 19002,
    19101, 19102, 18085, 19090,
  ])
    await checkPort(port);
  for (const path of [
    db("postgres"),
    db("initdb"),
    db("pg_ctl"),
    db("psql"),
    redis("server"),
    redis("cli"),
    bin("prometheus"),
    app("gateway"),
    app("demo"),
    app("preview"),
    app("migrate"),
    join(root, "frontend", "dist", "index.html"),
    ...(share ? [bin("cloudflared")] : []),
  ])
    assert(existsSync(path), "Missing " + path);
  writeFileSync(file("run.pid"), String(process.pid));
  if (existsSync(file("stop"))) unlinkSync(file("stop"));
  setInterval(() => {
    if (existsSync(file("stop")) && text(file("stop")) === String(process.pid))
      stop(0);
  }, 1000);
  const pass = secret("database.pass"),
    pw = secret("redis.pass");
  const pg = {
    PGUSER: "lab",
    PGHOST: host,
    PGDATABASE: "postgres",
    PGPORT: "55439",
    PGPASSWORD: pass,
  };
  const env = {
    NF_LAB: "1",
    NF_ENV: "development",
    DATABASE_URL:
      "postgres://lab:" + pass + "@127.0.0.1:55439/postgres?sslmode=disable",
    DATABASE_URL_FILE: "",
    REDIS_PASSWORD_FILE: "",
    REDIS_PASSWORD: pw,
    REDIS_ADDR: host + ":56380",
    CACHE_ADDR: host + ":56381",
    UPSTREAM_RULES:
      "http://127.0.0.1:19001=127.0.0.1/32,http://127.0.0.1:19002=127.0.0.1/32",
    NF_PROMETHEUS: "http://127.0.0.1:19090",
    OTEL_EXPORTER_OTLP_ENDPOINT: "",
    NF_LOKI: "",
  };
  if (!existsSync(file("data/PG_VERSION")))
    run(db("initdb"), [
      "-D",
      file("data"),
      "-U",
      "lab",
      "--auth=scram-sha-256",
      "--pwfile=" + file("database.pass"),
      "-E",
      "UTF8",
      "--locale=C",
    ]);
  start("postgres", db("postgres"), [
    "-D",
    file("data"),
    "-h",
    host,
    "-p",
    "55439",
  ]);
  for (let i = 0; i < 60; i++) {
    try {
      if (run(db("psql"), ["-Atc", "select 1"], pg) === "1") break;
    } catch {}
    await wait(500);
  }
  for (const port of [56380, 56381]) {
    const conf = port + ".conf";
    writeFileSync(
      file(conf),
      [
        "bind " + host,
        "port " + port,
        "requirepass " + pw,
        "dbfilename " + port + ".rdb",
        "maxmemory 64mb",
        "maxmemory-policy " + (port === 56380 ? "noeviction" : "allkeys-lru"),
      ].join("\n") + "\n",
      permissions,
    );
    start("redis" + port, redis("server"), [conf]);
  }
  run(app("migrate"), [], env);
  run(app("migrate"), [], env);
  if (run(db("psql"), ["-Atc", "select count(*) from users"], pg) === "0") {
    run(
      app("gateway"),
      ["bootstrap", "admin"],
      env,
      secret("admin.pass") + "\n",
    );
  }
  const monitor = (name) =>
    text(join(root, "monitoring", name)).replaceAll("0.0.0.0", "127.0.0.1");
  writeFileSync(file("alerts.yml"), monitor("alerts.yml"));
  writeFileSync(
    file("prom.yml"),
    monitor("prometheus.yml")
      .split("    file_sd_configs:")[0]
      .replace("'gateway:8082'", "'127.0.0.1:18082','127.0.0.1:18092'"),
  );
  start("prometheus", bin("prometheus"), [
    "--config.file=prom.yml",
    "--web.listen-address=127.0.0.1:19090",
    "--storage.tsdb.path=promdata",
    "--storage.tsdb.retention.time=2h",
    "--storage.tsdb.retention.size=256MB",
  ]);
  if (process.argv.includes("--observe")) {
    writeFileSync(file("jaeger.yaml"), monitor("jaeger.yaml"));
    writeFileSync(
      file("collector.yaml"),
      monitor("collector.yaml")
        .replace("endpoint: jaeger:4317", "endpoint: 127.0.0.1:4317")
        .replace(
          "service:",
          "service:\n  telemetry:\n    metrics:\n      level: none",
        ),
    );
    writeFileSync(
      file("loki.yaml"),
      monitor("loki.yaml").replaceAll("/tmp/nfloki", "nfloki"),
    );
    start("jaeger", bin("jaeger"), ["--config=jaeger.yaml"]);
    start("collector", bin("otelcol-contrib"), ["--config=collector.yaml"]);
    start("loki", bin("loki-windows-amd64"), ["-config.file=loki.yaml"]);
    env.OTEL_EXPORTER_OTLP_ENDPOINT = "http://127.0.0.1:4318";
    env.NF_LOKI = "http://127.0.0.1:3100";
  }
  for (const i of [1, 2]) {
    const port = 18080 + (i - 1) * 10;
    start("demo" + i, app("demo"), [], {
      OTEL_EXPORTER_OTLP_ENDPOINT: env.OTEL_EXPORTER_OTLP_ENDPOINT,
      ID: "demo" + i,
      ADDR: host + ":1900" + i,
      CONTROL: host + ":1910" + i,
    });
    start(
      "gateway" + i,
      app("gateway"),
      [],
      {
        ...env,
        NF_DATA: host + ":" + port,
        NF_ADMIN: host + ":" + (port + 1),
        NF_MGMT: host + ":" + (port + 2),
      },
      root,
    );
    await ready("http://" + host + ":" + (port + 2) + "/ready");
  }
  const base = "http://127.0.0.1:18081/api/v1/";
  if (test) {
    const options = {
      cwd: root,
      stdio: "inherit",
      windowsHide: true,
      env: {
        ...process.env,
        NF_DISPOSABLE: "yes",
        NF_LAB: "1",
        LAB_PASS: text(file("admin.pass")),
      },
    };
    for (const [script, cwd, args] of [
      ["scripts/smoke.mjs", root, []],
      ["tests/accept.mjs", root, []],
      ["contract.mjs", join(root, "frontend"), ["--live"]],
      [
        "node_modules/@playwright/test/cli.js",
        join(root, "frontend"),
        ["test"],
      ],
    ]) {
      const child = spawn(process.execPath, [script, ...args], {
        ...options,
        cwd,
      });
      const [status] = await once(child, "exit");
      if (status !== 0) throw Error(script + " failed");
    }
    await stop(0);
    return;
  }
  if (!existsSync(file("seeded"))) {
    const headers = { "Content-Type": "application/json", "X-Nexusflow": "1" };
    const login = await fetch(base + "auth/login", {
      method: "POST",
      headers,
      body: JSON.stringify({
        name: "admin",
        password: text(file("admin.pass")),
      }),
    });
    assert(login.ok, "Could not sign in to initialize demo");
    headers.cookie = login.headers
      .getSetCookie()
      .map((c) => c.split(";")[0])
      .join("; ");
    const cfg = await fetch(base + "config", { headers });
    assert(cfg.ok);
    if ((await cfg.json()).services.length === 0) {
      const data = {
        services: [{ id: "echo", balance: "round_robin" }],
        instances: [1, 2].map((i) => ({
          id: "demo" + i,
          service: "echo",
          url: "http://127.0.0.1:1900" + i,
        })),
        routes: [
          {
            id: "preview",
            path: "/preview",
            exact: true,
            methods: ["GET"],
            service: "echo",
            public: true,
          },
          {
            id: "hello",
            path: "/hello",
            methods: ["GET"],
            service: "echo",
            scope: "read",
          },
        ],
        rate_limits: [
          {
            id: "preview",
            route: "preview",
            kind: "fixed",
            scope: "global",
            count: 5,
            window: 30,
          },
        ],
        cache: [],
        circuit_breakers: [],
      };
      const response = await fetch(base + "config", {
        method: "PUT",
        headers: { ...headers, "If-Match": cfg.headers.get("etag") },
        body: JSON.stringify(data),
      });
      assert(response.ok, "Demo configuration failed");
    }
    await fetch(base + "auth/logout", { method: "POST", headers });
    writeFileSync(file("seeded"), "1");
  }
  start("preview", app("preview"));
  await ready("http://127.0.0.1:18085/");
  console.log(
    "Local demo http://127.0.0.1:18085 · private console http://127.0.0.1:18081 · admin password file " +
      file("admin.pass"),
  );
  if (share) {
    start("tunnel", bin("cloudflared"), [
      "tunnel",
      "--no-autoupdate",
      "--protocol",
      "http2",
      "--metrics",
      "127.0.0.1:18441",
      "--url",
      "http://127.0.0.1:18085",
    ]);
    for (let i = 0; i < 90; i++) {
      const url = text(file("tunnel.log")).match(
        /https:\/\/[a-z0-9-]+\.trycloudflare\.com\b/,
      )?.[0];
      if (url) {
        console.log("Temporary address " + url);
        writeFileSync(file("public-url.txt"), url);
        return;
      }
      await wait(1000);
    }
    throw Error("Tunnel did not return an address");
  }
}
main().catch((e) => {
  console.error(e.message);
  if (children.size) stop(1);
  else process.exit(1);
});
