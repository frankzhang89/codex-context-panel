import React, { useState, useEffect, useRef } from "react";
import { createRoot } from "react-dom/client";
import { App } from "@modelcontextprotocol/ext-apps";
import * as echarts from "echarts/core";
import { BarChart } from "echarts/charts";
import {
  GridComponent,
  TooltipComponent,
  MarkLineComponent,
} from "echarts/components";
import { CanvasRenderer } from "echarts/renderers";
import "./style.css";

echarts.use([
  BarChart,
  GridComponent,
  TooltipComponent,
  MarkLineComponent,
  CanvasRenderer,
]);
const bridge = new App({ name: "codex-context-panel", version: "0.1.2" }, {});
const connected = bridge.connect();
connected.catch(() => {});
type Params = Record<string, string | number | boolean>;
type Counts = {
  Total: number;
  Input: number;
  Cached: number;
  Output: number;
  Responses: number;
  Turns: number;
  Tools: number;
  Covered: number;
  CoveredInput: number;
  Opening: number;
  Unassigned: number;
};
type Row = Counts & {
  ID: string;
  Project: string;
  Title?: string;
  Model: string;
  Time: string;
};
type Sample = {
  ID: string;
  Time: string;
  Kind: string;
  Source: string;
  Window?: number;
  Model: string;
  Turn: string;
  Usage: Partial<
    Record<
      | "input_tokens"
      | "cached_input_tokens"
      | "output_tokens"
      | "reasoning_output_tokens"
      | "cache_write_input_tokens"
      | "total_tokens",
      number
    >
  >;
};
type Result = {
  InputDelta?: number;
  AfterCompaction: boolean;
  State: string;
  Updated: string;
  Revision: number;
  TitlesRevision: number;
  SessionTitle?: string;
  Issues: number;
  Latest?: Sample;
  Summary: Counts;
  Rows: Row[] | null;
  Days: Row[] | null;
  Trend: Sample[] | null;
  Events: Sample[] | null;
  Next: number;
};
async function read(name: string, args: Params = {}): Promise<Result> {
  await connected;
  const v = await bridge.callServerTool({ name, arguments: args });
  if (v.isError || !v.structuredContent)
    throw Error("Check the plugin connection or select the session again.");
  return v.structuredContent as Result;
}
const num = (n?: number) => (n == null ? "—" : n.toLocaleString("en"));
const sessionLabel = (r: Row) => [r.Project, r.Title || r.ID].filter(Boolean).join(" / ");
const percent = (a?: number, b?: number) =>
  a == null || !b
    ? "—"
    : ((100 * a) / b).toLocaleString("en", { maximumFractionDigits: 2 }) +
      "%";
const clock = (s?: string) => (s ? new Date(s).toLocaleString("en") : "—");
function useRead(
  name: string,
  args: Params,
  version: string,
): { value?: Result; error?: string } {
  // Scope results to the request and index version so a late reply cannot overwrite a newer view.
  const key = JSON.stringify([name, args, version]);
  const [saved, set] = useState<{
    key: string;
    value?: Result;
    error?: string;
  }>({ key: "" });
  useEffect(() => {
    let active = true;
    if (name)
      read(name, args).then(
        (value) => active && set({ key, value }),
        () =>
          active && set({ key, error: "Could not load data. Refresh or select the session again." }),
      );
    return () => {
      active = false;
    };
  }, [key]);
  return saved.key === key ? saved : {};
}
function Chart({
  result,
  detail,
  select,
}: {
  result: Result;
  detail: boolean;
  select: (turn: string) => void;
}) {
  const ref = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!ref.current) return;
    const chart = echarts.init(ref.current);
    const samples = result.Trend ?? [];
    const days = result.Days ?? [];
    const u = samples.map((v) => v.Usage);
    const labels = detail
      ? samples.map((_, i) => String(i + 1))
      : days.map((v) => v.ID);
    const series = detail
      ? [
          {
            name: "Cache reads",
            stack: "input",
            data: u.map((x) => x.cached_input_tokens ?? null),
          },
          {
            name: "Uncached input",
            stack: "input",
            data: u.map((x) =>
              x.input_tokens != null && x.cached_input_tokens != null
                ? x.input_tokens - x.cached_input_tokens
                : null,
            ),
          },
          {
            name: "Output",
            data: u.map((x) => x.output_tokens ?? null),
            markLine: {
              symbol: "none",
              data: samples.flatMap((v, i) =>
                v.Kind === "compaction"
                  ? [{ xAxis: i, name: "Compaction", label: { formatter: "Compaction" } }]
                  : [],
              ),
            },
          },
        ]
      : [{ name: "Tokens", data: days.map((v) => v.Total) }];
    chart.setOption({
      color: ["#07857c", "#79bdb6", "#b78143"],
      tooltip: { trigger: "axis", renderMode: "richText" },
      grid: { left: 58, right: 18, top: 20, bottom: 32 },
      xAxis: { type: "category", data: labels },
      yAxis: { type: "value", splitNumber: 3 },
      series: series.map((x) => ({ ...x, type: "bar", barMaxWidth: 28 })),
    });
    chart.on("click", (p) => {
      const s = samples[p.dataIndex];
      if (detail && s?.Turn) select(s.Turn);
    });
    const observer = new ResizeObserver(() => chart.resize());
    observer.observe(ref.current);
    return () => {
      observer.disconnect();
      chart.dispose();
    };
  }, [result, detail, select]);
  return (
    <div
      className="chart"
      ref={ref}
      aria-label={detail ? "Input and output tokens by request" : "Daily token usage"}
    />
  );
}
function Pager({
  cursor,
  next,
  change,
}: {
  cursor: number;
  next?: number;
  change: (v: number) => void;
}) {
  return (
    <div className="pager">
      {cursor > 0 && (
        <button onClick={() => change(Math.max(0, cursor - 50))}>Previous</button>
      )}
      {!!next && <button onClick={() => change(next)}>Next</button>}
    </div>
  );
}
function Responses({
  thread,
  turn,
  childrenOn,
  version,
}: {
  thread: string;
  turn: string;
  childrenOn: boolean;
  version: string;
}) {
  const [cursor, set] = useState(0);
  const { value, error } = useRead(
    "get_turn",
    { thread, turn, children: childrenOn, cursor },
    version,
  );
  return (
    <section>
      {error ??
        (value
          ? (value.Events ?? []).map((e, i) => (
              <article key={i}>
                <b>
                  {e.ID || "Response"} · {e.Model}
                </b>
                <small>
                  {clock(e.Time)} · {e.Source}
                </small>
                <p>
                  Input {num(e.Usage.input_tokens)} · Cache reads{" "}
                  {num(e.Usage.cached_input_tokens)} · Cache writes{" "}
                  {num(e.Usage.cache_write_input_tokens)} · Uncached input{" "}
                  {num(
                    e.Usage.input_tokens != null &&
                      e.Usage.cached_input_tokens != null
                      ? e.Usage.input_tokens - e.Usage.cached_input_tokens
                      : undefined,
                  )}
                  {" · Output "}{num(e.Usage.output_tokens)} · Reasoning{" "}
                  {num(e.Usage.reasoning_output_tokens)}
                </p>
              </article>
            ))
          : "Loading responses…")}
      <Pager cursor={cursor} next={value?.Next} change={set} />
    </section>
  );
}
const states: Record<string, string> = {
  waiting: "Waiting for logs. Check the log directory or start a local Codex session.",
  indexing: "Indexing session logs…",
  permission: "Access denied. Check read permissions for the log directory.",
  partial: "Some logs could not be read. Check the log source and refresh.",
};
function Panel() {
  const [detail, view] = useState(document.body.dataset.view === "thread"),
    [thread, choose] = useState(""),
    [turn, expand] = useState(""),
    [childrenOn, include] = useState(false),
    [cursor, page] = useState(0),
    [listPage, listAt] = useState(0);
  const [filters, filter] = useState({
    from: "",
    to: "",
    project: "",
    model: "",
    zone: Intl.DateTimeFormat().resolvedOptions().timeZone,
  });
  const [status, setStatus] = useState<Result>(),
    [stale, mark] = useState(false),
    [refresh, bump] = useState(0);
  useEffect(() => {
    let active = true,
      busy = false;
    // Poll the inexpensive status tool while visible. A new revision triggers the data queries.
    async function poll() {
      if (document.hidden || busy) return;
      busy = true;
      try {
        const s = await read("get_status");
        if (active) {
          setStatus(s);
          mark(false);
        }
      } catch {
        if (active) mark(true);
      } finally {
        busy = false;
      }
    }
    poll();
    const timer = setInterval(poll, 1000);
    document.addEventListener("visibilitychange", poll);
    return () => {
      active = false;
      clearInterval(timer);
      document.removeEventListener("visibilitychange", poll);
    };
  }, [refresh]);
  const version = [status?.Revision, status?.TitlesRevision, status?.State, refresh].join("-");
  const listing = useRead(
    detail ? "list_sessions" : "",
    { cursor: listPage },
    version,
  );
  const data = useRead(
    detail ? (thread ? "get_session" : "") : "get_overview",
    detail ? { thread, children: childrenOn, cursor } : { ...filters, cursor },
    version,
  );
  const value = data.value,
    s = value?.Summary,
    last = value?.Latest;
  function session(id: string) {
    choose(id);
    expand("");
    page(0);
    view(true);
  }
  return (
    <main>
      <header>
        <h1>Codex Context Monitor</h1>
        <button onClick={() => bump(refresh + 1)}>Refresh</button>
      </header>
      <nav>
        {["Overview", "Current session"].map((n, i) => (
          <button
            key={n}
            aria-pressed={detail === !!i}
            onClick={() => {
              view(!!i);
              page(0);
            }}
          >
            {n}
          </button>
        ))}
      </nav>
      {stale && <aside role="alert">Data is out of date. Reconnect the plugin or refresh.</aside>}
      {status && states[status.State] && <aside>{states[status.State]}</aside>}
      {detail ? (
        <div className="filters">
          <label>
            Session (manual selection)
            <select value={thread} onChange={(e) => session(e.target.value)}>
              <option value="">Select a session…</option>
              {thread && !listing.value?.Rows?.some((v) => v.ID === thread) && (
                <option value={thread} title={thread}>{value?.SessionTitle || thread}</option>
              )}
              {listing.value?.Rows?.map((r) => (
                <option key={r.ID} value={r.ID} title={r.ID}>
                  {sessionLabel(r)}
                </option>
              ))}
            </select>
          </label>
          <Pager cursor={listPage} next={listing.value?.Next} change={listAt} />
          <label>
            <input
              type="checkbox"
              checked={childrenOn}
              onChange={(e) => {
                include(e.target.checked);
                expand("");
                page(0);
              }}
            />
            Include linked subagents
          </label>
        </div>
      ) : (
        <div className="filters">
          {Object.entries({
            from: "Start date",
            to: "End date",
            zone: "Time zone",
            project: "Project",
            model: "Model",
          }).map(([k, label]) => (
            <label key={k}>
              {label}
              <input
                type={k === "from" || k === "to" ? "date" : "text"}
                value={filters[k as keyof typeof filters]}
                onChange={(e) => {
                  filter({ ...filters, [k]: e.target.value });
                  page(0);
                }}
              />
            </label>
          ))}
        </div>
      )}
      {data.error || listing.error ? (
        <aside role="alert">{data.error || listing.error}</aside>
      ) : value && s ? (
        <>
          <small>
            {detail ? (last?.Model || "Unknown model") + " · " : ""}Index updated{" "}
            {clock(value.Updated)}
          </small>
          <div className="hero">
            <small>{detail ? "Latest request input" : "Total usage"}</small>
            <strong>
              {num(detail ? last?.Usage.input_tokens : s.Total)} <em>tokens</em>
            </strong>
            {detail && (
              <span>
                Effective window {num(last?.Window)} · Estimated context usage{" "}
                {percent(last?.Usage.input_tokens, last?.Window)} · Sampled{" "}
                {clock(last?.Time)}
                {value.AfterCompaction && " · Waiting for a sample after compaction"}
                <small>
                  Cache reads {num(last?.Usage.cached_input_tokens)} · Context
                  change {num(value.InputDelta)}
                </small>
              </span>
            )}
          </div>
          <div className="stats">
            {Object.entries({
              "Total tokens": num(s.Total),
              "User turns": num(s.Turns),
              "Recorded responses": num(s.Responses),
              "Tool calls": num(s.Tools),
              "Cache hit rate": percent(s.Cached, s.CoveredInput),
            }).map(([k, v]) => (
              <div key={k}>
                <small>{k}</small>
                <b>{v}</b>
              </div>
            ))}
          </div>
          {(value.Issues > 0 ||
            s.Covered < s.Responses ||
            s.Opening > 0 ||
            s.Unassigned > 0) && (
            <aside>
              Partial data · Cache field coverage {s.Covered}/{s.Responses} · Opening balance{" "}
              {num(s.Opening)} · Unassigned {num(s.Unassigned)} · Issues{" "}
              {value.Issues}
            </aside>
          )}
          <h2>{detail ? "Context usage over time" : "Daily usage"}</h2>
          {detail && <small>Input is split into cache reads and uncached tokens. Output is shown separately.</small>}
          <Chart result={value} detail={detail} select={expand} />
          <h2>{detail ? "Usage by turn" : "Sessions by usage"}</h2>
          <div className="row heading">
            <span>{detail ? "Turn" : "Project / Session"}</span>
            <span>Responses</span>
            <span>Total tokens</span>
          </div>
          {(value.Rows ?? []).map((r, i) => (
            <React.Fragment key={r.ID}>
              <button
                className="row"
                onClick={() =>
                  detail ? expand(turn === r.ID ? "" : r.ID) : session(r.ID)
                }
              >
                <span title={detail ? undefined : r.Title ? `${sessionLabel(r)}\n${r.ID}` : r.ID}>
                  {detail
                    ? r.ID
                      ? "Turn " + (s.Turns - cursor - i) + " · " + r.ID
                      : "Unassigned"
                    : sessionLabel(r)}
                </span>
                <span>{num(r.Responses)}</span>
                <b>{num(r.Total)}</b>
              </button>
              {detail && turn !== "" && turn === r.ID && (
                <Responses
                  thread={thread}
                  turn={turn}
                  childrenOn={childrenOn}
                  version={version}
                />
              )}
            </React.Fragment>
          ))}
          {!value.Rows?.length && <p>No records match the current filters.</p>}
          <Pager cursor={cursor} next={value.Next} change={page} />
        </>
      ) : (
        <p>
          {detail && !thread
            ? "Select an indexed session to see usage by turn."
            : "Loading usage…"}
        </p>
      )}
    </main>
  );
}
createRoot(document.getElementById("root")!).render(<Panel />);
