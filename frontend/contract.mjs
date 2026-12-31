import { writeFile, readFile } from "node:fs/promises";
import parser from "@apidevtools/swagger-parser";
import Ajv from "ajv/dist/2020.js";
import assert from "node:assert/strict";
const str = { type: "string" },
  integer = { type: "integer" },
  bool = { type: "boolean" },
  dict = { type: "object", additionalProperties: str };
const arr = (items) => ({ type: "array", items });
const obj = (properties, required = []) => ({
  type: "object",
  properties,
  required,
});
const ref = (name) => ({ $ref: "#/components/schemas/" + name });
const id = { type: "string", pattern: "^[a-z][a-z0-9_-]{0,47}$" };
const fields = (keys) =>
  Object.fromEntries(keys.split(" ").map((k) => [k, str]));
const schemas = {
  Error: obj({ status: integer, ...fields("message code request_id") }, [
    "status",
    "message",
    "code",
    "request_id",
  ]),
  Login: obj(fields("name password"), ["name", "password"]),
  User: obj({ ...fields("id name role scope password"), active: bool }, [
    "name",
    "role",
  ]),
  Key: obj({ ...fields("id name expires secret revoked"), scopes: arr(str) }, [
    "name",
    "scopes",
  ]),
  Service: obj({ id, ...fields("health balance") }, ["id"]),
  Instance: obj({ id, ...fields("service url"), weight: integer, dns: bool }, [
    "id",
    "url",
  ]),
  Route: obj(
    {
      id,
      ...fields("service host path version scope rewrite"),
      exact: bool,
      disabled: bool,
      public: bool,
      methods: arr(str),
      remove: arr(str),
      priority: integer,
      timeout_ms: integer,
      retries: integer,
      headers: dict,
      set: dict,
      query: dict,
      fields: dict,
    },
    ["id", "service", "path", "methods"],
  ),
  Limit: obj(
    {
      id,
      ...fields("route kind scope"),
      count: integer,
      window: integer,
      burst: integer,
    },
    ["id", "kind", "scope", "count", "window"],
  ),
  Cache: obj({ id, route: id, ttl: integer }, ["id", "route", "ttl"]),
  Breaker: obj(
    { id, service: id, failures: integer, recovery: integer, seconds: integer },
    ["id", "service", "failures", "recovery", "seconds"],
  ),
  Config: obj({
    services: arr(ref("Service")),
    instances: arr(ref("Instance")),
    routes: arr(ref("Route")),
    rate_limits: arr(ref("Limit")),
    cache: arr(ref("Cache")),
    circuit_breakers: arr(ref("Breaker")),
  }),
  Health: obj(
    {
      applied: integer,
      desired: integer,
      stale_seconds: integer,
      instances: arr({ type: "object" }),
    },
    ["instances", "applied", "desired"],
  ),
};
const json = (schema) => ({ "application/json": { schema } });
const paths = {};
function op(
  path,
  method,
  response = { type: "object" },
  payload,
  revision = false,
) {
  const params = Array.from(path.matchAll(/{([^}]+)}/g), (m) => ({
    name: m[1],
    in: "path",
    required: true,
    schema: str,
  }));
  if (method !== "get")
    params.push({
      in: "header",
      name: "X-Nexusflow",
      required: true,
      schema: { const: "1" },
    });
  if (revision)
    params.push({
      in: "header",
      name: "If-Match",
      required: true,
      schema: str,
      description: "Quoted revision from a fresh configuration GET",
    });
  if (response.type === "array")
    for (const name of ["limit", "offset", "minutes"])
      params.push({ in: "query", name, schema: integer });
  const content =
    path === "/events"
      ? { "text/event-stream": { schema: str } }
      : json(response);
  const entry = {
    parameters: params,
    responses: {
      200: { description: "Success", content },
      default: { $ref: "#/components/responses/Error" },
    },
  };
  if (payload)
    entry.requestBody = { required: true, content: json(ref(payload)) };
  if (path === "/auth/login") entry.security = [];
  (paths[path] ??= {})[method] = entry;
}
for (const [path, name] of Object.entries({
  users: "User",
  keys: "Key",
  routes: "Route",
  services: "Service",
  "services/{id}/instances": "Instance",
  "policies/rate-limits": "Limit",
  "policies/cache": "Cache",
  "policies/circuit-breakers": "Breaker",
})) {
  const p = "/" + path,
    d = p + (name === "Instance" ? "/{instanceId}" : "/{id}"),
    rev = !["User", "Key"].includes(name);
  op(p, "get", arr(ref(name)));
  op(p, "post", name === "User" ? undefined : ref(name), name, rev);
  op(d, "get", ref(name));
  op(d, "delete", undefined, undefined, rev);
  if (name !== "Key")
    op(
      d,
      "put",
      name === "User" ? undefined : ref(name),
      name === "User" ? undefined : name,
      rev,
    );
}
op("/analytics/totals", "get");
op("/auth/register", "post", undefined, "User");
op("/auth/login", "post", undefined, "Login");
op("/auth/me", "get", ref("User"));
for (const p of ["auth/logout", "auth/refresh", "keys/{id}/rotate"])
  op("/" + p, "post");
for (const a of ["enable", "disable", "purge"])
  op("/routes/{id}/" + a, "post", undefined, undefined, true);
for (const a of [
  "requests",
  "overview",
  "latency",
  "errors",
  "routes",
  "upstreams",
])
  op("/analytics/" + a, "get", arr({ type: "object" }));
for (const a of ["config/revisions", "request-logs", "audit-logs"])
  op("/" + a, "get", arr({ type: "object" }));
op("/health/upstreams", "get", ref("Health"));
op("/events", "get", str);
op("/config", "get", ref("Config"));
op("/config", "put", undefined, "Config", true);
op("/config/validate", "post", undefined, "Config", true);
op("/config/revisions/{id}/rollback", "post", undefined, undefined, true);
const spec = {
  openapi: "3.1.1",
  info: { title: "NexusFlow management", version: "1.0.0" },
  servers: [{ url: "/api/v1" }],
  security: [{ Session: [] }],
  paths,
  components: {
    securitySchemes: {
      Session: { type: "apiKey", in: "cookie", name: "nf_access" },
    },
    schemas,
    responses: {
      Error: {
        description:
          "401 sign in, 403 permission, 404 missing, 405 method, 409 conflict, 412 stale, 413 body, 415 media, 422 validation, 429 throttled, 502 bad upstream, 503 unavailable, 504 deadline",
        content: json(ref("Error")),
      },
    },
  },
};
const file = "../api/openapi.yaml";
const text = JSON.stringify(spec, null, 2) + "\n";
if (process.argv.includes("--write")) await writeFile(file, text);
assert.equal((await readFile(file, "utf8")).replaceAll("\r", ""), text);
await parser.validate(file);
const deref = await parser.dereference(file);
console.log(
  "Validated OpenAPI 3.1.1 with " + Object.keys(paths).length + " paths",
);
if (process.argv.includes("--live")) {
  const base =
    process.env.NF_LAB === "1"
      ? "http://127.0.0.1:18081/api/v1"
      : "http://127.0.0.1:8081/api/v1";
  const r = await fetch(base + "/auth/login", {
    method: "POST",
    headers: { "Content-Type": "application/json", "X-Nexusflow": "1" },
    body: JSON.stringify({ name: "admin", password: process.env.LAB_PASS }),
  });
  assert.equal(r.status, 200);
  const cookie = r.headers
    .getSetCookie()
    .map((v) => v.split(";")[0])
    .join("; ");
  const validator = new Ajv();
  for (const [path, item] of Object.entries(deref.paths)) {
    if (!item.get || path.includes("{") || path === "/events") continue;
    const res = await fetch(base + path, { headers: { cookie } });
    assert.equal(res.status, 200, path);
    const ok = validator.validate(
      item.get.responses["200"].content["application/json"].schema,
      await res.json(),
    );
    assert(ok, path + " response did not match");
  }
  await fetch(base + "/auth/logout", {
    method: "POST",
    headers: { cookie, "X-Nexusflow": "1" },
  });
  console.log("Live collection schemas passed");
}
