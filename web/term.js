// The terminal view that the Runner and the Console share.
import { Terminal } from "./vendor/xterm.mjs";
import { FitAddon } from "./vendor/addon-fit.mjs";
import { on } from "./app.js";

export function makeTerm(box, options = {}) {
  const term = new Terminal({
    fontSize: 13, scrollback: 10000, fontFamily: 'ui-monospace, "SF Mono", Menlo, Consolas, monospace',
    theme: { background: "#0a0b0d", foreground: "#dfe4e8", cursor: "#ff7a1a", selectionBackground: "#ff7a1a55" }, ...options,
  });
  const fit = new FitAddon();
  term.loadAddon(fit);
  term.open(box);
  const refit = () => { if (box.offsetWidth) fit.fit(); };
  const observer = new ResizeObserver(refit);
  observer.observe(box);
  refit();
  const off = [
    on("output", (m) => {
      if (m.reset) term.reset();
      const text = atob(m.data), bytes = new Uint8Array(text.length);
      for (let i = 0; i < text.length; i++) bytes[i] = text.charCodeAt(i);
      term.write(bytes);
    }),
    on("resync", () => term.reset()), // the new event stream sends everything again
  ];
  return { term, close() { off.forEach((f) => f()); observer.disconnect(); term.dispose(); } };
}
