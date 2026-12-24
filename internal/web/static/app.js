// The whole state is kept here and in the browser's storage. Every change is
// sent to the program, which answers with the text and shares to show.
import { morph } from "./morph.js";
import * as screens from "./screens.js";

const STORE = "planner-design";
const app = document.getElementById("app");

export const state = {
  name: "",
  screen: "start", // start, connect, type, lab, vacuum or report
  design: null,
  at: { query: 0, table: "", index: "", kind: "auto", command: "none" },
  pick: { table: "", columns: [] }, // the index being built
  open: {}, // tables shown in full
  view: null,
  years: null,
  suggestion: null,
  typed: "",
  editing: false, // the schema of the open design is being changed
  preview: null,
  busy: false,
  error: "",
};

function render() {
  morph(app, screens.page(state));
  document.title = (state.design ? state.design.name + ", " : "") + (state.name || "Database planner");
  requestAnimationFrame(screens.drawLinks);
}

async function ask(path, body, signal) {
  let response;
  try {
    response = await fetch("/api/" + path, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body), signal });
  } catch (e) {
    if (e.name === "AbortError") throw e;
    throw new Error("The program is not answering. Is it still running?");
  }
  const answer = await response.json().catch(() => ({ error: "The program gave an answer that can’t be read." }));
  if (!response.ok) throw new Error(answer.error);
  return answer;
}

// latest runs one question at a time and skips the ones that are outdated.
function latest(work) {
  let running = false;
  let again = false;
  return async function run() {
    if (running) {
      again = true;
      return;
    }
    running = true;
    do {
      again = false;
      try {
        await work(() => again);
      } catch (e) {
        state.error = e.message;
      }
      render();
    } while (again);
    running = false;
  };
}

let suggestTimer;
const look = latest(async (outdated) => {
  const { design, at } = state;
  if (!design) return;
  const view = await ask("look", { design, at });
  if (state.design !== design && outdated()) {
    if (state.design?.schema === design.schema && state.design.now.queries.length === view.queries.length) state.view = view;
    return;
  }
  state.view = view;
  state.error = "";
  clearTimeout(suggestTimer);
  suggestTimer = setTimeout(state.screen === "report" ? lookAhead : suggest, 250);
});

const suggest = latest(async () => {
  const { design, at } = state;
  if (!design || state.screen !== "lab" || state.view?.detail.problem) return;
  const { suggestion } = await ask("suggest", { design, at });
  if (state.design === design && state.at.query === at.query) state.suggestion = suggestion;
});

const lookAhead = latest(async () => {
  const { design, at } = state;
  if (!design || state.screen !== "report") return;
  const years = await ask("years", { design, at });
  if (state.design === design) state.years = years;
});

function save() {
  try {
    if (state.design) localStorage.setItem(STORE, JSON.stringify({ design: state.design, at: state.at }));
    else localStorage.removeItem(STORE);
  } catch { /* storage is full or off; the design still works */ }
}

function changed() {
  save();
  render();
  look();
}

// change replaces the current settings with a changed copy.
function change(edit) {
  const now = structuredClone(state.design.now);
  edit(now);
  state.design = { ...state.design, now };
  changed();
}

function changeTable(key, edit) {
  change((now) => edit(now.tables[key]));
}

function open(design) {
  const main = design.schema.tables[0].schema;
  const first = design.schema.tables.reduce((a, b) => (rows(design, b) > rows(design, a) ? b : a));
  Object.assign(state, {
    design, view: null, years: null, suggestion: null, error: "", editing: false, preview: null, open: {},
    pick: { table: "", columns: [] }, screen: "lab",
    at: { query: 0, table: keyOf(first, main), kind: "auto", command: "none" },
  });
  changed();
}

const keyOf = (t) => (t.schema === "public" || !t.schema ? t.name : t.schema + "." + t.name);
const rows = (design, t) => design.now.tables[keyOf(t)]?.rows ?? 0;

async function busy(work) {
  state.busy = true;
  state.error = "";
  render();
  try {
    await work();
  } catch (e) {
    state.error = e.message;
  }
  state.busy = false;
  render();
}

let typedTimer;
const readTyped = latest(async (outdated) => {
  const script = state.typed;
  if (!script.trim()) {
    state.preview = null;
    state.error = "";
    return;
  }
  try {
    const design = await ask("load", { name: "New design", script, edit: state.editing ? state.design : null });
    if (outdated()) return;
    const view = await ask("look", { design, at: { ...state.at, query: -1 } });
    state.preview = { design, view, script };
    state.error = "";
  } catch (e) {
    if (outdated()) return;
    state.preview = null;
    state.error = e.message;
  }
});

function download(name, type, text) {
  const link = document.createElement("a");
  link.href = URL.createObjectURL(new Blob([text], { type }));
  link.download = name;
  link.click();
  setTimeout(() => URL.revokeObjectURL(link.href), 1000);
}

const fileName = () => state.design.name.replace(/[^\p{L}\p{N}_-]+/gu, "-").toLowerCase() || "design";

async function openFile(file) {
  if (!file) return;
  await busy(async () => {
    const text = await file.text();
    if (text.trimStart().startsWith("{")) {
      let design;
      try {
        design = JSON.parse(text);
      } catch { /* said below */ }
      if (!design?.schema?.tables?.length || !design.now?.tables || !design.start?.tables || !Array.isArray(design.now.queries)) {
        throw new Error("This is not a saved design.");
      }
      open(design);
      return;
    }
    open(await ask("load", { name: file.name.replace(/\.[^.]+$/, ""), script: text }));
  });
}

function show(screen) {
  state.screen = screen;
  state.error = "";
  render();
  scrollTo(0, 0);
  if (state.design) look();
}

function leaveStart(screen) {
  Object.assign(state, { screen, error: "", editing: false, typed: "", preview: null });
  render();
  document.querySelector("[data-focus]")?.focus();
}

const click = {
  show: (d) => show(d.to),
  home() {
    if (state.design && !confirm("Close this design? Save it first if you want to keep it.")) return;
    Object.assign(state, { design: null, view: null, years: null, screen: "start", error: "" });
    save();
    render();
  },
  "start-connect": () => leaveStart("connect"),
  "start-type": () => leaveStart("type"),
  "start-file": () => document.getElementById("file").click(),
  back: () => (state.design ? show("lab") : leaveStart("start")),
  example: () => busy(async () => open(await ask("example", {}))),
  connect: () => busy(async () => open(await ask("connect", { address: document.getElementById("address").value }))),
  "use-typed"() {
    if (state.preview?.script !== state.typed) return;
    if (!state.editing) return open(state.preview.design);
    Object.assign(state, { design: state.preview.design, editing: false, preview: null, suggestion: null, years: null, pick: { table: "", columns: [] } });
    show("lab");
    changed();
  },
  "edit-schema"() {
    Object.assign(state, { screen: "type", editing: true, typed: state.design.script, preview: null, error: "" });
    render();
    readTyped();
  },
  "save-design": () => download(fileName() + ".json", "application/json", JSON.stringify(state.design, null, 1)),
  "start-over"() {
    state.design = { ...state.design, now: structuredClone(state.design.start) };
    state.suggestion = null;
    state.at.query = Math.min(state.at.query, state.design.now.queries.length - 1);
    changed();
  },
  "make-start"() {
    state.design = { ...state.design, start: structuredClone(state.design.now) };
    changed();
  },
  "hide-notes"() {
    state.design = { ...state.design, notes: [] };
    changed();
  },
  column(d) {
    const p = state.pick.table === d.table ? state.pick.columns : [];
    const columns = p.includes(d.column) ? p.filter((c) => c !== d.column) : [...p, d.column];
    state.pick = { table: d.table, columns };
    render();
  },
  "cancel-index"() {
    state.pick = { table: "", columns: [] };
    render();
  },
  "create-index"() {
    const { table, columns } = state.pick;
    state.pick = { table: "", columns: [] };
    state.suggestion = null;
    addIndex(table, columns);
  },
  "drop-index"(d) {
    state.suggestion = null;
    changeTable(d.table, (t) => t.indexes.splice(Number(d.index), 1));
  },
  "try-index"() {
    const s = state.suggestion;
    state.suggestion = null;
    if (s) addIndex(s.table, s.index.columns);
  },
  "show-index"(d) {
    state.at = { ...state.at, index: state.at.index === d.index ? "" : d.index };
    changed();
  },
  expand(d) {
    state.open[d.table] = !(d.open === "true");
    render();
  },
  query(d) {
    state.at = { ...state.at, query: Number(d.query), index: "" };
    state.suggestion = null;
    changed();
  },
  "add-query"() {
    const names = new Set([...state.design.now.queries, ...state.design.start.queries].map((q) => q.name));
    let n = state.design.now.queries.length + 1;
    while (names.has("Query " + n)) n++;
    const table = state.design.schema.tables.find((t) => keyOf(t) === state.at.table) ?? state.design.schema.tables[0];
    state.at = { ...state.at, query: state.design.now.queries.length };
    state.suggestion = null;
    const quote = (s) => (/^[a-z_][a-z0-9_]*$/.test(s) ? s : '"' + s.replaceAll('"', '""') + '"');
    change((now) => now.queries.push({ name: "Query " + n, sql: `select * from ${(table.schema && table.schema !== "public" ? quote(table.schema) + "." : "") + quote(table.name)}\nlimit 10;` }));
    document.getElementById("sql")?.focus();
  },
  "drop-query"() {
    const n = state.at.query;
    state.at = { ...state.at, query: Math.max(0, n - 1) };
    state.suggestion = null;
    change((now) => now.queries.splice(n, 1));
  },
  way: (d) => change((now) => (now.queries[state.at.query].way = d.way)),
  "vacuum-table": (d) => ((state.at = { ...state.at, table: d.table }), changed()),
  "vacuum-kind": (d) => ((state.at = { ...state.at, kind: d.kind }), changed()),
  "vacuum-command": (d) => ((state.at = { ...state.at, command: d.command }), changed()),
  async "copy-sql"(d, button) {
    await navigator.clipboard.writeText(state.view.report.sql);
    button.textContent = "Copied";
    setTimeout(render, 1500);
  },
  "save-report"() {
    const [top, ...rest] = state.view.report.markdown.split("\n## How vacuuming behaves");
    download(fileName() + "-report.md", "text/markdown", top + (state.years?.markdown ?? "") + "\n## How vacuuming behaves" + rest.join(""));
  },
  print: () => print(),
};

function addIndex(table, columns) {
  const name = table.split(".").pop();
  changeTable(table, (t) => {
    if (t.indexes.some((i) => i.simple && !i.unique && i.columns.join("\0") === columns.join("\0"))) return;
    let base = `${name}_${columns.join("_")}_idx`;
    if (base.length > 60) base = base.slice(0, 56) + "_idx";
    let free = base;
    for (let n = 1; t.indexes.some((i) => i.name === free); n++) free = base + n;
    state.at = { ...state.at, index: free };
    t.indexes.push({ name: free, columns, simple: true, method: "btree" });
  });
}

const LIMITS = screens.LIMITS;
const power = (v) => Math.round(10 ** v);
const input = {
  scale: (v) => change((now) => (now.scale = Math.abs(v) < 0.03 ? 1 : 10 ** v)),
  rows: (v, d) => changeTable(d.table, (t) => (t.rows = Math.max(1, power(v) / state.design.now.scale))),
  memory: (v) => change((now) => (now.server.memoryGB = 2 ** v)),
  sort: (v) => change((now) => (now.server.sortMB = 2 ** v)),
  random: (v) => change((now) => (now.server.randomCost = v)),
  days: (v) => change((now) => (now.days = screens.DAYS[v])),
  changes: (v, d) => changeTable(d.table, (t) => (t.changes = v < 1 ? 0 : power(v) / state.design.now.scale)),
  dead: (v, d) => changeTable(d.table, (t) => (t.deadShare = screens.DEAD[v])),
  limit: (v) => change((now) => (now.vacuum[state.at.kind === "manual" ? "manualLimit" : "autoLimit"] = LIMITS[v])),
  "vacuum-memory": (v) => change((now) => (now.vacuum.memoryMB = 2 ** v)),
  "open-hours": (v) => change((now) => (now.vacuum.openHours = screens.HOURS[v])),
  yearly: (v, d) => changeTable(d.table, (t) => (t.yearly = v < 1 ? 0 : power(v) / state.design.now.scale)),
};

document.addEventListener("click", (e) => {
  const button = e.target.closest("[data-click]");
  if (button && !button.disabled) click[button.dataset.click](button.dataset, button);
});

let sqlTimer;
document.addEventListener("input", (e) => {
  const t = e.target;
  const d = t.dataset;
  if (d.input) return input[d.input](Number(t.value), d);
  if (t.id === "typed") {
    state.typed = t.value;
    clearTimeout(typedTimer);
    typedTimer = setTimeout(readTyped, 350);
  }
  if (t.id === "sql") {
    // Read the box when the pause is over, but remember which query it was.
    const query = state.at.query;
    const sql = t.value;
    clearTimeout(sqlTimer);
    sqlTimer = setTimeout(() => {
      state.suggestion = null;
      change((now) => {
        if (now.queries[query]) Object.assign(now.queries[query], { sql, way: "" });
      });
    }, 200);
  }
});

document.addEventListener("change", (e) => {
  const t = e.target;
  if (t.id === "file") {
    openFile(t.files[0]);
    t.value = "";
  }
  if (t.id === "truncate") changeTable(t.dataset.table, (s) => (s.keepSize = !t.checked));
  if (t.id === "query-name") rename(t);
  if (t.dataset.distinct) {
    const n = Math.round(Number(t.value));
    changeTable(t.dataset.table, (s) => {
      s.distinct = { ...s.distinct };
      if (n > 0) s.distinct[t.dataset.distinct] = n;
      else delete s.distinct[t.dataset.distinct];
    });
  }
});

function rename(box) {
  const { now, start } = state.design;
  const old = now.queries[state.at.query].name;
  const name = box.value.trim();
  if (!name || name === old || [...now.queries, ...start.queries].some((q) => q.name === name)) {
    box.value = old;
    return;
  }
  const move = (s) => ({ ...s, queries: s.queries.map((q) => (q.name === old ? { ...q, name } : q)) });
  state.design = { ...state.design, now: move(now), start: move(start) };
  changed();
}

document.addEventListener("keydown", (e) => {
  if (e.key === "Enter" && e.target.id === "address") click.connect();
  if (e.key === "Enter" && e.target.id === "query-name") e.target.blur();
});
document.addEventListener("dragover", (e) => e.preventDefault());
document.addEventListener("drop", (e) => {
  e.preventDefault();
  if (state.screen === "start") openFile(e.dataTransfer.files[0]);
});
document.addEventListener("toggle", () => screens.drawLinks(), true);
addEventListener("resize", () => screens.drawLinks());

try {
  const saved = JSON.parse(localStorage.getItem(STORE));
  if (saved?.design?.schema?.tables?.length) Object.assign(state, { design: saved.design, at: saved.at, screen: "lab" });
} catch { /* nothing usable was kept */ }
render();
if (state.design) look();
fetch("/api/name").then((r) => r.json()).then((r) => ((state.name = r.name), render())).catch(() => {});
