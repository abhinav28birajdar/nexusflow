import { spawn } from "node:child_process";
import { cpus, freemem } from "node:os";
import { setTimeout as wait } from "node:timers/promises";
import assert from "node:assert/strict";
const lab = process.env.NF_LAB === "1";
assert(process.env.LAB_PASS && process.env.NF_DISPOSABLE === "yes");
const admin = "http://127.0.0.1:" + (lab ? 18081 : 8081) + "/api/v1/";
let tag = "",
  cookie = "";
async function api(path, body, method = "GET") {
  const res = await fetch(admin + path, {
    method,
    headers: {
      "If-Match": tag,
      cookie,
      "Content-Type": "application/json",
      "X-Nexusflow": "1",
    },
    body: JSON.stringify(body),
  });
  assert.equal(res.status, 200);
  if (res.headers.has("etag")) tag = res.headers.get("etag");
  if (res.headers.has("set-cookie"))
    cookie = res.headers
      .getSetCookie()
      .map((x) => x.split(";")[0])
      .join("; ");
  return res.json();
}
await api(
  "auth/login",
  { name: "admin", password: process.env.LAB_PASS },
  "POST",
);
const config = await api("config"),
  rev = JSON.parse(tag);
assert(!config.services.find((s) => s.id === "bench"));
config.services.push({ id: "bench" });
for (const i of [1, 2])
  config.instances.push({
    id: "bench" + i,
    service: "bench",
    url: lab ? "http://127.0.0.1:1900" + i : "http://demo" + i + ":9000",
  });
for (const id of ["proxy", "cached", "limited"])
  config.routes.push({
    id,
    service: "bench",
    path: "/bench/" + id,
    public: true,
    methods: ["GET"],
  });
config.cache.push({ id: "bench", route: "cached", ttl: 30 });
config.rate_limits.push({
  id: "bench",
  route: "limited",
  kind: "fixed",
  scope: "global",
  count: 50,
  window: 1,
});
await api("config", config, "PUT");
function cpu() {
  return cpus().reduce(
    (acc, { times: t }) => [
      acc[0] + t.idle,
      acc[1] + Object.values(t).reduce((a, b) => a + b, 0),
    ],
    [0, 0],
  );
}
try {
  await wait(1500);
  for (const n of [100, 500, 1000])
    for (const scenario of ["direct", "proxy", "cached", "limited"]) {
      let before = cpu(),
        peak = 0,
        low = Infinity,
        pressure = 0,
        aborted = false;
      const child = spawn(
        "k6",
        ["run", "--quiet", "--address", "127.0.0.1:16565", "tests/load.js"],
        {
          stdio: "inherit",
          env: {
            ...process.env,
            LAB_PASS: "",
            REDIS_PASSWORD: "",
            PGPASSWORD: "",
            DATABASE_URL: "",
            USERS: String(n),
            SCENARIO: scenario,
          },
        },
      );
      const timer = setInterval(() => {
        const after = cpu(),
          busy = 100 * (1 - (after[0] - before[0]) / (after[1] - before[1]));
        before = after;
        peak = Math.max(peak, Math.round(busy));
        low = Math.min(low, Math.round(freemem() / 1048576));
        pressure = busy > 95 ? pressure + 1 : 0;
        if (pressure >= 3 || low < 1024) {
          aborted = true;
          child.kill();
        }
      }, 1000);
      const code = await new Promise((resolve, reject) => {
        child.on("exit", resolve);
        child.on("error", reject);
      });
      clearInterval(timer);
      console.log({
        n,
        scenario,
        peakCPU: peak,
        minFreeMiB: low,
        aborted,
        code,
      });
      if (aborted || code !== 0) throw Error("safety stop");
      await wait(2500);
    }
} finally {
  await api("config/revisions/" + rev + "/rollback", {}, "POST");
  const ready = await fetch(
    "http://127.0.0.1:" + (lab ? 18082 : 8082) + "/ready",
  );
  console.log("Recovery readiness", ready.status);
}
