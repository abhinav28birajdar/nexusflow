import {
  Activity,
  ChartNoAxesCombined,
  Globe,
  Server,
  KeyRound,
  Users,
  Timer,
  Database,
  Zap,
  HeartPulse,
  ScrollText,
  History,
  SlidersHorizontal,
} from "lucide-react";
export type Row = Record<string, any>;
export const pages = [
  ["Overview", "overview", Activity],
  ["Traffic", "traffic", ChartNoAxesCombined],
  ["Routes", "routes", Globe],
  ["Services", "services", Server],
  ["API keys", "keys", KeyRound],
  ["Access control", "users", Users],
  ["Rate limits", "policies/rate-limits", Timer],
  ["Cache", "policies/cache", Database],
  ["Circuit breakers", "policies/circuit-breakers", Zap],
  ["Health", "health/upstreams", HeartPulse],
  ["Request logs", "request-logs", ScrollText],
  ["Audit history", "audit-logs", History],
  ["Settings", "config/revisions", SlidersHorizontal],
] as const;
export const templates: Record<string, Row> = {
  services: { id: "", balance: "round_robin", health: "/health" },
  instances: { id: "", url: "http://demo1:9000", weight: 1, dns: false },
  routes: {
    id: "",
    service: "",
    path: "/",
    methods: ["GET"],
    scope: "read",
    public: false,
    version: "",
    host: "",
    exact: false,
    priority: 0,
    rewrite: "",
    timeout_ms: 15000,
    retries: 0,
  },
  keys: { name: "", scopes: ["read"] },
  users: { name: "", password: "", role: "viewer", scope: "" },
  "policies/rate-limits": {
    id: "",
    route: "",
    scope: "route",
    kind: "fixed",
    count: 5,
    window: 60,
    burst: 0,
  },
  "policies/cache": { id: "", route: "", ttl: 30 },
  "policies/circuit-breakers": {
    id: "",
    service: "",
    failures: 3,
    recovery: 2,
    seconds: 5,
  },
};
export const choices: Record<string, string[]> = {
  balance: ["round_robin", "weighted", "least", "random"],
  role: ["viewer", "operator", "admin"],
  kind: ["fixed", "sliding", "token"],
};
export const adminOnly = ["users", "keys", "audit-logs", "config/revisions"];
export const labels: Row = {
  id: "Identifier",
  url: "Approved origin",
  methods: "Methods (comma separated)",
  scopes: "Scopes (comma separated)",
  ttl: "TTL in seconds",
  window: "Window in seconds",
  timeout_ms: "Deadline in ms",
  dns: "DNS discovery",
  exact: "Exact match",
  public: "Public access",
  health: "Health path",
  balance: "Load balancing",
  service: "Service ID",
  route: "Route ID",
  scope: "Scope",
  created: "Created",
  at: "Time",
  latency_ms: "Latency (ms)",
  percentiles_ms: "p50 / p95 / p99 (ms)",
};
export function label(s: string) {
  return (
    labels[s] || s.charAt(0).toUpperCase() + s.slice(1).replaceAll("_", " ")
  );
}
let renewal: Promise<unknown> | undefined;
export async function api(
  path: string,
  method = "GET",
  body?: unknown,
  revision = "",
  retry = true,
): Promise<{ data: any; tag: string }> {
  const r = await fetch("/api/v1/" + path, {
    method,
    headers: {
      "X-Nexusflow": "1",
      "Content-Type": "application/json",
      "If-Match": revision,
    },
    body: JSON.stringify(body),
  });
  if (retry && r.status === 401 && !path.startsWith("auth/login")) {
    renewal ??= api("auth/refresh", "POST", {}, "", false).finally(
      () => (renewal = undefined),
    );
    await renewal;
    return api(path, method, body, revision, false);
  }
  const data = await r.json().catch(() => ({}));
  if (!r.ok)
    throw Error(
      r.status === 412
        ? "Revision conflict. Close this editor and reload before saving."
        : r.status + " · " + (data.message || r.statusText),
    );
  return { data, tag: r.headers.get("etag") || "" };
}
export const curl = (r: Row) =>
  "curl " +
  (r.scope ? '-H "X-Api-Key: $NEXUS_KEY" ' : "") +
  (r.version ? '-H "X-Api-Version: ' + r.version + '" ' : "") +
  (location.port === "18081"
    ? "http://127.0.0.1:18080"
    : location.port === "8081"
      ? "http://127.0.0.1:8080"
      : "https://gateway.example.invalid") +
  r.path;
