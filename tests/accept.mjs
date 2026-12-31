// Run only against a local disposable stack. Never print secrets or session values.
import assert from "node:assert/strict";
import { randomBytes } from "node:crypto";
import { setTimeout as wait } from "node:timers/promises";
const env = process.env;
const lab = env.NF_LAB === "1";
const local = (p) => "http://127.0.0.1:" + p;
const admin = local(lab ? 18081 : 8081) + "/api/v1/";
const proxies = [local(lab ? 18080 : 8080), local(lab ? 18090 : 8090)];
const controls = [local(19101), local(19102)];
const suffix = randomBytes(4).toString("hex");
const id = "test" + suffix;
const origin = (i) => (lab ? local(19000 + i) : "http://demo" + i + ":9000");
const password = env.LAB_PASS;
assert(
  password && env.NF_DISPOSABLE === "yes",
  "Only run on a disposable installation",
);
let cookie = "",
  etag = "";
async function api(
  path,
  body,
  method = body ? "POST" : "GET",
  status = 200,
  tag = etag,
) {
  const r = await fetch(admin + path, {
    method,
    headers: {
      cookie,
      "X-Nexusflow": "1",
      "Content-Type": "application/json",
      "If-Match": tag,
    },
    body: body ? JSON.stringify(body) : undefined,
  });
  assert.equal(
    r.status,
    status,
    method + " " + path + " returned " + r.status + " expected " + status,
  );
  if (r.headers.has("etag")) etag = r.headers.get("etag");
  if (r.headers.has("set-cookie"))
    cookie = r.headers
      .getSetCookie()
      .map((x) => x.split(";")[0])
      .join("; ");
  return r.json();
}
const login = () => api("auth/login", { name: "admin", password });
await api("auth/register", {}, "POST", 401);
await login();
const old = cookie;
await api("auth/refresh", {});
const fresh = cookie;
cookie = old;
await api("auth/refresh", {}, "POST", 401);
cookie = fresh;
await api("auth/me", null, "GET", 401);
await login();
const viewer = {
  name: "v" + suffix,
  password: randomBytes(24).toString("hex"),
};
await api("users", { ...viewer, role: "viewer" });
await api("auth/login", viewer);
await api("services", { id }, "POST", 403);
await api("auth/logout", {});
await api("auth/me", null, "GET", 401);
await login();
const original = await api("config"),
  start = Number(JSON.parse(etag));
console.log(
  "A  Registration, login, viewer denial, refresh reuse and logout passed",
);
const route = {
  id,
  service: id,
  path: "/" + id,
  version: "1",
  scope: id,
  methods: ["GET", "POST"],
  rewrite: "/",
  timeout_ms: 1800,
  retries: 1,
};
const pub = {
  id: "p" + suffix,
  service: id,
  path: "/p" + suffix,
  methods: ["GET"],
  public: true,
};
const mode = async (i, settings = "") => {
  let r = await fetch(controls[i] + "/mode?" + settings, { method: "POST" });
  assert.equal(r.status, 200);
};
const sync = async () => {
  for (let i = 0; i < 50; i++) {
    const r = await fetch(
      local(lab ? 18091 : 8091) + "/api/v1/health/upstreams",
      { headers: { cookie } },
    );
    if ((await r.json()).applied === Number(JSON.parse(etag))) return;
    await wait(100);
  }
  throw Error("replication lag");
};
let secret = "";
async function data({
  idx = 0,
  status = 200,
  key = secret,
  path = route.path,
  headers = {},
  body,
} = {}) {
  const r = await fetch(proxies[idx] + path, {
    headers: {
      "X-Api-Version": "1",
      ...(key ? { "X-Api-Key": key } : {}),
      ...headers,
    },
    method: body ? "POST" : "GET",
    body,
  });
  assert.equal(
    r.status,
    status,
    path + " returned " + r.status + " expected " + status,
  );
  return r;
}
const echo = async (opts) => (await data(opts)).json();
const balance = (balance) => api("services/" + id, { id, balance }, "PUT");
try {
  await api("services", { id });
  for (const i of [1, 2])
    await api("services/" + id + "/instances", {
      id: id + i,
      url: origin(i),
      weight: i,
    });
  await api("routes", route);
  await api("routes", pub);
  await api("routes/" + id, route, "PUT", 412, '"1"');
  await sync();
  await data({ status: 401 });
  const wrong = await api("keys", { name: id, scopes: ["other"] });
  await data({ status: 403, key: wrong.secret });
  await api("keys/" + wrong.id, null, "DELETE");
  const key = await api("keys", { name: id, scopes: [id] });
  secret = key.secret;
  const check = async (n) => {
    let a = 0;
    for (let i = 0; i < n; i++) a += (await echo()).id === "demo1" ? 1 : 0;
    return a;
  };
  assert.equal(await check(6), 3);
  await balance("weighted");
  assert.equal(await check(12), 4);
  await balance("random");
  const count = await check(100);
  assert(count > 24 && count < 76);
  await balance("least");
  await mode(0, "delay=600");
  const held = echo();
  await wait(150);
  assert.equal((await echo()).id, "demo2");
  await balance("round_robin");
  assert.equal((await held).id, "demo1");
  await mode(0);
  const res = await data({
    path: route.path + "/echo?a=1&a=2",
    body: "payload",
    headers: { "X-Test": "keep" },
  });
  assert.equal(res.headers.get("X-Multi"), "one, two");
  const v = await res.json();
  assert.equal(v.body, "payload");
  assert.equal(v.query, "a=1&a=2");
  assert.equal(v.test, "keep");
  assert.equal(v.credential, false);
  assert.equal(
    await (await data({ path: route.path + "/stream" })).text(),
    "0\n1\n2\n",
  );
  console.log(
    "B  Balancers, proxy semantics, stream, in-flight edit, replica and stale revision passed",
  );
  const rotated = await api("keys/" + key.id + "/rotate", {});
  for (let idx of [0, 1]) await data({ idx, status: 401 });
  secret = rotated.secret;
  for (let idx of [0, 1]) await data({ idx });
  await api("keys/" + rotated.id, null, "DELETE");
  for (let idx of [0, 1]) await data({ idx, status: 401 });
  console.log("C  Scope, rotation and revocation across two replicas passed");
  const quota = await api("keys", { name: id, scopes: [id] });
  secret = quota.secret;
  const policy = {
    id,
    route: id,
    count: 5,
    scope: "key",
    kind: "fixed",
    window: 4,
  };
  await api("policies/rate-limits", policy);
  await sync();
  await wait(4100 - (Date.now() % 4000));
  const first = await Promise.all(
    Array.from({ length: 6 }, (_, i) =>
      fetch(proxies[i % 2] + route.path, {
        headers: { "X-Api-Key": secret, "X-Api-Version": "1" },
      }),
    ),
  );
  assert.deepEqual(
    first.map((r) => r.status).sort(),
    [200, 200, 200, 200, 200, 429],
  );
  assert(+first.find((r) => r.status === 429).headers.get("retry-after") > 0);
  await wait(4100 - (Date.now() % 4000));
  await data();
  for (const kind of ["sliding", "token"]) {
    await api(
      "policies/rate-limits/" + id,
      { ...policy, kind, count: 2, burst: 2, window: 1 },
      "PUT",
    );
    await data();
    await data();
    await data({ status: 429 });
    await wait(1100);
    await data();
  }
  await api("policies/rate-limits/" + id, null, "DELETE");
  console.log(
    "D  Concurrent distributed 5/6, Retry-After, expiry, sliding and token refill passed",
  );
  await api("policies/cache", { id, route: pub.id, ttl: 2 });
  await sync();
  const cached = async (expected, headers = {}, idx = 0) => {
    const r = await data({ path: pub.path, key: "", headers, idx });
    assert.equal(r.headers.get("X-Nexusflow-Cache"), expected);
    return r.json();
  };
  const miss = await cached("miss");
  assert.deepEqual(await cached("hit"), miss);
  await cached("miss", {}, 1);
  await cached("miss", { "Accept-Language": "de" });
  await cached(null, { Cookie: "test=1" });
  await cached(null, { Authorization: "Bearer invalid" });
  await wait(2100);
  await cached("miss");
  await api("routes/" + pub.id + "/purge", {});
  await cached("miss");
  await balance("round_robin");
  await cached("miss");
  await data({ body: "write" });
  await cached("miss");
  await data({ key: "", status: 401 });
  console.log(
    "E  Cache hit, host isolation, TTL, variants, bypass, purge and write invalidation passed",
  );
  await api("policies/circuit-breakers", {
    id,
    service: id,
    failures: 1,
    recovery: 1,
    seconds: 2,
  });
  await mode(0, "fail=1");
  await wait(2600);
  assert.equal((await echo()).id, "demo2");
  await mode(1, "fail=1");
  await wait(2700);
  await data({ status: 503 });
  const h = await api("health/upstreams");
  assert(
    h.instances
      .filter((n) => n.service === id)
      .every((n) => n.state !== "closed"),
  );
  await mode(0);
  await mode(1);
  await wait(5100);
  await data();
  await api("routes/" + id, { ...route, timeout_ms: 200 }, "PUT");
  await mode(0, "delay=800");
  await mode(1, "delay=800");
  await data({ status: 504 });
  await mode(0);
  await mode(1);
  await api("keys/" + quota.id, null, "DELETE");
  console.log(
    "F  Health exclusion, both unavailable, recovery and deadline passed",
  );
  await api("request-logs");
  await api("audit-logs");
  await api("analytics/overview");
} finally {
  await Promise.allSettled([mode(0), mode(1)]);
  await api("config/revisions/" + start + "/rollback", {});
  assert.deepEqual(await api("config"), original);
}
console.log("Configuration restored as a new revision");
