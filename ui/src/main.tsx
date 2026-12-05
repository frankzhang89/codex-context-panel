import React, { useState, useEffect, useRef, useCallback } from "react";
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
import { formatTokens, tokenUnits, type TokenUnit } from "./token-format";
import "./style.css";

echarts.use([
  BarChart,
  GridComponent,
  TooltipComponent,
  MarkLineComponent,
  CanvasRenderer,
]);
const bridge = new App({ name: "codex-context-panel", version: "0.2.1" }, {});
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
type UsageBreakdown = {
  Input?: number;
  Cached?: number;
  Uncached?: number;
  Output?: number;
  Thinking?: number;
  Response?: number;
  Unsplit?: number;
  Partial?: boolean;
};
type Day = Row & { Breakdown?: UsageBreakdown };
type UsageColumn = {
  label: string;
  total?: number;
  breakdown?: UsageBreakdown;
  cacheHitRate: string;
  partialCacheCoverage?: boolean;
};
const tokenColors = {
  total: "#64748b",
  input: "#5498f5",
  cached: "#56d6a5",
  uncached: "#f77796",
  output: "#ae87ee",
  unknown: "#9ca3af",
  hitRate: "#21875b",
};
type Sample = {
  ID: string;
  Thread: string;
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
type TurnAction = {
  Step: number;
  Thread: string;
  Turn: string;
  Name: string;
  ResponseID?: string;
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
  SummaryBreakdown?: UsageBreakdown;
  Rows: Row[] | null;
  Days: Day[] | null;
  Trend: Sample[] | null;
  Events: Sample[] | null;
  ResponseActions?: TurnAction[];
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
const systemZone = Intl.DateTimeFormat().resolvedOptions().timeZone;
const localTime = new Intl.DateTimeFormat("en", {
  timeZone: systemZone,
  hour: "2-digit",
  minute: "2-digit",
  second: "2-digit",
  hourCycle: "h23",
});
const localDate = new Intl.DateTimeFormat("en", {
  timeZone: systemZone,
  year: "numeric",
  month: "short",
  day: "numeric",
});
function clock(value?: string) {
  const stamp = value ? Date.parse(value) : NaN;
  if (!Number.isFinite(stamp)) return "—";
  return `${localDate.format(stamp)}, ${localTime.format(stamp)}`;
}

function tokenCount(n?: number, total?: number): number | undefined {
  return n != null && Number.isInteger(n) && n >= 0 && (total == null || n <= total)
    ? n
    : undefined;
}

function requestBreakdown(u: Sample["Usage"]): UsageBreakdown {
  const input = tokenCount(u.input_tokens);
  const output = tokenCount(u.output_tokens);
  const cached = tokenCount(u.cached_input_tokens, input);
  const thinking = tokenCount(u.reasoning_output_tokens, output);
  return {
    Input: input,
    Cached: cached,
    Uncached: input != null && cached != null ? input - cached : undefined,
    Output: output,
    Thinking: thinking,
    Response: output != null && thinking != null ? output - thinking : undefined,
  };
}

function usageSegments(column: UsageColumn | null) {
  const cached = column?.breakdown?.Cached ?? null;
  const uncached = column?.breakdown?.Uncached ?? null;
  const output = column?.breakdown?.Output ?? null;
  const known = (cached ?? 0) + (uncached ?? 0) + (output ?? 0);
  const total = column?.total;
  if (total != null && known > total) {
    return { cached: null, uncached: null, output: null, unknown: total, inconsistent: true };
  }
  return {
    cached,
    uncached,
    output,
    unknown: total != null && total > known ? total - known : null,
    inconsistent: false,
  };
}

function usageTooltip(column: UsageColumn, incomplete: boolean, unit: TokenUnit) {
  const usage = column.breakdown ?? {};
  const tokens = (value?: number) => formatTokens(value, unit);
  const content = document.createElement("div");
  content.className = "usage-tooltip";
  const heading = document.createElement("strong");
  heading.textContent = column.label;
  content.append(heading);
  const rows = [
    ["Total tokens", tokens(column.total), tokenColors.total],
    ["Input", tokens(usage.Input), tokenColors.input],
    ["Cached input", tokens(usage.Cached), tokenColors.cached, true],
    ["Uncached input", tokens(usage.Uncached), tokenColors.uncached, true],
    ["Output", tokens(usage.Output), tokenColors.output],
    ["Thinking", tokens(usage.Thinking), tokenColors.output, true],
    ["Response", tokens(usage.Response), tokenColors.output, true],
    ["Cache hit rate", column.cacheHitRate, tokenColors.hitRate],
  ] as const;
  for (const [name, value, color, indent] of rows) {
    const row = document.createElement("div");
    const field = document.createElement("span");
    field.className = indent ? "usage-tooltip-label usage-tooltip-detail" : "usage-tooltip-label";
    const swatch = document.createElement("span");
    swatch.className = "usage-tooltip-swatch";
    swatch.style.backgroundColor = color;
    swatch.setAttribute("aria-hidden", "true");
    field.append(swatch, name);
    const count = document.createElement("span");
    count.textContent = value;
    row.append(field, count);
    content.append(row);
  }
  const notices = [
    incomplete && "Some usage lacks a breakdown.",
    column.partialCacheCoverage && column.cacheHitRate !== "—" && "Cache hit rate uses recorded inputs.",
  ].filter(Boolean);
  for (const message of notices) {
    const notice = document.createElement("em");
    notice.textContent = String(message);
    content.append(notice);
  }
  return content;
}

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
  unit,
}: {
  result: Result;
  detail: boolean;
  select: (turn: string) => void;
  unit: TokenUnit;
}) {
  const ref = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!ref.current) return;
    const chart = echarts.init(ref.current);
    const samples = result.Trend ?? [];
    const days = result.Days ?? [];
    const columns: (UsageColumn | null)[] = detail
      ? samples.map((sample, index) => {
          if (sample.Kind === "compaction") return null;
          const breakdown = requestBreakdown(sample.Usage);
          const { Input, Output, Cached } = breakdown;
          const total = tokenCount(sample.Usage.total_tokens)
            ?? (Input != null && Output != null ? Input + Output : undefined);
          return {
            label: `Request ${index + 1}`,
            total,
            breakdown,
            cacheHitRate: percent(Cached, Input),
          };
        })
      : days.map((day) => ({
          label: day.ID,
          total: tokenCount(day.Total),
          breakdown: day.Breakdown,
          cacheHitRate: percent(tokenCount(day.Cached, day.CoveredInput), tokenCount(day.CoveredInput)),
          partialCacheCoverage: day.Covered < day.Responses || day.Opening > 0 || day.Unassigned > 0,
        }));
    const labels = detail
      ? samples.map((_, i) => String(i + 1))
      : days.map((v) => v.ID);
    const segments = columns.map(usageSegments);
    const categories = [
      ["cached", "Cached input"],
      ["uncached", "Uncached input"],
      ["output", "Output"],
      ["unknown", "Unclassified"],
    ] as const;
    const series = categories.map(([key, name]) => ({
      name,
      type: "bar",
      stack: "tokens",
      barMaxWidth: 28,
      itemStyle: { color: tokenColors[key] },
      data: segments.map((segment) => segment[key]),
      markLine: detail && key === "output" ? {
        symbol: "none",
        lineStyle: { color: tokenColors.total },
        data: samples.flatMap((sample, index) =>
          sample.Kind === "compaction"
            ? [{ xAxis: index, name: "Compaction", label: { formatter: "Compaction" } }]
            : [],
        ),
      } : undefined,
    }));
    chart.setOption({
      tooltip: {
        trigger: "axis",
        renderMode: "html",
        confine: true,
        padding: [6, 10],
        formatter: (points: { dataIndex: number }[]) => {
          const index = points[0]?.dataIndex;
          if (index == null) return "";
          const column = columns[index];
          if (!column) return samples[index]?.Kind === "compaction" ? "Compaction" : "";
          const segment = segments[index];
          const incomplete = !!column.breakdown?.Partial || segment.inconsistent || segment.unknown != null;
          return usageTooltip(column, incomplete, unit);
        },
      },
      grid: { left: 58, right: 18, top: 20, bottom: 32 },
      xAxis: { type: "category", data: labels },
      yAxis: {
        type: "value",
        splitNumber: 3,
        minInterval: 1,
        axisLabel: { formatter: (value: number) => formatTokens(value, unit) },
      },
      series,
    });
    chart.on("click", (p) => {
      const s = samples[p.dataIndex];
      if (detail && p.componentType === "series" && s?.Turn) select(s.Turn);
    });
    const observer = new ResizeObserver(() => chart.resize());
    observer.observe(ref.current);
    return () => {
      observer.disconnect();
      chart.dispose();
    };
  }, [result, detail, select, unit]);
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
  unit,
}: {
  thread: string;
  turn: string;
  childrenOn: boolean;
  version: string;
  unit: TokenUnit;
}) {
  const [cursor, set] = useState(0);
  const { value, error } = useRead(
    "get_turn",
    { thread, turn, children: childrenOn, cursor },
    version,
  );
  const tokens = (value?: number) => formatTokens(value, unit);
  if (error) return <section role="alert">{error}</section>;
  if (!value) return <section>Loading turn details…</section>;
  return (
    <section>
      {!value.Events?.length && <p>No responses recorded for this turn.</p>}
      {(value.Events ?? []).map((e, i) => {
        const actions = (value.ResponseActions ?? []).filter(
          (action) => action.Thread === e.Thread && action.Turn === e.Turn && action.ResponseID === e.ID,
        );
        return (
          <article key={i}>
            <b>
              {e.ID || "Response"} · {e.Model}
            </b>
            <small>
              {clock(e.Time)} · {e.Source}
            </small>
            <p>
              Input {tokens(e.Usage.input_tokens)} · Cache reads{" "}
              {tokens(e.Usage.cached_input_tokens)} · Cache writes{" "}
              {tokens(e.Usage.cache_write_input_tokens)} · Uncached input{" "}
              {tokens(requestBreakdown(e.Usage).Uncached)}
              {" · Output "}{tokens(e.Usage.output_tokens)} · Reasoning{" "}
              {tokens(e.Usage.reasoning_output_tokens)}
            </p>
            {!!actions.length && (
              <ul className="response-actions" aria-label="Response actions">
                {actions.map((action) => <li key={action.Step}>{action.Name}</li>)}
              </ul>
            )}
          </article>
        );
      })}
      <Pager cursor={cursor} next={value.Next} change={set} />
    </section>
  );
}
const states: Record<string, string> = {
  waiting: "Waiting for logs. Check the log directory or start a local Codex session.",
  indexing: "Indexing session logs…",
  permission: "Access denied. Check read permissions for the log directory.",
  partial: "Some logs could not be read. Check the log source and refresh.",
};
const refreshIntervals = { "1s": 1000, "5s": 5000, "10s": 10000, Off: 0 } as const;
type PanelPreferences = {
  interval: keyof typeof refreshIntervals;
  unit: TokenUnit;
};
const defaultPreferences: PanelPreferences = { interval: "1s", unit: "Exact" };
const preferencesKey = "codex-context-panel.preferences";

function readPreferences(): PanelPreferences {
  try {
    const saved: Partial<PanelPreferences> | null = JSON.parse(
      localStorage.getItem(preferencesKey) ?? "null",
    );
    return {
      interval: saved?.interval && Object.hasOwn(refreshIntervals, saved.interval)
        ? saved.interval : defaultPreferences.interval,
      unit: saved?.unit && tokenUnits.includes(saved.unit)
        ? saved.unit : defaultPreferences.unit,
    };
  } catch {
    return defaultPreferences;
  }
}

function Panel() {
  const [detail, view] = useState(document.body.dataset.view === "thread"),
    [thread, choose] = useState(""),
    [turn, expand] = useState(""),
    [childrenOn, include] = useState(false),
    [cursor, page] = useState(0),
    [listPage, listAt] = useState(0);
  const [sessionSort, setSessionSort] = useState("usage");
  const [filters, filter] = useState({
    from: "",
    to: "",
    project: "",
    model: "",
  });
  const [status, setStatus] = useState<Result>(),
    [stale, mark] = useState(false),
    [refresh, bump] = useState(0);
  const [preferences, setPreferences] = useState(readPreferences);
  const { interval, unit } = preferences;
  const tokens = (value?: number) => formatTokens(value, unit);
  useEffect(() => {
    try {
      localStorage.setItem(preferencesKey, JSON.stringify(preferences));
    } catch {
      // Some MCP hosts isolate the panel from browser storage.
    }
  }, [preferences]);

  const statusRequest = useRef<Promise<Result> | null>(null);
  const readStatus = useCallback(() => {
    const request = read("get_status");
    statusRequest.current = request;
    const release = () => {
      if (statusRequest.current === request) statusRequest.current = null;
    };
    void request.then(
      (s) => {
        if (statusRequest.current === request) {
          setStatus(s);
          mark(false);
        }
      },
      () => {
        if (statusRequest.current === request) mark(true);
      },
    ).finally(release);
    return release;
  }, []);

  // Initial and manual refreshes work independently of the automatic schedule.
  useEffect(() => readStatus(), [refresh, readStatus]);
  useEffect(() => {
    const delay = refreshIntervals[interval];
    if (!delay) return;
    let cancelPoll: (() => void) | undefined;
    function poll() {
      if (!document.hidden && !statusRequest.current) cancelPoll = readStatus();
    }
    const timer = setInterval(poll, delay);
    document.addEventListener("visibilitychange", poll);
    return () => {
      clearInterval(timer);
      document.removeEventListener("visibilitychange", poll);
      cancelPoll?.();
    };
  }, [interval, readStatus]);
  const version = [status?.Revision, status?.TitlesRevision, status?.State, refresh].join("-");
  const listing = useRead(
    detail ? "list_sessions" : "",
    { cursor: listPage },
    version,
  );
  const data = useRead(
    detail ? (thread ? "get_session" : "") : "get_overview",
    detail
      ? { thread, children: childrenOn, cursor }
      : { ...filters, zone: systemZone, sort: sessionSort, cursor },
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
        <div className="panel-controls">
          <label>
            Auto refresh
            <select value={interval} onChange={(e) => {
              const next = e.target.value as PanelPreferences["interval"];
              setPreferences((current) => ({ ...current, interval: next }));
            }}>
              {Object.keys(refreshIntervals).map((option) => (
                <option key={option}>{option}</option>
              ))}
            </select>
          </label>
          <label>
            Token unit
            <select value={unit} onChange={(e) => {
              const next = e.target.value as TokenUnit;
              setPreferences((current) => ({ ...current, unit: next }));
            }}>
              {tokenUnits.map((option) => <option key={option}>{option}</option>)}
            </select>
          </label>
          <button onClick={() => bump((value) => value + 1)}>Refresh</button>
        </div>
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
              {tokens(detail ? last?.Usage.input_tokens : s.Total)} <em>tokens</em>
            </strong>
            {detail && (
              <span>
                Effective window {tokens(last?.Window)} · Estimated context usage{" "}
                {percent(last?.Usage.input_tokens, last?.Window)} · Sampled{" "}
                {clock(last?.Time)}
                {value.AfterCompaction && " · Waiting for a sample after compaction"}
                <small>
                  Cache reads {tokens(last?.Usage.cached_input_tokens)} · Context
                  change {tokens(value.InputDelta)}
                </small>
              </span>
            )}
          </div>
          <div className="stats">
            {Object.entries({
              "Total tokens": tokens(s.Total),
              "Cached input": tokens(value.SummaryBreakdown?.Cached),
              "Uncached input": tokens(value.SummaryBreakdown?.Uncached),
              "Output": tokens(value.SummaryBreakdown?.Output),
              ...(value.SummaryBreakdown?.Unsplit
                ? { Unclassified: tokens(value.SummaryBreakdown.Unsplit) }
                : {}),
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
              {tokens(s.Opening)} · Unassigned {tokens(s.Unassigned)} · Issues{" "}
              {value.Issues}
            </aside>
          )}
          <h2>{detail ? "Context usage over time" : "Daily usage"}</h2>
          {detail && <small>Each bar shows cached input, uncached input, and output for one request.</small>}
          <Chart result={value} detail={detail} select={expand} unit={unit} />
        </>
      ) : (
        <p>
          {detail && !thread
            ? "Select an indexed session to see usage by turn."
            : "Loading usage…"}
        </p>
      )}
      {!detail && (
        <div className="session-ranking-heading">
          <h2>Sessions by usage</h2>
          <label>
            Sort by
            <select
              value={sessionSort}
              onChange={(e) => {
                setSessionSort(e.target.value);
                page(0);
              }}
            >
              <option value="usage">Usage (highest first)</option>
              <option value="project">Project (A–Z)</option>
              <option value="updated">Updated (newest first)</option>
            </select>
          </label>
        </div>
      )}
      {!data.error && !listing.error && value && s && (
        <>
          {detail && <h2>Usage by turn</h2>}
          <div className={detail ? "row turn-row heading" : "row heading"}>
            <span>{detail ? "Turn" : "Project / Session"}</span>
            {detail && <span>Cache hit rate</span>}
            <span>Responses</span>
            <span>Total tokens</span>
          </div>
          {(value.Rows ?? []).map((r, i) => {
            const label = detail
              ? r.ID ? `Turn ${s.Turns - cursor - i} · ${r.ID}` : "Unassigned"
              : sessionLabel(r);
            const expanded = detail && turn !== "" && turn === r.ID;
            return (
              <React.Fragment key={r.ID}>
                <button
                  className={detail ? "row turn-row" : "row"}
                  aria-expanded={detail && r.ID ? expanded : undefined}
                  onClick={() => detail ? expand(expanded ? "" : r.ID) : session(r.ID)}
                >
                  <span title={detail ? label : r.Title ? `${label}\n${r.ID}` : r.ID}>
                    {label}
                  </span>
                  {detail && (
                    <span title={r.Covered < r.Responses ? `Cache field coverage ${r.Covered}/${r.Responses}` : undefined}>
                      {percent(r.Cached, r.CoveredInput)}
                    </span>
                  )}
                  <span>{num(r.Responses)}</span>
                  <b>{tokens(r.Total)}</b>
                </button>
                {expanded && (
                  <Responses
                    key={`${thread}/${turn}/${childrenOn}`}
                    thread={thread}
                    turn={turn}
                    childrenOn={childrenOn}
                    version={version}
                    unit={unit}
                  />
                )}
              </React.Fragment>
            );
          })}
          {!value.Rows?.length && <p>No records match the current filters.</p>}
          <Pager cursor={cursor} next={value.Next} change={page} />
        </>
      )}
    </main>
  );
}
createRoot(document.getElementById("root")!).render(<Panel />);
