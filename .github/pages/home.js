// Landing page behaviour. The REPL replay mirrors how internal/cli/repl renders a session.
(() => {
const root = document.querySelector(".kh");
if (!root) return;

const reduce = matchMedia("(prefers-reduced-motion: reduce)").matches;
const version = root.dataset.version || "";
const e = v => String(v).replace(/[&<>"']/g, c => ({"&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;"}[c]));
const $ = id => document.getElementById("kh-" + id);

/* Top bar: hide while scrolling down, show again on scroll up */
const nav = root.querySelector(".nav");
let lastY = scrollY;
addEventListener("scroll", () => {
  const y = scrollY;
  if (Math.abs(y - lastY) < 6) return;
  nav.classList.toggle("away", y > lastY && y > nav.offsetHeight && !nav.contains(document.activeElement));
  lastY = y;
}, {passive: true});

/* Copy buttons */
root.querySelectorAll("[data-copy]").forEach(btn => btn.addEventListener("click", async () => {
  try { await navigator.clipboard.writeText(document.getElementById(btn.dataset.copy).textContent); btn.textContent = "Copied ✓"; }
  catch { btn.textContent = "Select & copy"; }
  setTimeout(() => { btn.textContent = "Copy"; }, 1600);
}));

/* REPL replay */
const vp = $("vp"), vpin = $("vpin"), statusEl = $("status"), inp = $("inp"), m1 = $("m1"), m2 = $("m2");
const s = (c, t) => `<span class="${c}">${e(t)}</span>`;
const L = (...p) => `<div class="ln">${p.join("")}</div>`;
const NW = (...p) => `<div class="nw">${p.join("")}</div>`;
const blank = () => L("");
const md = t => e(t).replace(/`([^`]+)`/g, '<span class="code">$1</span>').replace(/\*\*([^*]+)\*\*/g, '<span class="b">$1</span>');
const say = t => `<div class="ln mutd">  ${md(t)}</div>`;
const tool = (mark, label, detail, metas = [], running = false) =>
  L("  ", s("tn", mark + " " + label), detail ? " " + s("tmeta", "→") + " " + s("td", detail) : "", ...metas.map(m => " " + s("tmeta", "· " + m)), running ? s("tmeta", "...") : "");
const pad = (v, n) => String(v).padStart(n);
const diff = (hunk, rows) => `<div><div class="hr"></div>${NW(s("hunk", hunk))}${rows.map(([o, n, k, c]) =>
  NW(s("dim", pad(o, 4) + " " + pad(n, 4)), " ", k === "+" ? s("add", "+ " + c) : k === "-" ? s("del", "- " + c) : s("ctx", "  " + c))).join("")}<div class="hr"></div></div>`;
const perm = (toolName, path) => `<div class="card">${L(s("secb", "Permission Required"))}${blank()}${L(s("mutd", "Tool:".padEnd(18)), s("dim", toolName))}${L(s("mutd", "Path:".padEnd(18)), s("dim", path))}${L(s("mutd", "Resolved:".padEnd(18)), s("dim", path))}${blank()}${L(s("secb", "▶ Allow"))}${L("  Allow for this session")}${L("  Deny")}${L("  Ask what to do instead")}${blank()}${L(s("dim", "[↑/↓ navigate  Enter confirm  Esc deny]"))}</div>`;

const art = ["░█░█░█▀▀░█▀▀░█▀█░░░█▀▀░█▀█░█▀▄░█▀▀", "░█▀▄░█▀▀░█▀▀░█░█░░░█░░░█░█░█░█░█▀▀", "░▀░▀░▀▀▀░▀▀▀░▀░▀░░░▀▀▀░▀▀▀░▀▀░░▀▀▀"];
const artCls = ["prlb", "prl", "pri", "pril"];
const artLine = (line, last) => {
  const r = [...line], n = artCls.length;
  const segs = artCls.map((c, i) => s(c, r.slice(Math.floor(i * r.length / n), Math.floor((i + 1) * r.length / n)).join(""))).join("");
  return NW("  ", segs, last ? " " + s("sec", `✦ keen v${version} .✦ ݁˖`) : "");
};
const initialScreen = () => [blank(), ...art.map((l, i) => artLine(l, i === art.length - 1)), blank(),
  L("  ", s("faint", "┃"), "  ", s("faint", "Last session"), " ", s("faint", "·"), " ", s("sec", "“add pagination to the /orders endpoint”")),
  L("  ", s("faint", "┃"), "  ", s("faint", "2h ago"), " ", s("faint", "·"), " ", s("faint", "/resume to begin where you left off")), blank(),
  '<div class="hr flush"></div>', L("  ", s("faint", "✦ Tip of the session")), L("  Press Shift+Tab to cycle between build, plan, and yolo modes instantly."), '<div class="hr flush"></div>', blank()].join("");

const st = {};
const resetState = () => Object.assign(st, {route: null, think: null, ctx: "0.0%", tok: "0 ↑ / 0 ↓", loading: false, t0: 0, input: ""});
const renderMeta = () => {
  const model = st.route ? s("faint", "typesafe/jev (router)") + s("faint", " → ") + s("sec", st.route) : s("sec", "typesafe/jev (router)");
  m1.innerHTML = "  " + model + s("faint", " • ") + s("sec", "~/shop-api") + s("faint", " • ") + s("sec", "main");
  const parts = [];
  if (st.think) parts.push(s("faint", "thinking:") + " " + s("sec", st.think));
  parts.push(s("faint", "context:") + " " + s("sec", st.ctx) + s("faint", " • ") + s("faint", st.tok));
  if (st.loading) parts.push(s("faint", "⏱ " + Math.floor((Date.now() - st.t0) / 1000) + "s"));
  parts.push(s("chip", "build"));
  m2.innerHTML = "  " + parts.join(s("faint", " • "));
};
const renderInput = typing => {
  inp.innerHTML = s("p", " ▶ ") + (st.input ? e(st.input) + (typing ? '<i class="caret"></i>' : "") : '<span class="cur">W</span><span class="ph">hat are we building?</span>');
};
const frames = ["·", "✦", "✧", "✫", "✧", "✦"];
let fi = 0, loadText = "";
const renderStatus = () => {
  if (!st.loading) { statusEl.innerHTML = ""; return; }
  const txt = loadText.split("`").map((p, i) => i % 2 ? s("shimc", p) : s("shim", p)).join("");
  statusEl.innerHTML = " " + s("pri", frames[fi]) + " " + txt;
};
setInterval(() => {
  if (!st.loading) return;
  fi = (fi + 1) % frames.length;
  if (statusEl.firstElementChild) statusEl.firstElementChild.textContent = frames[fi];
  renderMeta();
}, 125);

const add = h => { const d = document.createElement("div"); d.innerHTML = h; vpin.appendChild(d); vp.scrollTop = vp.scrollHeight; return d; };
const wait = ms => reduce ? Promise.resolve() : new Promise(r => setTimeout(r, ms));
const type = async t => { for (let i = 1; i <= t.length; i++) { st.input = t.slice(0, i); renderInput(true); await wait(32); } await wait(450); };
const submit = () => { const t = st.input; st.input = ""; renderInput(false); add(`<div class="ub">${s("p", " ▶ ")}${e(t)}</div>`); add(blank()); };
const load = (on, text) => { st.loading = on; if (on) { st.t0 = Date.now(); loadText = text; } renderStatus(); renderMeta(); };
const routeTo = (cat, p, c, n, model, think) => {
  add(L(s("faint", `  task: ${cat} (p=${p}) · consequential (p=${c}) · new task (p=${n}) · switching`)) + blank());
  st.route = model; st.think = think; renderMeta();
};
const runTool = async (label, detail, done, ms) => { const row = add(tool("●", label, detail, [], true)); await wait(ms); row.innerHTML = tool("✓", label, detail, done); };
const finish = (usage, ctx, tok) => { load(false); add(blank() + L(s("turn", "  ✔ " + usage)) + blank()); st.ctx = ctx; st.tok = tok; renderMeta(); };

const editRows = [[41, 41, " ", "func (s *Server) routes() {"], [42, 42, " ", "    mux := http.NewServeMux()"], [43, "", "-", '    mux.HandleFunc("/search", s.search)'],
  ["", 43, "+", "    limiter := rate.NewLimiter(rate.Every(100*time.Millisecond), 10)"], ["", 44, "+", '    mux.HandleFunc("/search", func(w http.ResponseWriter, r *http.Request) {'],
  ["", 45, "+", "        if !limiter.Allow() {"], ["", 46, "+", '            http.Error(w, "slow down", http.StatusTooManyRequests)'], ["", 47, "+", "            return"],
  ["", 48, "+", "        }"], ["", 49, "+", "        s.search(w, r)"], ["", 50, "+", "    })"], [44, 51, " ", '    mux.HandleFunc("/orders", s.orders)']];
const testRows = ["package api", "", "func TestSearchRateLimit(t *testing.T) {", "    srv := newTestServer(t)", '    for i := 0; i < 11; i++ { srv.get("/search?q=boots") }', "    srv.assertLastStatus(t, http.StatusTooManyRequests)", "}"].map((c, i) => ["", i + 1, "+", c]);

const scenes = [
  async () => {
    await type("add rate limiting to the /search handler and cover it with tests"); submit();
    load(true, "`Shift+Tab` cycles build → plan → yolo"); await wait(1200);
    routeTo("complex", "0.93", "0.81", "0.97", "anthropic/claude-opus-5", "high (adaptive)"); await wait(700);
    add(say("I'll look at how the handler is wired before changing it.")); await wait(400);
    await runTool("Search", "HandleFunc in internal/api", ["4 matches", "6ms"], 700);
    await runTool("Read", "internal/api/search.go", ["212 lines", "6.4 KB", "3ms"], 600);
    add(say("There is no limiter yet. Adding a token bucket in front of the handler.")); await wait(500);
    add(tool("●", "Edit", "internal/api/search.go", [], true)); await wait(400);
    add(diff("@@ -41,4 +41,11 @@", editRows)); add(tool("✓", "Edit", "", ["4ms"])); await wait(900);
    add(tool("●", "Write", "internal/api/search_test.go", [], true)); await wait(400);
    add(diff("@@ -1,0 +1,7 @@", testRows));
    const card = add(perm("write_file", "/home/dev/shop-api/internal/api/search_test.go")); await wait(2200);
    card.innerHTML = L("  ", s("sec", "✓ Permission granted for write_file")); add(tool("✓", "Write", "", ["created", "214 bytes", "2ms"])); await wait(700);
    add(blank() + L(s("sec", "$ go test ./internal/api/...")) + L(s("dim", "› Run the API tests")) + blank()); await wait(1300);
    add(L(s("dim", "  ok  \tshop-api/internal/api\t0.412s")) + '<div class="hr"></div>'); await wait(600);
    add(say("Added a token-bucket limiter to `/search` (10 requests, refilling every 100ms) and a test for the 429 path. `go test` passes."));
    finish("Crunched for 38s · in 24.1k · out 2.3k · cache 18.7k", "6.1%", "24.1k ↑ / 2.3k ↓"); await wait(2600);
  },
  async () => {
    await type("what does go test -race actually check?"); submit();
    load(true, "`/btw` asks aside, off the record"); await wait(1000);
    routeTo("simple", "0.88", "0.06", "0.91", "zai/glm-5.3-flash", null); await wait(800);
    add(say("It turns on Go's race detector. While the tests run, it watches memory accesses and reports any variable that two goroutines touch at the same time when at least one of them writes."));
    finish("Took 4s · in 25.0k · out 312 · cache 23.9k", "6.4%", "49.1k ↑ / 2.6k ↓"); await wait(2600);
  },
  async () => {
    await type("review the auth package and the session store in parallel"); submit();
    load(true, "`/compact <hint>` shapes the summary"); await wait(1000);
    routeTo("standard", "0.79", "0.64", "0.93", "anthropic/claude-sonnet-5", "medium (adaptive)"); await wait(700);
    const del = add(tool("●", "Delegate", "2 tasks (reviewer ×2)", [], true)); await wait(800);
    add(tool("✓", "[reviewer] Read", "internal/auth/token.go", ["184 lines", "5.3 KB", "2ms"])); await wait(500);
    add(tool("✓", "[reviewer] Read", "internal/session/store.go", ["241 lines", "7.0 KB", "2ms"])); await wait(500);
    add(tool("✓", "[reviewer] Search", "ExpiresAt in internal/auth", ["3 matches", "5ms"])); await wait(1100);
    del.innerHTML = tool("✓", "Delegate", "2 tasks (reviewer ×2)", ["2 completed (reviewer ×2)", "41s"]); await wait(500);
    add(blank() + L("  ", s("h", "## Findings")) + blank());
    add(say("• **Token refresh skips expiry:** `RefreshToken` issues a new token without checking `ExpiresAt`."));
    add(say("• **Session store:** no blocking issues."));
    finish("Finished in 47s · in 31.2k · out 1.6k · cache 24.8k", "7.9%", "80.3k ↑ / 4.2k ↓"); await wait(4000);
  }
];
const boot = () => { resetState(); vpin.innerHTML = initialScreen(); vp.scrollTop = 0; renderInput(false); renderMeta(); renderStatus(); };
(async () => {
  boot();
  if (reduce) { await scenes[0](); return; }
  for (;;) { await wait(1500); for (const sc of scenes) await sc(); boot(); }
})();

/* Router lanes */
const tiers = [["simple", "zai/glm-5.3-flash"], ["standard", "anthropic/claude-sonnet-5"], ["complex", "anthropic/claude-opus-5"]];
const prompts = [[0, "rename userID to userId in this file", "0.91"], [2, "migrate the session store from JSON to SQLite", "0.89"], [1, "write a table test for parseDuration", "0.77"], [0, "what does this regex match?", "0.94"], [2, "split the monolith handler into services", "0.86"], [1, "add pagination to the /orders endpoint", "0.81"]];
const lanes = $("lanes");
lanes.innerHTML = tiers.map((t, i) => `<div class="lane ${t[0]}"><span class="tier">${t[0]}</span><span class="last" id="kh-last-${i}">waiting</span><span class="model">${e(t[1])}</span></div>`).join("");
let pi = 0;
const route = () => {
  const [tier, text] = prompts[pi]; pi = (pi + 1) % prompts.length;
  $("incoming").textContent = text;
  [...lanes.children].forEach(l => l.classList.remove("on"));
  const lane = lanes.children[tier]; void lane.offsetWidth;
  $("last-" + tier).textContent = text; lane.classList.add("on");
};
prompts.slice(0, 3).forEach(() => route());
if (!reduce) setInterval(route, 2600);

/* Subagent fan-out */
const subs = [["researcher", "map payment retries in internal/checkout", "3.2s"], ["implementer", "add idempotency keys to POST /orders", "5.1s"], ["tester", "fuzz the cart totals calculator", "4.2s"], ["reviewer", "audit the diff for unsafe SQL", "5.8s"]];
const fan = $("fan"), merge = $("merge");
$("subs").innerHTML = subs.map(x => `<div class="sub"><b>[${x[0]}]</b><span>${e(x[1])}</span><div class="prog"><i style="--d:${x[2]}"></i></div></div>`).join("");
const runFan = () => { fan.classList.remove("run"); merge.classList.remove("done"); void fan.offsetWidth; fan.classList.add("run"); setTimeout(() => merge.classList.add("done"), 6000); };
if (reduce) merge.classList.add("done"); else { runFan(); setInterval(runFan, 9000); }

})();
