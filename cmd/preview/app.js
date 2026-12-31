const get = (id) => document.getElementById(id);
const send = get("send");
const message = get("message");
const historyRows = get("history");
let first = true;
send.onclick = async () => {
  send.disabled = true;
  message.textContent = "Waiting for the gateway…";
  document
    .querySelectorAll(".active")
    .forEach((el) => el.classList.remove("active"));
  const start = performance.now();
  let remaining = 0;
  try {
    const response = await fetch("/demo", {
      credentials: "omit",
      cache: "no-store",
      signal: AbortSignal.timeout(10000),
    });
    const data = await response.json();
    const time = Math.round(performance.now() - start);
    if (response.ok && ["demo1", "demo2"].includes(data.id)) {
      get(data.id).classList.add("active");
      get("path" + data.id.slice(-1)).classList.add("active");
      message.textContent =
        data.id + " responded in " + time + " ms · HTTP 200";
    } else if (response.status === 429) {
      remaining = Number(response.headers.get("Retry-After")) || 1;
    } else message.textContent = "Sample unavailable. Please try again.";
    if (first) {
      historyRows.replaceChildren();
      first = false;
    }
    const row = historyRows.insertRow(0);
    for (const value of [
      new Date().toLocaleTimeString(),
      response.status,
      data.id ?? "—",
      data.counter ?? "—",
      time + " ms",
    ])
      row.insertCell().textContent = value;
    row.cells[1].className = response.ok ? "ok" : "error";
    if (historyRows.rows.length > 10) historyRows.deleteRow(10);
  } catch {
    message.textContent = "Connection interrupted. Please try again.";
  }
  if (remaining > 0) {
    const update = () => {
      if (remaining <= 0) {
        clearInterval(t);
        send.disabled = false;
        message.textContent =
          "The shared window has reset. Try another request.";
      } else
        message.textContent =
          "HTTP 429 · Shared limit reached. Retry in " + remaining-- + " s.";
    };
    const t = setInterval(update, 1000);
    update();
  } else send.disabled = false;
};
