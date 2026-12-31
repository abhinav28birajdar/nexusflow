import { useEffect, useState, useRef } from "react";
import { createRoot } from "react-dom/client";
import {
  ArrowRight,
  Copy,
  LogOut,
  Menu,
  Plus,
  RefreshCw,
  Search,
  Waypoints,
  ChevronRight,
  Radio,
  Clock3,
} from "lucide-react";
import {
  api,
  templates,
  pages,
  adminOnly,
  curl,
  label,
  type Row,
} from "./model";
import { Editor } from "./Editor";
import "./style.css";
const brand = (
  <div className="brand">
    <Waypoints size={29} /> NexusFlow
  </div>
);
function Chart({
  rows,
  title,
  p95 = false,
}: {
  rows: Row[];
  title: string;
  p95?: boolean;
}) {
  const values = rows
    .slice()
    .reverse()
    .map((x) => Number(p95 ? x.percentiles_ms[1] : x.requests));
  const max = Math.max(...values, 1);
  const pts = values.map((x, i) => [
    15 + (i * 470) / Math.max(values.length - 1, 1),
    150 - (130 * x) / max,
  ]);
  return (
    <article>
      <div className="row">
        <h3>{title}</h3>
        <small>
          {values.length
            ? "Peak " + max.toFixed(p95 ? 2 : 0) + (p95 ? " ms" : "")
            : ""}
        </small>
      </div>
      {!rows.length ? (
        <p className="blank">No samples in this interval</p>
      ) : (
        <>
          <svg
            className="chart"
            viewBox="0 0 500 170"
            role="img"
            aria-label={title}
          >
            {[20, 52, 85, 117, 150].map((y) => (
              <path
                key={y}
                d={"M 0 " + y + " H 500"}
                stroke="#e6ebef"
                strokeDasharray="4 4"
              />
            ))}
            <polyline
              points={pts.map((x) => x.join(",")).join(" ")}
              fill="none"
              stroke={p95 ? "#6256cc" : "#008673"}
              strokeWidth="3"
            />
            {pts.map(([x, y], i) => (
              <circle
                key={i}
                cx={x}
                cy={y}
                r="4"
                fill={p95 ? "#6256cc" : "#008673"}
              >
                <title>{values[i]}</title>
              </circle>
            ))}
          </svg>
          <div className="row">
            <small>{new Date(rows.at(-1)!.bucket).toLocaleTimeString()}</small>
            <small>{new Date(rows[0].bucket).toLocaleTimeString()}</small>
          </div>
        </>
      )}
    </article>
  );
}
function show(v: any): string {
  return Array.isArray(v)
    ? v.map(show).join(", ")
    : typeof v === "number"
      ? Number(v.toFixed(2)).toString()
      : typeof v === "object"
        ? JSON.stringify(v)
        : String(v ?? "—");
}
function App() {
  const [me, user] = useState<Row | null>(),
    [path, go] = useState(location.hash.slice(1) || "overview"),
    [open, toggle] = useState(false);
  const [rows, setRows] = useState<Row[]>([]),
    [summary, stats] = useState<Row>(),
    [totals, setTotals] = useState<Row>(),
    [health, state] = useState<Row>(),
    [history, series] = useState<Row[]>([]);
  const [error, fail] = useState(""),
    [message, note] = useState(""),
    [secret, reveal] = useState(""),
    [edit, editor] = useState<{ item?: Row; tag: string }>();
  const [last, receive] = useState(""),
    [filter, find] = useState(""),
    [busy, lock] = useState(false),
    [offset, page] = useState(0),
    [minutes, range] = useState(60);
  const [sort, order] = useState(""),
    [reverse, flip] = useState(false),
    [reload, refresh] = useState(0),
    [loading, load] = useState(true);
  const [live, connected] = useState(false),
    tag = useRef("");
  const admin = me?.role === "admin",
    canEdit = me && me.role !== "viewer";
  const type = path.endsWith("/instances") ? "instances" : path;
  const title =
    type === "instances"
      ? "Instances · " + path.split("/")[1]
      : pages.find((x) => x[1] === path)?.[0];
  const overview = path === "overview" || path === "traffic";
  useEffect(() => {
    api("auth/me")
      .then((r) => user(r.data))
      .catch(() => user(null));
    const nav = () => {
      go(location.hash.slice(1) || "overview");
      editor(undefined);
      fail("");
      note("");
      find("");
      order("");
      page(0);
      toggle(false);
      reveal("");
    };
    window.addEventListener("hashchange", nav);
    return () => window.removeEventListener("hashchange", nav);
  }, []);
  useEffect(() => {
    if (!me) return;
    let active = true,
      pending = false;
    async function update() {
      if (pending) return;
      pending = true;
      try {
        const query = "?minutes=" + minutes;
        const health = await api("health/upstreams");
        const result = overview
          ? await Promise.all([
              api("analytics/overview" + query),
              api("analytics/requests" + query),
              api("analytics/routes" + query),
              api("analytics/totals" + query),
            ])
          : [];
        const list = overview
          ? result[2]
          : type === "health/upstreams"
            ? { data: health.data.instances, tag: "" }
            : await api(path + query + "&limit=25&offset=" + offset);
        if (!active) return;
        tag.current = list.tag || '"' + health.data.applied + '"';
        setRows(list.data);
        state(health.data);
        stats(result[0]?.data[0]);
        setTotals(result[3]?.data.metrics);
        series(result[1]?.data || []);
        receive(new Date().toLocaleTimeString());
        fail("");
      } catch (e) {
        if (active) {
          if (String(e).includes("401")) {
            reveal("");
            editor(undefined);
            user(null);
          }
          fail(String(e));
        }
      } finally {
        if (active) load(false);
        pending = false;
      }
    }
    load(true);
    setRows([]);
    update();
    const events = new EventSource("/api/v1/events");
    events.onmessage = () => {
      connected(true);
      update();
    };
    events.onerror = () => connected(false);
    const poll = setInterval(update, 15000);
    return () => {
      active = false;
      events.close();
      clearInterval(poll);
    };
  }, [path, me, reload, minutes, offset]);
  async function mutate(
    url: string,
    method: string,
    data?: Row,
    revision = tag.current,
  ) {
    lock(true);
    note("");
    try {
      const r = await api(url, method, data, revision);
      reveal(r.data.secret || "");
      editor(undefined);
      refresh((x) => x + 1);
    } catch (e) {
      note(String(e));
    } finally {
      lock(false);
    }
  }
  if (me === undefined) return <main>Connecting…</main>;
  if (!me)
    return (
      <div className="login">
        <article>
          {brand}
          <h1>Sign in</h1>
          <p>Manage your gateway and traffic policies.</p>
          <form
            onSubmit={async (e) => {
              e.preventDefault();
              lock(true);
              try {
                await api(
                  "auth/login",
                  "POST",
                  Object.fromEntries(new FormData(e.currentTarget)),
                );
                user((await api("auth/me")).data);
                fail("");
              } catch {
                fail("Unable to sign in. Check your credentials or try later.");
              } finally {
                lock(false);
              }
            }}
          >
            <label>
              Username
              <input name="name" autoComplete="username" required />
            </label>
            <label>
              Password
              <input
                type="password"
                name="password"
                autoComplete="current-password"
                required
              />
            </label>
            {error && <p role="alert">{error}</p>}
            <button className="primary" disabled={busy}>
              Sign in <ArrowRight />
            </button>
          </form>
        </article>
      </div>
    );
  const data = rows.filter((r) =>
    JSON.stringify(r).toLowerCase().includes(filter.toLowerCase()),
  );
  if (sort)
    data.sort(
      (a, b) =>
        show(a[sort]).localeCompare(show(b[sort]), undefined, {
          numeric: true,
        }) * (reverse ? -1 : 1),
    );
  const columns = [...new Set(rows.flatMap((x) => Object.keys(x)))].filter(
    (k) =>
      !["id"].includes(k) || !["request-logs", "audit-logs"].includes(path),
  );
  const name =
    templates[type] && type !== "keys" && type !== "users" ? "id" : "name";
  const copy = async (v: string) => {
    try {
      await navigator.clipboard.writeText(v);
      note("Copied to clipboard");
    } catch {
      note("Copy is unavailable. Select the value manually.");
    }
  };
  return (
    <div className="shell">
      <aside className={open ? "open" : ""}>
        {brand}
        <nav>
          {pages.map(([text, url, Icon], i) =>
            !admin && adminOnly.includes(url) ? null : (
              <div key={url}>
                {[0, 2, 6, 9].includes(i) && (
                  <small>
                    {
                      (
                        {
                          0: "Monitor",
                          2: "Gateway",
                          6: "Policies",
                          9: "Operations",
                        } as Row
                      )[i]
                    }
                  </small>
                )}
                <a
                  href={"#" + url}
                  onClick={() => toggle(false)}
                  aria-current={path === url ? "page" : undefined}
                >
                  <Icon />
                  {text}
                </a>
              </div>
            ),
          )}
        </nav>
        <div className="account">
          <b>{me.name[0].toUpperCase()}</b>
          <span>
            {me.name}
            <small>{me.role}</small>
          </span>
          <button
            aria-label="Sign out"
            onClick={async () => {
              await api("auth/logout", "POST", {});
              toggle(false);
              note("");
              setRows([]);
              state(undefined);
              setTotals(undefined);
              stats(undefined);
              series([]);
              reveal("");
              editor(undefined);
              user(null);
            }}
          >
            <LogOut />
          </button>
        </div>
      </aside>
      <section>
        <header>
          <button
            className="menu"
            aria-label="Navigation"
            onClick={() => toggle(!open)}
          >
            <Menu />
          </button>
          <strong>Gateway</strong>
          <ChevronRight />
          {title}
          <div className="spacer" />
          <span className="status">
            <Radio />
            {error ? "Stale" : live ? "Live" : "Polling"}
          </span>
          <small>{last}</small>
          <button aria-label="Refresh" onClick={() => refresh((x) => x + 1)}>
            <RefreshCw />
          </button>
        </header>
        <main>
          <div className="row">
            <div>
              <h1>{title}</h1>
              <small>
                Revision {health?.applied ?? "—"} of {health?.desired ?? "—"} ·
                Last check {health?.stale_seconds ?? "—"} s ago
              </small>
            </div>
            {overview || type === "request-logs" ? (
              <select
                aria-label="Time range"
                value={minutes}
                onChange={(e) => range(+e.target.value)}
              >
                <option value="15">Last 15 minutes</option>
                <option value="60">Last hour</option>
                <option value="240">Last 4 hours</option>
              </select>
            ) : templates[type] && canEdit ? (
              <button
                className="primary"
                onClick={() => {
                  note("");
                  editor({ tag: tag.current });
                }}
              >
                <Plus />
                Add {type === "instances" ? "instance" : title?.toLowerCase()}
              </button>
            ) : null}
          </div>
          {error && <p role="alert">{error} · Data unavailable or stale</p>}
          {message && !edit && <p role="status">{message}</p>}
          {secret && (
            <article className="notice">
              <h3>Save this key now</h3>
              <p>You can only view the secret once.</p>
              <code>{secret}</code>
              <footer>
                <button onClick={() => copy(secret)}>Copy key</button>
                <button onClick={() => reveal("")}>Dismiss</button>
              </footer>
            </article>
          )}
          {overview && (
            <>
              {canEdit && (
                <div className="steps">
                  <a href="#services">1 · Add service & instances</a>
                  <ChevronRight />
                  <a href="#routes">2 · Publish route</a>
                  {admin && (
                    <>
                      <ChevronRight />
                      <a href="#keys">3 · Issue API key</a>
                    </>
                  )}
                </div>
              )}
              <article>
                <div className="row">
                  <h3>All replicas</h3>
                  <small>Prometheus · estimated over {minutes} min</small>
                </div>
                {totals ? (
                  <div className="totals">
                    {Object.entries(totals).map(([k, v]) => (
                      <div key={k}>
                        <small>{label(k)}</small>
                        <b>{show(v)}</b>
                      </div>
                    ))}
                  </div>
                ) : (
                  <p>Aggregate metrics unavailable</p>
                )}
              </article>
              <div className="kpis">
                {[
                  ["Sampled requests", summary?.requests],
                  ["Sampled errors", summary?.errors],
                  [
                    "p95 latency",
                    summary
                      ? show(summary.percentiles_ms[1]) + " ms"
                      : undefined,
                  ],
                  [
                    "Closed circuits",
                    health
                      ? health.instances.filter(
                          (x: Row) => x.state === "closed",
                        ).length +
                        " / " +
                        health.instances.length
                      : undefined,
                  ],
                ].map(([k, v]) => (
                  <article key={k}>
                    <small>{k}</small>
                    <strong>{v ?? "—"}</strong>
                  </article>
                ))}
              </div>
              <div className="charts">
                <Chart rows={history} title="Requests per sampled minute" />
                <Chart rows={history} title="p95 latency" p95 />
              </div>
            </>
          )}
          {path === "config/revisions" && (
            <article className="row">
              <span>
                Publish an earlier configuration as a new revision. Credentials
                are unchanged.
              </span>
              <a href="/api/v1/docs/">API reference</a>
            </article>
          )}
          {type === "routes" && (
            <p>
              Publish after validation. Copy the curl command and set NEXUS_KEY
              in your shell.
            </p>
          )}
          <article className="table">
            <div className="row">
              <h3>{overview ? "By route · samples" : title}</h3>
              <div className="search">
                <Search />
                <input
                  aria-label="Filter page"
                  placeholder="Filter this page"
                  value={filter}
                  onChange={(e) => find(e.target.value)}
                />
              </div>
            </div>
            <div className="scroll">
              {loading ? (
                <p className="blank">Loading…</p>
              ) : !data.length ? (
                <p className="blank">
                  {error
                    ? "Unavailable"
                    : filter
                      ? "No matching records"
                      : "No records in this view"}
                </p>
              ) : (
                <table>
                  <thead>
                    <tr>
                      <th>Actions</th>
                      {columns.map((k) => (
                        <th key={k}>
                          <button
                            onClick={() => {
                              flip(sort === k && !reverse);
                              order(k);
                            }}
                          >
                            {label(k)}
                            {k === sort ? (reverse ? " ↓" : " ↑") : ""}
                          </button>
                        </th>
                      ))}
                    </tr>
                  </thead>
                  <tbody>
                    {data.map((r, i) => {
                      const url = path + "/" + r.id;
                      return (
                        <tr key={r.id ?? i}>
                          <td>
                            <div className="actions">
                              {type === "services" && (
                                <a href={"#" + url + "/instances"}>Instances</a>
                              )}
                              {type === "routes" && (
                                <button onClick={() => copy(curl(r))}>
                                  <Copy />
                                  curl
                                </button>
                              )}
                              {canEdit && templates[type] && (
                                <>
                                  {type !== "keys" && (
                                    <button
                                      onClick={() => {
                                        note("");
                                        editor({ item: r, tag: tag.current });
                                      }}
                                    >
                                      Edit
                                    </button>
                                  )}
                                  {type === "routes" && (
                                    <>
                                      <button
                                        onClick={() =>
                                          mutate(
                                            url +
                                              (r.disabled
                                                ? "/enable"
                                                : "/disable"),
                                            "POST",
                                          )
                                        }
                                      >
                                        {r.disabled ? "Enable" : "Disable"}
                                      </button>
                                      <button
                                        onClick={() =>
                                          confirm(
                                            "Invalidate related cache entries?",
                                          ) && mutate(url + "/purge", "POST")
                                        }
                                      >
                                        Purge
                                      </button>
                                    </>
                                  )}
                                  {type === "keys" && !r.revoked && (
                                    <button
                                      onClick={() =>
                                        confirm(
                                          "Replace this key immediately?",
                                        ) && mutate(url + "/rotate", "POST")
                                      }
                                    >
                                      Rotate
                                    </button>
                                  )}
                                  {!r.revoked && (
                                    <button
                                      className="danger"
                                      onClick={() =>
                                        confirm("Remove " + r[name] + "?") &&
                                        mutate(url, "DELETE")
                                      }
                                    >
                                      {type === "keys" ? "Revoke" : "Remove"}
                                    </button>
                                  )}
                                </>
                              )}
                              {type === "config/revisions" && (
                                <button
                                  onClick={() =>
                                    confirm("Restore revision " + r.id + "?") &&
                                    mutate(url + "/rollback", "POST")
                                  }
                                >
                                  Roll back
                                </button>
                              )}
                              <button
                                onClick={() => note(JSON.stringify(r, null, 2))}
                              >
                                Details
                              </button>
                            </div>
                          </td>
                          {columns.map((k) => (
                            <td key={k}>{show(r[k])}</td>
                          ))}
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              )}
            </div>
            {!overview && type !== "health/upstreams" && (
              <footer>
                <small>
                  {rows.length ? offset + 1 : 0}–{offset + rows.length}
                </small>
                <button disabled={!offset} onClick={() => page(offset - 25)}>
                  Previous
                </button>
                <button
                  disabled={rows.length < 25}
                  onClick={() => page(offset + 25)}
                >
                  Next
                </button>
              </footer>
            )}
          </article>
          {overview && (
            <small>
              <Clock3 /> Successes sampled at 25%. All errors eligible. See
              Grafana for complete counters.
            </small>
          )}
        </main>
      </section>
      {edit && (
        <Editor
          type={type}
          item={edit.item}
          error={message}
          busy={busy}
          save={(v) =>
            mutate(
              path + (edit.item ? "/" + edit.item.id : ""),
              edit.item ? "PUT" : "POST",
              v,
              edit.tag,
            )
          }
          close={() => {
            editor(undefined);
            note("");
          }}
        />
      )}
    </div>
  );
}
createRoot(document.getElementById("root")!).render(<App />);
