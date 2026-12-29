import { h, post, attempt, toast } from "./app.js";
import { makeTerm } from "./term.js";

export function open(root) {
  const box = h("div.term.full");
  root.append(h("div.row.between", h("h1", "Console"), h("div.row",
    h("button", { onclick: () => attempt(async () => { await post("shell/clear"); t.term.reset(); send("\f"); t.term.focus(); }) }, "Clear"),
    h("a.button", { href: "api/shell/output", download: "" }, "Export"))), box);
  const t = makeTerm(box, { cursorBlink: false });

  // One request at a time, so keys cannot overtake each other.
  let waiting = "", busy = false;
  async function send(text) {
    waiting += text;
    if (busy) return;
    busy = true;
    while (waiting) {
      const now = waiting;
      waiting = "";
      try { await post("shell/input", { text: now }); } catch (e) { toast(e.message, true); waiting = ""; }
    }
    busy = false;
  }
  t.term.onData(send);
  const size = () => post("shell/resize", { cols: t.term.cols, rows: t.term.rows }).catch(() => {});
  t.term.onResize(size);
  size();
  t.term.focus();
  return () => t.close();
}
