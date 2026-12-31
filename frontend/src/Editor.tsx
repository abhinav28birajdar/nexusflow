import { useEffect, useState, useRef } from "react";
import { X } from "lucide-react";
import { templates, choices, label, type Row } from "./model";
export function Editor({
  type,
  item,
  save,
  close,
  error,
  busy,
}: {
  type: string;
  item?: Row;
  save: (data: Row) => Promise<void>;
  close: () => void;
  error: string;
  busy: boolean;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const [data, set] = useState<Row>({ ...templates[type], ...item });
  const [dirty, mark] = useState(false);
  const [advanced, json] = useState(
    JSON.stringify(
      Object.fromEntries(
        Object.entries(data).filter(([k]) => !(k in templates[type])),
      ),
      null,
      2,
    ),
  );
  const [message, warn] = useState("");
  useEffect(() => {
    dialog.current?.showModal();
  }, []);
  useEffect(() => {
    const before = (e: BeforeUnloadEvent) => {
      if (dirty) e.preventDefault();
    };
    window.addEventListener("beforeunload", before);
    return () => window.removeEventListener("beforeunload", before);
  }, [dirty]);
  const cancel = () => {
    if (!dirty || confirm("Discard unsaved changes?")) close();
  };
  return (
    <dialog
      ref={dialog}
      onCancel={(e) => {
        e.preventDefault();
        cancel();
      }}
    >
      <form
        onChange={() => mark(true)}
        onSubmit={async (e) => {
          e.preventDefault();
          warn("");
          let v = { ...data };
          if (type === "routes") {
            try {
              v = {
                ...JSON.parse(advanced),
                ...Object.fromEntries(
                  Object.entries(v).filter(([k]) => k in templates.routes),
                ),
              };
            } catch {
              warn("Check the advanced JSON.");
              return;
            }
            if (v.public) v.scope = "";
            if (!v.public && !v.scope) {
              warn("Enter a scope or explicitly enable public access.");
              return;
            }
          }
          if (type === "instances") delete v.service;
          if (type === "users" && item) {
            delete v.id;
            delete v.name;
            if (!v.password) delete v.password;
          }
          for (const k of ["methods", "scopes"])
            if (typeof v[k] === "string")
              v[k] = v[k].split(",").map((x: string) => x.trim());
          await save(v);
        }}
      >
        <div className="row">
          <h2>
            {item ? "Edit" : "Add"}{" "}
            {label(type.split("/").pop()!).toLowerCase()}
          </h2>
          <button type="button" onClick={cancel} aria-label="Close">
            <X />
          </button>
        </div>
        <div className="fields">
          {Object.entries(templates[type]).map(([k, base]) => {
            const options =
              k === "scope" && type.includes("rate-limits")
                ? ["ip", "key", "route", "user", "global"]
                : choices[k];
            const update = (x: any) => set({ ...data, [k]: x });
            return (
              <label key={k}>
                {label(k)}
                {options ? (
                  <select
                    value={data[k]}
                    onChange={(e) => update(e.target.value)}
                  >
                    {options.map((x) => (
                      <option key={x}>{x}</option>
                    ))}
                  </select>
                ) : typeof base === "boolean" ? (
                  <input
                    type="checkbox"
                    checked={data[k]}
                    onChange={(e) => update(e.target.checked)}
                  />
                ) : (
                  <input
                    type={
                      k === "password"
                        ? "password"
                        : typeof base === "number"
                          ? "number"
                          : "text"
                    }
                    pattern={
                      k === "id" || k === "name"
                        ? "[a-z][a-z0-9_\\-]{0,47}"
                        : undefined
                    }
                    required={
                      [
                        "id",
                        "name",
                        "service",
                        "path",
                        "methods",
                        "scopes",
                        "url",
                      ].includes(k) ||
                      (k === "password" && !item)
                    }
                    disabled={!!item && ["id", "name"].includes(k)}
                    minLength={k === "password" ? 12 : undefined}
                    value={data[k]}
                    onChange={(e) =>
                      update(
                        typeof base === "number"
                          ? Number(e.target.value)
                          : e.target.value,
                      )
                    }
                  />
                )}
              </label>
            );
          })}
        </div>
        {type === "routes" && (
          <details>
            <summary>Advanced header, query and JSON rules</summary>
            <textarea
              aria-label="Advanced rules"
              rows={6}
              value={advanced}
              onChange={(e) => json(e.target.value)}
            />
          </details>
        )}
        {(error || message) && <p role="alert">{message || error}</p>}
        <footer>
          <button type="button" onClick={cancel}>
            Cancel
          </button>
          <button className="primary" disabled={busy}>
            Save changes
          </button>
        </footer>
      </form>
    </dialog>
  );
}
