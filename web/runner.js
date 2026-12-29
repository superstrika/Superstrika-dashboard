import { h, get, post, api, attempt, toast, on, state, confirm } from "./app.js";
import { makeTerm } from "./term.js";

const KEYS = { ArrowLeft: 0xff51, ArrowUp: 0xff52, ArrowRight: 0xff53, ArrowDown: 0xff54, Enter: 13, Escape: 27, Backspace: 8, Tab: 9 };
const remember = (path) => "run:" + path;

export function open(root, args) {
  let data = null, file = null, customOpen = false, closed = false;
  const tree = h("div.panel.tree", h("p.empty", "Reading the robot files…"));
  const setup = h("div.panel.stack");
  const start = h("button.primary", { onclick: run }, "Start");
  const stop = h("button.danger", { onclick: () => attempt(() => post("runner/stop", {})) }, "Stop");
  const force = h("button.stop", { onclick: () => attempt(() => post("runner/stop", { force: true })) }, "Force stop");
  const status = h("span.dim.small");
  const previews = h("div.previews");
  const box = h("div.term");
  const line = h("input", { placeholder: "Text for the program, then Enter", "aria-label": "Input for the program", autocomplete: "off" });
  const inputRow = h("form.row", { onsubmit: (e) => { e.preventDefault(); attempt(() => post("runner/input", { text: line.value + "\n" })); line.value = ""; } }, h("div.grow", line), h("button", "Send"));
  const warning = h("div");
  const output = h("div.panel.stack", h("div.row.between", h("h2", "Output"), h("div.row",
    h("button.plain", { onclick: () => attempt(async () => { await post("runner/clear"); t.term.reset(); }) }, "Clear"),
    h("a.button", { href: "api/runner/output", download: "" }, "Export output"),
    h("button", { onclick: exportLog }, "Export robot log"))), previews, box, inputRow);
  root.append(h("h1", "Runner"), warning, h("div.runner", tree, h("div.stack", setup, output)));
  const t = makeTerm(box, { convertEol: true, disableStdin: true });

  async function exportLog() {
    await attempt(async () => {
      const r = await fetch("api/runner/log");
      if (!r.ok) throw new Error((await r.json()).error);
      const link = h("a", { href: URL.createObjectURL(await r.blob()), download: "robot-log.log" });
      link.click();
      URL.revokeObjectURL(link.href);
    });
  }

  function drawTree() {
    const folders = { kids: {}, files: [] };
    for (const f of data.files) {
      const parts = f.path.split("/");
      let at = folders;
      for (const p of parts.slice(0, -1)) at = at.kids[p] ||= { kids: {}, files: [] };
      at.files.push(f);
    }
    const draw = (node) => [
      node.files.map((f) => {
        const name = f.path.split("/").pop();
        return h("button" + (f.hasMain || f.path === data.mainFile ? "" : ".nomain"), {
          "aria-current": f === file ? "true" : null, onclick: () => choose(f),
        }, name, f.error ? h("span.tag", "error") : data.custom.includes(f.path) ? h("span.tag", "custom") : !f.hasMain && f.path !== data.mainFile ? h("span.tag", "no main") : null);
      }),
      Object.entries(node.kids).map(([name, kid]) => h("div", h("button.folder", {
        "aria-expanded": "true", onclick: (e) => { const k = e.currentTarget.nextSibling; k.hidden = !k.hidden; e.currentTarget.setAttribute("aria-expanded", String(!k.hidden)); },
      }, name + "/"), h("div.kids", draw(kid)))),
    ];
    tree.replaceChildren(...draw(folders).flat(3));
  }

  function choose(f) {
    file = f;
    localStorage.setItem("run:last", f.path);
    history.replaceState(null, "", "#runner?file=" + encodeURIComponent(f.path));
    drawTree();
    drawSetup();
  }

  let fields = [], extra, useCustom, usePreview;
  function drawSetup() {
    if (!file) { setup.replaceChildren(h("p.empty", "Choose a file to run.")); return; }
    const saved = JSON.parse(localStorage.getItem(remember(file.path)) || "{}");
    fields = file.flags.filter((f) => !f.positional || f.names.length).map((f) => {
      const old = saved[f.flag];
      const help = [f.help, f.rejected ? "The robot package does not know this flag, so the program would stop with an error." : ""].filter(Boolean).join(" ");
      if (/^store_(true|false|const)$|^count$/.test(f.action)) {
        const box = h("input", { type: "checkbox", checked: !!old && !f.rejected, disabled: f.rejected });
        if (f.flag === "--showLiveFeed") box.addEventListener("change", () => { usePreview.checked = box.checked; });
        return { f, value: () => box.checked ? [f.flag] : [], keep: () => box.checked, el: h("div", h("label.check", box, h("code", f.flag)), h("p.help", help)) };
      }
      const hint = f.default === null || f.default === undefined ? (Array.isArray(f.metavar) ? f.metavar.join(" ") : "not set") : String(f.default);
      const box = f.choices ? h("select", h("option", { value: "" }, `Default (${hint})`), f.choices.map((c) => h("option", String(c)))) :
        h("input", { placeholder: hint, disabled: f.rejected, inputMode: /int|float/.test(f.type) ? "decimal" : "text" });
      if (old && !f.rejected) box.value = old;
      return {
        f, keep: () => box.value,
        value: () => {
          const text = box.value.trim();
          if (!text) return [];
          const values = f.nargs && f.nargs !== "?" ? text.split(/[\s,]+/) : [text];
          return f.positional ? values : [f.flag, ...values];
        },
        el: h("label.field", h("code", f.flag), box, h("p.help", help)),
      };
    });
    extra = h("input", { placeholder: "Other flags, as you would type them", value: saved.extra || "" });
    usePreview = h("input", { type: "checkbox", checked: !!saved.preview });
    useCustom = h("input", { type: "checkbox", checked: data.custom.includes(file.path) && saved.custom !== false });
    useCustom.addEventListener("change", () => { if (useCustom.checked && !data.custom.includes(file.path)) { useCustom.checked = false; if (!customOpen) toggleCustom(); toast("Save your code first"); } });
    const editor = h("div");
    async function toggleCustom() {
      customOpen = !customOpen;
      if (!customOpen) { editor.replaceChildren(); return; }
      const c = await attempt(() => get("runner/custom?path=" + encodeURIComponent(file.path)));
      if (!c) return;
      const code = h("textarea", { rows: 12, value: c.saved ? c.code : c.original || 'if __name__ == "__main__":\n    ', spellcheck: false, "aria-label": "Custom main code" });
      code.addEventListener("keydown", (e) => { if (e.key === "Tab" && !e.shiftKey) { e.preventDefault(); code.setRangeText("    ", code.selectionStart, code.selectionEnd, "end"); } });
      const save = async (text, note) => {
        await api("PUT", "runner/custom", { path: file.path, code: text });
        const has = data.custom.includes(file.path);
        if (text && !has) data.custom.push(file.path);
        if (!text && has) data.custom.splice(data.custom.indexOf(file.path), 1);
        useCustom.checked = !!text;
        drawTree();
        toast(note);
      };
      editor.replaceChildren(h("div.stack", { style: "gap:10px" }, h("p.small.dim", "This replaces the file's main block for your runs only. The robot file does not change."), code, h("div.row",
        h("button", { onclick: () => attempt(() => save(code.value, "Saved")) }, "Save code"),
        h("button.plain", { onclick: () => attempt(async () => { await save("", "Your code was removed"); code.value = c.original; }) }, "Back to the original"))));
    }
    setup.replaceChildren(...[
      h("div.row.between", h("div.grow", h("h2", file.path), h("p.small.dim", file.how === "module" ? `python -m ${file.target}` : `python ${file.target}`)), h("div.row", status, start, stop, force)),
      file.error ? h("p.problem", file.error) : null,
      !file.hasMain && file.path !== data.mainFile ? h("p.small.dim", "This file has no main block, so running it only loads it. You can add your own main code below.") : null,
      fields.length ? h("div.flags", fields.map((f) => f.el)) : null,
      h("label.field", h("span", "Extra flags"), extra),
      file.showsWindow ? h("label.check", usePreview, h("span", "Live preview ", h("span.dim.small", "Shows the program's camera windows here. Costs some speed."))) : null,
      h("div.row", h("label.check", useCustom, "Run with custom main code"), h("button.plain", { onclick: toggleCustom }, "Edit code")),
      editor].filter(Boolean));
    customOpen = false;
    showRun();
  }

  async function run() {
    const saved = { extra: extra.value, custom: useCustom.checked, preview: usePreview.checked };
    for (const f of fields) saved[f.f.flag] = f.keep();
    localStorage.setItem(remember(file.path), JSON.stringify(saved));
    // argparse needs positional values after the flags with a fixed count, so they go last.
    const list = [...fields].sort((a, b) => a.f.positional - b.f.positional).flatMap((f) => f.value());
    const started = await attempt(() => post("runner/start", { path: file.path, flags: list, extra: extra.value, custom: useCustom.checked, preview: file.showsWindow && usePreview.checked }));
    if (!started) return;
    output.scrollIntoView({ behavior: "smooth", block: "start" });
    line.focus({ preventScroll: true });
  }

  let shown = "";
  function showRun() {
    const r = state.run;
    start.disabled = r.running || !file;
    start.hidden = r.running;
    stop.hidden = !r.running || r.stopping;
    force.hidden = !r.stopping;
    inputRow.hidden = !r.running;
    status.textContent = r.running ? (r.stopping ? "Stopping…" : "Running") : r.id ? `${r.result} after ${r.seconds.toFixed(1)} s` : "";
    const key = r.running ? r.id + ":" + r.windows.join("|") : "";
    if (key !== shown) {
      shown = key;
      previews.replaceChildren(...(r.running ? r.windows : []).map((name) => h("figure", { tabIndex: 0, onkeydown: sendKey },
        h("img", { src: "api/stream?from=run&n=" + r.id + "&window=" + encodeURIComponent(name), alt: "Live picture: " + name }), h("figcaption", name + " (click it to send keys)"))));
    }
  }
  function sendKey(e) {
    if (e.ctrlKey || e.metaKey || e.altKey) return;
    const code = KEYS[e.key] || (e.key.length === 1 ? e.key.charCodeAt(0) : 0);
    if (!code) return;
    e.preventDefault();
    post("runner/key", { code }).catch(() => {});
  }

  const off = on("run", showRun);
  attempt(async () => {
    try { data = await get("runner/tree"); } catch (e) { tree.replaceChildren(h("p.problem", e.message)); drawSetup(); return; }
    if (closed) return;
    if (data.warning) warning.replaceChildren(h("div.notice", data.warning));
    const want = args.get("file") || state.run.path || localStorage.getItem("run:last") || data.mainFile;
    file = data.files.find((f) => f.path === want) || data.files[0];
    if (file) localStorage.setItem("run:last", file.path);
    drawTree();
    drawSetup();
  });
  drawSetup();
  return () => { closed = true; off(); t.close(); previews.replaceChildren(); };
}
