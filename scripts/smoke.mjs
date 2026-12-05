// Exercise the installed binary over MCP stdio without a model or an API key.
import { spawn } from "node:child_process";
import { createInterface } from "node:readline";
import {
  mkdtemp,
  mkdir,
  readFile,
  writeFile,
  appendFile,
  rename,
} from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import assert from "node:assert/strict";
const exe = resolve(process.argv[2]);
const root = await mkdtemp(join(tmpdir(), "context panel-"));
await mkdir(join(root, "sessions"));
const log = join(root, "sessions", "rollout-smoke.jsonl");
const fixture = await readFile(
  new URL("../testdata/rollout-responses.jsonl", import.meta.url),
  "utf8",
);
await writeFile(log, fixture.trimEnd() + "\n");
const env = {
  ...process.env,
  CODEX_CONTEXT_LOG_ROOT: root,
  CODEX_CONTEXT_DATA: join(root, "index"),
};
async function probe(append) {
  const child = spawn(exe, [], { env, stdio: ["pipe", "pipe", "inherit"] });
  const lines = createInterface({ input: child.stdout })[
    Symbol.asyncIterator
  ]();
  let seq = 0;
  async function rpc(method, params) {
    const id = ++seq;
    child.stdin.write(
      JSON.stringify({ jsonrpc: "2.0", id, method, params }) + "\n",
    );
    for (;;) {
      const { value, done } = await lines.next();
      assert(!done, "server exited early");
      const v = JSON.parse(value);
      if (v.id !== id) continue;
      assert(!v.error, JSON.stringify(v.error));
      return v.result;
    }
  }
  async function tool(name, args = {}) {
    const r = await rpc("tools/call", { name, arguments: args });
    assert(!r.isError, r.content?.[0]?.text);
    return r.structuredContent;
  }
  async function waitTotal(n) {
    for (let i = 0; i < 100; i++) {
      const r = await tool("get_overview");
      if (r.Summary.Total === n) return r;
      await new Promise((r) => setTimeout(r, 50));
    }
    throw Error("timed out waiting for " + n);
  }
  const timeout = setTimeout(() => child.kill(), 30000);
  try {
    await rpc("initialize", {
      protocolVersion: "2025-11-25",
      capabilities: {},
      clientInfo: { name: "smoke", version: "1" },
    });
    child.stdin.write(
      '{"jsonrpc":"2.0","method":"notifications/initialized"}\n',
    );
    const tools = await rpc("tools/list", {});
    assert.equal(tools.tools.length, 7);
    assert.equal(tools.tools.find((tool) => tool.name === "open_global_panel")?.title, "Content meter");
    assert.equal(tools.tools.find((tool) => tool.name === "open_thread_panel")?.title, undefined);
    const html = await rpc("resources/read", {
      uri: "ui://codex-context-panel/dashboard",
    });
    assert(html.contents[0].text.includes("Codex Context Monitor"));
    const overview = await waitTotal(append ? 4950 : 4951);
    if (append) {
      assert.equal(overview.Days.length, 1);
      assert.equal(overview.Days[0].Total, 4950);
      assert.equal(overview.Days[0].Cached, 3000);
      assert.equal(overview.Days[0].CoveredInput, 4500);
      assert.equal(overview.Days[0].Covered, 3);
      assert.deepEqual(overview.Days[0].Breakdown, {
        Input: 4500,
        Cached: 3000,
        Uncached: 1500,
        Output: 450,
        Thinking: 170,
        Response: 280,
        Partial: false,
      });
      const session = await tool("get_session", { thread: "sample" });
      assert.equal(session.Latest.Usage.input_tokens, 1500);
      assert.equal(session.Trend.at(-1).Usage.reasoning_output_tokens, 50);
      assert.deepEqual(session.SummaryBreakdown, overview.Days[0].Breakdown);
      assert.equal((await tool("get_overview", { project: " AMP " })).Summary.Total, 4950);
      assert.equal((await tool("get_overview", { project: "%amp%" })).Summary.Total, 0);
      const turn = await tool("get_turn", { thread: "sample", turn: "T1" });
      assert.equal(turn.Events.length, 2);
      assert.equal(turn.Summary.Cached / turn.Summary.CoveredInput, 0.7);
      assert.deepEqual(turn.Actions.map((action) => action.Name), ["read_file", "reply"]);
      assert.equal(turn.Actions[0].Status, "completed");
      assert.deepEqual(turn.ResponseActions.map((action) => action.ResponseID), ["R1", "R1"]);
      const event = {
        timestamp: "2026-01-01T12:00:10Z",
        type: "token_usage_record",
        payload: {
          thread_id: "sample",
          turn_id: "T2",
          response_id: "appended",
          usage: { total_tokens: 1 },
        },
      };
      await appendFile(log, JSON.stringify(event) + "\n");
      const updated = await waitTotal(4951);
      assert.equal(updated.Days[0].Breakdown.Partial, true);
      assert.equal(updated.Days[0].Breakdown.Uncached, 1500);
      assert.equal(updated.SummaryBreakdown.Unsplit, 1);
      assert.equal(updated.Days[0].CoveredInput, 4500);
      assert.equal(updated.Days[0].Covered, 3);
      assert.equal(updated.Days[0].Responses, 4);
    }
  } finally {
    clearTimeout(timeout);
    child.stdin.end();
    await new Promise((resolve) => {
      if (child.exitCode !== null) resolve();
      else child.once("close", resolve);
    });
  }
}
await probe(true);
await mkdir(join(root, "archived_sessions"));
await rename(log, join(root, "archived_sessions", "rollout-smoke.jsonl"));
await probe(false);
console.log(
  "MCP handshake, 7 tools, embedded resource, usage, live append, restart and archive replay passed.",
);
