import http from "k6/http";
import { sleep } from "k6";
import { Counter } from "k6/metrics";
const scenario = __ENV.SCENARIO;
const n = Number(__ENV.USERS);
if (
  ![100, 500, 1000].includes(n) ||
  !["direct", "proxy", "cached", "limited"].includes(scenario) ||
  __ENV.NF_DISPOSABLE !== "yes"
)
  throw Error("isolated stage required");
const throttled = new Counter("expected_429");
const faults = new Counter("unexpected");
export const options = {
  stages: [
    { duration: "4s", target: n },
    { duration: "10s", target: n },
    { duration: "2s", target: 0 },
  ],
  summaryTrendStats: ["avg", "p(50)", "p(95)", "p(99)"],
  thresholds: {
    http_req_failed: [
      { threshold: "rate<0.01", abortOnFail: true, delayAbortEval: "5s" },
    ],
    http_req_duration: [
      { threshold: "p(95)<1500", abortOnFail: true, delayAbortEval: "5s" },
    ],
    ...(scenario === "limited" ? { expected_429: ["count>0"] } : {}),
  },
};
const expected =
  scenario === "limited"
    ? http.expectedStatuses(200, 429)
    : http.expectedStatuses(200);
export default function () {
  const port =
    scenario === "direct"
      ? 19001
      : (__ENV.NF_LAB === "1" ? 18080 : 8080) + (__VU % 2) * 10;
  const r = http.get("http://127.0.0.1:" + port + "/bench/" + scenario, {
    timeout: "3s",
    responseCallback: expected,
    redirects: 0,
  });
  throttled.add(r.status === 429 ? 1 : 0);
  faults.add(
    r.status === 200 || (scenario === "limited" && r.status === 429) ? 0 : 1,
  );
  sleep(0.2);
}
export function handleSummary(data) {
  const m = data.metrics;
  return {
    stdout:
      JSON.stringify({
        scenario,
        n,
        requests: m.http_reqs.values,
        latency: m.http_req_duration.values,
        quota: m.expected_429.values.count,
        errors: m.unexpected.values.count,
      }) + "\n",
  };
}
