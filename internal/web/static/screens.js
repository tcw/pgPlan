// Each function here turns the state into HTML. Nothing here changes state.

export const LIMITS = [200, 400, 1000, 2000, 5000, 10000, 0];
export const DEAD = [0.001, 0.005, 0.01, 0.02, 0.05, 0.1, 0.2, 0.35, 0.5];
export const HOURS = [0, 0.25, 1, 4, 12, 24, 72, 168];
export const DAYS = [7, 30, 90, 182, 365, 730, 1095, 1825, 3650];

const ESCAPES = { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" };

// html fills a template and escapes every value that is not html itself.
class Html { constructor(text) { this.text = text; } }
function html(parts, ...values) {
  return new Html(parts.reduce((out, part, i) => out + put(values[i - 1]) + part));
}
function put(v) {
  if (v instanceof Html) return v.text;
  if (Array.isArray(v)) return v.map(put).join("");
  if (v === null || v === undefined || v === false) return "";
  return String(v).replace(/[&<>"']/g, (c) => ESCAPES[c]);
}

const log = (n) => Math.log10(Math.max(1, n)).toFixed(2);
const nearest = (list, v) => list.reduce((best, x, i) => (Math.abs(x - v) < Math.abs(list[best] - v) ? i : best), 0);

function slider(id, label, value, min, max, step, input, text, table) {
  return html`<div><label for="${id}">${label}</label><input id="${id}" type="range" min="${min}" max="${max}" step="${step}" value="${value}" data-input="${input}" data-table="${table}" aria-valuetext="${text}"></div>`;
}

const cross = html`<svg aria-hidden="true" viewBox="0 0 14 14"><path d="M2 2l10 10M12 2L2 12"/></svg>`;

export function page(s) {
  const body = { start, connect, type, lab, vacuum, report }[s.screen];
  return put(html`${header(s)}${banner(s)}${body(s)}`);
}

function header(s) {
  const inDesign = s.design && ["lab", "vacuum", "report"].includes(s.screen);
  if (!inDesign) return html`<header><div class="title">${s.name}</div></header>`;
  const tab = (to, name) => html`<button type="button" data-click="show" data-to="${to}" aria-pressed="${s.screen === to}">${name}</button>`;
  return html`<header>
    <div class="title">${s.design.name}</div>
    <nav aria-label="Views">${tab("lab", "Experiment")}${tab("vacuum", "Vacuuming")}${tab("report", "Report")}</nav>
    <div class="right">
      <button type="button" class="plain-button" data-click="edit-schema">Edit schema</button>
      <button type="button" class="plain-button" data-click="start-over">Start over</button>
      <button type="button" class="plain-button" data-click="save-design">Save design</button>
      <button type="button" class="plain-button" data-click="home">Close</button>
    </div>
  </header>`;
}

function banner(s) {
  if (!["lab", "vacuum", "report"].includes(s.screen)) return "";
  const notes = [...(s.design?.notes ?? []), ...(s.view?.notes ?? [])];
  return html`${s.error && html`<div class="banner" role="alert">${s.error}</div>`}${notes.length > 0 && html`<div class="banner"><ul class="grow">${notes.slice(0, 8).map((n) => html`<li>${n}</li>`)}${notes.length > 8 && html`<li>And ${notes.length - 8} more.</li>`}</ul>${s.design.notes?.length > 0 && html`<button type="button" class="close" data-click="hide-notes" aria-label="Hide these notes">${cross}</button>`}</div>`}`;
}

function start(s) {
  const door = (click, icon, name, about) => html`<button type="button" class="door" data-click="${click}" ${s.busy ? html`disabled` : ""}><svg aria-hidden="true" viewBox="0 0 40 40">${icon}</svg><span><strong>${name}</strong><span class="dim">${about}</span></span></button>`;
  return html`<main class="start">
    <div><h1>Start with the schema you have today</h1><p>Then change anything you like, and see at once what it does to every query.</p></div>
    <div class="doors">
      ${door("start-connect", html`<ellipse cx="20" cy="9" rx="13" ry="5"/><path d="M7 9v22c0 2.800 5.800 5 13 5s13-2.200 13-5V9M7 20c0 2.800 5.800 5 13 5s13-2.200 13-5"/>`, "Connect to a database", "Reads the table definitions. Never your rows.")}
      ${door("start-file", html`<path d="M9 4h15l8 8v24H9zM24 4v8h8M20 31V19M15 24l5-5 5 5"/>`, "Open a file", "An SQL file, a schema dump or a saved design.")}
      ${door("start-type", html`<path d="M5 7h30v26H5zM11 15l5 5-5 5M20 26h8"/>`, "Type it in", "Write or paste SQL and watch the tables appear.")}
      <input id="file" type="file" accept=".sql,.json,.txt,.ddl" hidden>
      ${s.error && html`<div class="problem" role="alert">${s.error}</div>`}
      <button type="button" class="plain-button" data-click="example" ${s.busy ? html`disabled` : ""}>${s.busy ? "Reading the schema…" : "Or try it on an example webshop"}</button>
    </div>
  </main>`;
}

function connect(s) {
  return html`<main class="form">
    <h1>Connect to a database</h1>
    <p>Table definitions, row counts and summary numbers are read once, and then the connection is closed. Your rows are never read, and nothing is changed.</p>
    <div><label for="address">Address</label><input id="address" class="field mono" data-focus type="text" autocomplete="off" spellcheck="false" placeholder="postgres://user:password@host:5432/database"></div>
    <p class="small">The address is not saved.</p>
    ${s.error && html`<div class="problem" role="alert">${s.error}</div>`}
    <div class="actions"><button type="button" class="main-button" data-click="connect" ${s.busy ? html`disabled` : ""}>${s.busy ? "Reading the tables…" : "Connect"}</button><button type="button" class="plain-button" data-click="back">Back</button></div>
  </main>`;
}

function type(s) {
  const p = s.preview;
  return html`<main class="typing">
    <section>
      <h1>${s.editing ? "Edit the schema" : "Type in the schema"}</h1>
      <label for="typed" class="dim">${s.editing ? "Sizes, queries and your own indexes are kept." : "Write or paste the SQL that creates your tables."}</label>
      <textarea id="typed" data-focus spellcheck="false" placeholder="create table customers (
  id bigint primary key,
  email text not null unique
);">${s.typed}</textarea>
      <div class="actions"><button type="button" class="main-button" data-click="use-typed" ${p ? "" : html`disabled`}>Use this schema</button><button type="button" class="plain-button" data-click="back">${s.editing ? "Cancel" : "Back"}</button></div>
    </section>
    <section aria-label="Tables" aria-live="polite">
      ${s.error && html`<div class="problem" role="alert">${s.error}</div>`}
      ${p?.design.notes?.length > 0 && html`<div class="problem"><strong>Left out</strong>${p.design.notes.slice(0, 6).map((n) => html`<div>${n}</div>`)}</div>`}
      ${p ? diagram(s, p.view, null) : !s.error && html`<p class="dim">Your tables are drawn here as you type.</p>`}
    </section>
  </main>`;
}

// diagram draws the tables. Without settings it is only a picture.
function diagram(s, view, settings) {
  const many = view.tables.length > 6;
  const tables = view.tables.map((t, n) => ({ t, n }));
  if (many && settings) tables.sort((a, b) => b.t.used - a.t.used || a.n - b.n); // what the query uses comes first
  return html`<div class="${many ? "many" : ""}"><div class="diagram"><svg class="links" aria-hidden="true"></svg>${tables.map(({ t, n }) => {
    const open = s.open[t.key] ?? (!many || t.used || (!settings && view.tables.length <= 30));
    return table(s, t, n, settings, open, many);
  })}</div></div>`;
}

function table(s, t, n, settings, open, many) {
  const set = settings?.tables[t.key];
  const pick = settings && s.pick.table === t.key ? s.pick.columns : [];
  const width = (w) => html`style="width:${w.toFixed(2)}%"`;
  return html`<div class="table${t.used ? " used" : ""}" id="table-${n}" data-key="${t.key}">
    <div class="top">
      <div class="row"><h2>${t.key}</h2>${set && html`<strong>${t.size}</strong>`}</div>
      ${set && html`<div class="bar" aria-hidden="true"><i class="heap" ${width(t.heap)}></i><i class="index" ${width(t.index)}></i><i class="dead" ${width(t.dead)}></i></div>
      ${slider("rows-" + n, html`<strong>${t.rows}</strong> rows`, log(set.rows * settings.scale), 0, 12, 0.05, "rows", t.rows + " rows", t.key)}`}
      ${many && html`<button type="button" class="plain-button small" data-click="expand" data-table="${t.key}" data-open="${open}" aria-expanded="${open}">${open ? "Hide columns" : t.columns.length + " columns"}</button>`}
    </div>
    ${open && html`<div class="columns">${t.columns.map((c) => {
      const at = pick.indexOf(c.name);
      const about = at >= 0 ? (at ? at + 1 : "1 first") : c.link ? "to " + c.link : c.type;
      const names = html`<span>${c.name}</span><span>${about}</span>`;
      const link = html`data-column="${c.name}" data-link="${c.link}" data-link-to="${c.linkTo}"`;
      return set
        ? html`<button type="button" class="column${c.used ? " used" : ""}" data-click="column" data-table="${t.key}" ${link} aria-pressed="${at >= 0}">${names}</button>`
        : html`<div class="column" ${link}>${names}</div>`;
    })}</div>
    ${set && html`<div class="part building">${pick.length
      ? html`<button type="button" class="main-button" data-click="create-index">Create index</button><button type="button" class="plain-button" data-click="cancel-index">Cancel</button>`
      : html`<span class="small dim">Choose columns to build an index</span>`}</div>
    <div class="part"><h3>Indexes</h3>${t.indexes?.map((i, k) => html`<div class="index-row"><button type="button" class="grow mono index-name${i.used ? " blue" : ""}" data-click="show-index" data-index="${i.name}" aria-pressed="${i.name === s.view?.index?.name}">${i.label}<small>${i.note}</small></button><button type="button" class="close" data-click="drop-index" data-table="${t.key}" data-index="${k}" aria-label="Remove the index on ${i.label}">${cross}</button></div>`)}${!t.indexes?.length && html`<div class="small dim">None</div>`}</div>
    <details class="part"><summary>Different values in each column</summary>${t.columns.map((c) => html`<label class="value"><span class="grow mono">${c.name}</span><input type="number" min="1" step="1" value="${c.distinct}" data-distinct="${c.name}" data-table="${t.key}"></label>`)}</details>`}`}
  </div>`;
}

const waiting = html`<main class="form"><p>Asking Postgres…</p></main>`;

function lab(s) {
  const v = s.view;
  if (!v) return waiting;
  const now = s.design.now;
  const q = now.queries[s.at.query];
  return html`<main class="lab">
    <section class="schema" aria-label="Schema">
      <div class="scale">
        <div class="row"><label for="scale">Size of everything</label><span><strong>${v.scale}</strong> <span class="dim">&nbsp;${v.total} in all</span></span></div>
        <input id="scale" type="range" min="-3" max="3" step="0.05" value="${Math.log10(now.scale).toFixed(2)}" data-input="scale" aria-valuetext="${v.scale}">
        <div class="ends" aria-hidden="true"><span>1,000 times smaller</span><span>As it was</span><span>1,000 times bigger</span></div>
      </div>
      ${diagram(s, v, now)}
      <div class="legend"><span><i class="heap"></i> Rows</span><span><i class="index"></i> Indexes</span><span><i class="dead"></i> Dead rows, just before a vacuum</span></div>
      <div class="pictures">${indexPicture(v)}${memory(v, now)}</div>
      <div class="settings">
        ${slider("random", html`Cost of a random read <strong>${v.server[2]}</strong>`, now.server.randomCost, 1, 4, 0.1, "random", v.server[2])}
        ${slider("days", html`The data goes back <strong>${v.server[3]}</strong>`, nearest(DAYS, now.days), 0, DAYS.length - 1, 1, "days", v.server[3])}
      </div>
    </section>
    <section class="query" aria-label="Query">
      <div class="queries">${now.queries.map((x, i) => {
        const y = v.queries?.[i];
        const color = { faster: "blue", slower: "hot", problem: "hot" }[y?.trend] ?? "dim";
        return html`<button type="button" class="choice" data-click="query" data-query="${i}" aria-pressed="${i === s.at.query}"><strong>${x.name}</strong><span class="${color}">${y?.trend === "problem" ? "Can’t be planned" : y?.time}</span></button>`;
      })}<button type="button" class="choice add" data-click="add-query">Add a query</button></div>
      ${q && html`<div class="query-name"><input id="query-name" value="${q.name}" aria-label="Name of the query" maxlength="60"><button type="button" class="plain-button" data-click="drop-query">Remove</button></div>
      <div><textarea id="sql" spellcheck="false" aria-label="The query">${q.sql}</textarea></div>
      ${detail(s, v.detail)}`}
    </section>
  </main>`;
}

// indexPicture draws an index from its root to its leaves, and then the table.
function indexPicture(v) {
  const p = v.index;
  if (!p) return html`<section class="picture" id="index-picture"><h2>Inside the index</h2><p class="dim">There are no indexes to draw. Choose columns in a table to build one.</p></section>`;
  const boxes = (l) => {
    const from = Math.floor((l.boxes - l.read) / 2);
    return Array.from({ length: l.boxes }, (_, i) => html`<i class="${i >= from && i < from + l.read ? "read" : ""}"></i>`);
  };
  return html`<section class="picture" id="index-picture">
    <div class="row"><h2>Inside the index</h2><span class="small dim">${p.size}</span></div>
    <div class="mono ${p.used ? "blue" : ""}">${p.table} (${p.label})</div>
    ${p.tree ? html`<div class="tree">${p.levels.map((l) => html`<div class="level"><span><strong>${l.name}</strong><br><span class="dim">${l.pages}</span></span><div class="boxes" aria-hidden="true">${boxes(l)}</div><span class="blue">${l.reads}</span></div>`)}</div>` : html`<p class="small dim">This kind of index has no levels to draw.</p>`}
    ${p.rows && html`<div class="level heap-level"><span><strong>${p.rows.table}</strong><br><span class="dim">${p.rows.pages}</span></span><div class="strip" aria-hidden="true">${p.rows.solid > 0 && html`<i style="left:${((100 - p.rows.solid) * 0.6).toFixed(1)}%;width:${p.rows.solid.toFixed(1)}%"></i>`}${p.rows.marks?.map((m) => html`<i style="left:${m}%;width:3px"></i>`)}</div><span class="blue">${p.rows.reads}</span></div>`}
    <p class="small">${p.say}</p>
  </section>`;
}

// memory draws the database next to the part of it that fits in memory.
function memory(v, now) {
  const m = v.memory;
  return html`<section class="picture" id="memory-picture">
    <div class="row"><h2>Memory</h2><span class="small ${m.tight ? "hot" : "dim"}">${m.head}</span></div>
    ${slider("memory", html`Server memory <strong>${v.server[0]}</strong>`, Math.log2(now.server.memoryGB), 0, 11, 1, "memory", v.server[0])}
    <div class="holds" aria-hidden="true"><div class="bar tall">${m.parts?.map((p, i) => html`<i class="${p.index ? "index" : "heap"}" title="${p.name}, ${p.size}" style="width:${p.width.toFixed(2)}%"></i>`)}</div>${m.tight && html`<div class="outside" style="left:${m.fits.toFixed(2)}%"></div>`}</div>
    <div class="ends"><span>${m.tight ? "In memory: whatever is used most" : "All in memory"}</span><span>${m.tight ? "Only on disk" : ""}</span></div>
    <div class="small dim">${m.parts?.map((p, i) => html`${i ? ", " : ""}${p.name} ${p.size}`)}</div>
    ${m.reads && html`<p class="small">${m.reads}</p>`}
    <div class="works">${slider("sort", html`Memory for each sort <strong>${v.server[1]}</strong>`, Math.log2(now.server.sortMB), 0, 12, 1, "sort", v.server[1])}
    ${m.works?.map((w) => html`<div><div class="row small"><strong>${w.name}</strong><span class="${w.onDisk ? "hot" : "dim"}">needs ${w.need}, may use ${w.allow}</span></div><div class="bar${w.onDisk ? " hot" : ""}" aria-hidden="true"><i class="heap" style="width:${w.width.toFixed(1)}%"></i></div></div>`)}
    ${!m.works?.length && html`<p class="small dim">The open query sorts nothing and builds no lookup tables.</p>`}</div>
  </section>`;
}

function detail(s, d) {
  if (d.problem) return html`<div class="problem" role="status">${d.problem}</div>`;
  const hint = s.suggestion;
  return html`<div class="time"><h1>${d.time}</h1><span class="dim">${d.was}. Times are estimates.</span></div>
    ${hint && html`<div class="hint"><span>An index on <span class="mono">${hint.label}</span> would take it to ${hint.time}. It takes ${hint.size}.</span><button type="button" class="main-button" data-click="try-index">Try it</button></div>`}
    <div class="steps"><h2>Execution plan</h2>${d.steps?.map((x) => html`<div class="step"><div><strong>${x.share}</strong><div class="bar${x.onDisk ? " hot" : ""}" aria-hidden="true"><i class="heap" style="width:${x.width.toFixed(1)}%"></i></div></div><div class="grow"><strong>${x.label}</strong><div class="small dim">${x.node}</div>${x.index && html`<div class="mono blue">${x.index}</div>`}</div></div>`)}</div>
    <div class="ways"><h2>Ways to run it</h2><p class="small dim">${d.note}</p>${d.ways?.map((w) => html`<button type="button" class="way" data-click="way" data-way="${w.key}" aria-pressed="${w.used}"><span class="grow"><strong>${w.title}</strong><span class="mono">${w.detail}</span></span><span><strong>${w.time}</strong><br><span class="small dim">cost ${w.cost}</span></span></button>`)}</div>`;
}

const KINDS = [["auto", "Autovacuum", "Starts by itself"], ["forced", "Forced autovacuum", "When transaction ids run low"], ["manual", "VACUUM by hand", "No speed limit by default"], ["full", "VACUUM FULL", "Rewrites the whole table"]];
const COMMANDS = [["none", "Nothing"], ["column", "Add a column"], ["index", "Create an index"], ["concurrently", "Create an index concurrently"]];

function vacuum(s) {
  const v = s.view?.vacuum;
  if (!v) return waiting;
  const now = s.design.now;
  const set = now.tables[v.table];
  const full = s.at.kind === "full";
  const limit = s.at.kind === "manual" ? now.vacuum.manualLimit : now.vacuum.autoLimit;
  const width = (w) => html`style="width:${Math.min(100, w).toFixed(2)}%"`;
  return html`<main class="vacuum">
    <aside aria-label="Settings">
      <div><h2>Table</h2><div class="stack tables-list">${s.view.tables.map((t) => html`<button type="button" class="choice row" data-click="vacuum-table" data-table="${t.key}" aria-pressed="${t.key === v.table}"><strong>${t.key}</strong><span class="dim">${t.size}</span></button>`)}</div></div>
      <div><h2>Kind of vacuum</h2><div class="stack">${KINDS.map(([k, name, about]) => html`<button type="button" class="choice" data-click="vacuum-kind" data-kind="${k}" aria-pressed="${k === s.at.kind}"><strong>${name}</strong><span class="small dim">${about}</span></button>`)}</div></div>
      <div class="stack">
        ${slider("changes", html`<strong>${v.changes}</strong> changed a day`, set.changes ? log(set.changes * now.scale) : 0, 0, 10, 0.1, "changes", v.changes, v.table)}
        ${slider("dead", html`Start at <strong>${v.deadShare}</strong> dead rows`, nearest(DEAD, set.deadShare), 0, DEAD.length - 1, 1, "dead", v.deadShare, v.table)}
        ${!full && slider("limit", html`Speed limit <strong>${v.limit}</strong>`, LIMITS.indexOf(limit), 0, LIMITS.length - 1, 1, "limit", v.limit)}
        ${slider("vacuum-memory", html`Memory it may use <strong>${v.memory}</strong>`, Math.log2(now.vacuum.memoryMB), 4, 13, 1, "vacuum-memory", v.memory)}
        ${slider("open-hours", html`Longest open transaction <strong>${v.open}</strong>`, nearest(HOURS, now.vacuum.openHours), 0, HOURS.length - 1, 1, "open-hours", v.open)}
      </div>
    </aside>
    <div class="result">
      <div><h1 class="${v.trouble ? "hot" : ""}">${v.head}.</h1><p class="sub">${v.sub}</p></div>
      <section><h2>Locking</h2>
        <div class="commands"><span>Partway through, someone runs</span>${COMMANDS.map(([c, name]) => html`<button type="button" class="choice" data-click="vacuum-command" data-command="${c}" aria-pressed="${c === s.at.command}">${name}</button>`)}</div>
        <div class="lanes">${v.lanes.map((l) => html`<div class="lane"><div><strong>${l.name}</strong><div class="mono">${l.sql}</div></div><div class="track${l.app ? " app" : ""}" aria-hidden="true">${l.bars?.map((b) => html`<i class="${b.waits ? "waits" : ""}" style="left:${b.left.toFixed(2)}%;width:${b.width.toFixed(2)}%"></i>`)}</div><strong class="${l.hot ? "hot" : ""}">${l.say}</strong></div>`)}</div>
        <div class="legend"><span><i class="index"></i> Running</span><span><i class="dead"></i> Waiting for a lock</span></div>
        <p>${v.why}</p>
        ${v.truncate && html`<div class="check"><input id="truncate" type="checkbox" data-table="${v.table}" ${set.keepSize ? "" : html`checked`}><label for="truncate"><strong>Give empty space back at the end.</strong> <span class="dim">${v.truncate}</span></label></div>`}
      </section>
      <section><h2>What it uses</h2>
        <div class="meters">${v.meters.map((m) => html`<div class="meter"><span class="dim">${m.name}</span><strong class="${m.hot ? "hot" : ""}">${m.value}</strong><div class="bar${m.hot ? " hot" : ""}" aria-hidden="true"><i class="heap" ${width(m.width)}></i></div><span class="small dim">${m.of}</span></div>`)}</div>
        <div><div class="bar tall" aria-hidden="true">${v.phases.map((p, i) => html`<i class="${["heap", "index", "rest"][i]}" ${width(p.width)}></i>`)}</div>
        <div class="legend">${v.phases.map((p, i) => html`<span><i class="${["heap", "index", "rest"][i]}"></i> ${p.name} <strong>${p.time}</strong></span>`)}</div></div>
        <p>${v.effect}</p>
        <p class="small dim">Lock rules are those of Postgres 18. Times and resource use are estimates for a disk that handles 2 GB a second.</p>
      </section>
    </div>
  </main>`;
}

const TREND = { faster: "blue", slower: "hot", problem: "hot" };

function report(s) {
  const r = s.view?.report;
  if (!r) return waiting;
  const lines = (list) => list.map((l) => html`<div class="line"><strong>${l.what}</strong><span class="${l.hot ? "hot" : "dim"}">${l.detail}</span></div>`);
  return html`<main class="report">
    <div><h1>${r.head}</h1><p class="sub">${r.sub}</p>
      <div class="actions" style="margin-top:18px"><button type="button" class="main-button" data-click="save-report" ${s.years ? "" : html`disabled`}>Save report</button><button type="button" class="plain-button" data-click="print">Print</button>${r.changes?.length > 0 && html`<button type="button" class="plain-button" data-click="make-start">Make this the new starting point</button>`}</div></div>
    <section><h2>What you changed</h2>${r.changes?.length ? lines(r.changes) : html`<div class="line"><span class="dim">Nothing so far. Try an index, a bigger table or another query.</span></div>`}</section>
    <section><h2>What it did</h2><div class="wide"><table><thead><tr><th scope="col">Query</th><th scope="col" class="n">At the start</th><th scope="col" class="n">Now</th><th scope="col">How it runs now</th></tr></thead><tbody>${r.queries?.map((q) => html`<tr><td>${q.name}</td><td class="n dim">${q.before}</td><td class="n ${TREND[q.trend]}"><strong>${q.after}</strong></td><td class="dim">${q.how}</td></tr>`)}</tbody></table></div></section>
    ${years(s)}
    <section><h2>How vacuuming behaves</h2>${lines(r.vacuum ?? [])}</section>
    ${r.sql && html`<section><h2>SQL to get there</h2><pre>${r.sql}</pre><div class="actions"><button type="button" class="plain-button" data-click="copy-sql">Copy</button></div></section>`}
    <div class="actions"><button type="button" class="main-button" data-click="show" data-to="lab">Keep experimenting</button></div>
  </main>`;
}

function years(s) {
  const y = s.years;
  if (!y) return html`<section id="years"><h2>The next five years</h2><p class="dim">Planning every query for each year…</p></section>`;
  const now = s.design.now;
  const head = (name) => html`<thead><tr><th scope="col">${name}</th>${y.years.map((n) => html`<th scope="col" class="n">${n}</th>`)}</tr></thead>`;
  const row = (name, cells) => html`<tr><td>${name}</td>${cells.map((c) => html`<td class="n ${c.hot ? "hot" : ""}">${c.text}</td>`)}</tr>`;
  return html`<section id="years"><h2>The next five years</h2><p style="font-size:18px;margin-bottom:12px"><strong>${y.head}.</strong> <span class="dim">Every query is planned again for each year. Yellow is over a second.</span></p>
    ${y.events?.map((e) => html`<div class="event"><strong>${e.year}</strong><div><strong class="${e.hot ? "hot" : ""}">${e.what}</strong><div class="dim">${e.detail}</div></div></div>`)}
    <div class="wide years" style="margin-top:20px"><table>${head("Query time")}<tbody>${y.queries?.map((q) => row(q.name, q.cells))}</tbody></table></div>
    <div class="wide years"><table>${head("Size")}<tbody>${y.tables.map((t) => row(t.key, t.cells))}${row("In all", y.total)}</tbody></table></div>
    <div class="growth" style="margin-top:20px">${y.tables.slice(0, 40).map((t, n) => slider("yearly-" + n, html`${t.key} gains <strong>${t.growth}</strong> a year`, t.yearly ? log(t.yearly * now.scale) : 0, 0, 12, 0.05, "yearly", t.growth, t.key))}</div>
  </section>`;
}

// drawLinks draws a line from each linking column to the table it links to.
export function drawLinks() {
  const box = document.querySelector(".diagram");
  if (!box) return;
  const origin = box.getBoundingClientRect();
  const cards = new Map([...box.querySelectorAll(".table")].map((c) => [c.dataset.key, c]));
  const at = (el) => {
    const r = el.getBoundingClientRect();
    return { left: r.left - origin.left, right: r.right - origin.left, y: r.top - origin.top + Math.min(r.height / 2, 24) };
  };
  let out = "";
  for (const column of box.querySelectorAll("[data-link]:not([data-link=''])")) {
    const other = cards.get(column.dataset.link);
    const own = column.closest(".table");
    if (!other || other === own) continue;
    const target = [...other.querySelectorAll("[data-column]")].find((c) => c.dataset.column === column.dataset.linkTo) ?? other;
    const a = at(column);
    const b = at(target);
    let x1, x2, m1, m2;
    if (b.right <= a.left) [x1, x2, m1, m2] = [a.left, b.right, -18, 18];
    else if (a.right <= b.left) [x1, x2, m1, m2] = [a.right, b.left, 18, -18];
    else [x1, x2, m1, m2] = [a.left, b.left, -18, -18];
    const used = own.classList.contains("used") && other.classList.contains("used") ? ' class="used"' : "";
    out += `<path${used} d="M${x1} ${a.y}C${x1 + m1 * 1.5} ${a.y} ${x2 + m2 * 1.5} ${b.y} ${x2} ${b.y}"/><circle${used} cx="${x2}" cy="${b.y}" r="3"/>`;
  }
  box.querySelector(".links").innerHTML = out;
}
