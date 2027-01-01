// Just enough of a browser and of LuCI to run the pages in Node: no layout, no styles. open(view, hash,
// daemon) runs a page. daemon has one function for each call of api.lua; it gets (id, body) and returns the answer,
// or a promise of it, or throws refuse(code). Time runs 50 times faster.
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const dir = process.env.LUCI_DIR || join(dirname(fileURLToPath(import.meta.url)), "..");
const flags = ["disabled", "checked", "selected"];

class Node extends EventTarget {
  parentNode = null;
  childNodes = [];
  get textContent() { return this.childNodes.map(c => c.textContent).join(""); }
  contains(n) { for (; n; n = n.parentNode) if (n === this) return true; return false; }
}

class Text extends Node {
  constructor(data) { super(); this.data = data; }
  get textContent() { return this.data; }
}

class Element extends Node {
  attrs = {};
  #value = null;
  constructor(tag, doc) { super(); this.tag = tag; this.doc = doc; }
  get id() { return this.attrs.id || ""; }
  set id(v) { this.attrs.id = v; }
  getAttribute(n) { return this.attrs[n] ?? null; }
  setAttribute(n, v) { this.attrs[n] = String(v); if (flags.includes(n)) this[n] = true; }
  get value() {
    if (this.tag == "select")
      return this.#value ?? (this.all(e => e.tag == "option" && e.selected)[0] || this.all(e => e.tag == "option")[0])?.attrs.value ?? "";
    return this.#value ?? this.attrs.value ?? "";
  }
  set value(v) { this.#value = String(v); }
  get classList() {
    const names = new Set((this.attrs.class || "").split(" ").filter(Boolean)), write = () => { this.attrs.class = [...names].join(" "); };
    return { add: n => { names.add(n); write(); }, remove: n => { names.delete(n); write(); }, contains: n => names.has(n) };
  }
  hasChildNodes() { return this.childNodes.length > 0; }
  replaceChildren(...nodes) {
    for (const c of this.childNodes) c.parentNode = null;
    this.childNodes = [];
    for (const n of nodes) { n.remove?.(); n.parentNode = this; this.childNodes.push(n); }
  }
  remove() {
    if (this.parentNode) this.parentNode.childNodes = this.parentNode.childNodes.filter(c => c !== this);
    this.parentNode = null;
  }
  after(...nodes) {
    const all = nodes.map(n => n instanceof Node ? n : new Text(String(n)));
    for (const n of all) n.parentNode = this.parentNode;
    this.parentNode.childNodes.splice(this.parentNode.childNodes.indexOf(this) + 1, 0, ...all);
  }
  all(fn) { return this.childNodes.flatMap(c => c instanceof Element ? [...fn(c) ? [c] : [], ...c.all(fn)] : []); }
  // "tag", ".class" and "[attribute]" are all that the pages use
  is(sel) { return sel[0] == "." ? this.classList.contains(sel.slice(1)) : sel[0] == "[" ? sel.slice(1, -1) in this.attrs : this.tag == sel; }
  querySelectorAll(sel) { return this.all(e => e.is(sel)); }
  querySelector(sel) { return this.querySelectorAll(sel)[0] || null; }
  closest(sel) { for (let n = this; n; n = n.parentNode) if (n.is(sel)) return n; return null; }
  focus() { this.doc.activeElement = this; }
  scrollIntoView() {}
}
Text.prototype.remove = Element.prototype.remove;

export const refuse = (code, message = code) => Object.assign(new Error(message), { code });
export const sleep = ms => new Promise(done => setTimeout(done, ms));

// until waits for a condition. It is what keeps a test running: the timers of the pages do not.
export async function until(what, fn) {
  for (let i = 0; i < 400; i++) {
    if (await fn()) return;
    await sleep(5);
  }
  throw new Error(`not within 2 s: ${what}`);
}

// held() is an answer that comes when the test says so
export function held() {
  let give;
  const promise = new Promise(done => { give = done; });
  return { promise, give };
}

String.prototype.format = function (...args) { return this.replace(/%[ds]/g, () => String(args.shift())); };

export async function open(view, hash, daemon, { write = true } = {}) {
  const doc = { hidden: false, activeElement: null, createElement: tag => new Element(tag, doc), createTextNode: t => new Text(t) };
  const window = new EventTarget();
  const location = { get hash() { return hash ? "#" + hash : ""; }, set hash(h) { hash = String(h).replace(/^#/, ""); window.onhashchange?.(); } };
  const asked = [];
  const fetch = async (url, { body }) => {
    const name = body.get("call"), id = body.get("id"), sent = body.has("body") ? JSON.parse(body.get("body")) : undefined;
    asked.push({ name, id, body: sent });
    const reply = (status, data) => ({ status, ok: status == 200, headers: new Headers(), json: async () => structuredClone(data) });
    try {
      if (!daemon[name]) throw new Error(`the test has no answer for ${name}`);
      return reply(200, await daemon[name](id, sent));
    } catch (e) {
      if (!e.code) console.error(e);
      return reply(409, { error: { code: e.code || "internal", message: e.message } });
    }
  };
  const env = {
    _: s => s, window, document: doc, location, fetch, Node, L: { env: { token: "t" }, url: p => p, hasViewPermission: () => write, notifySessionExpiry() {} },
    setTimeout: (fn, ms) => setTimeout(fn, (ms || 0) / 50).unref(), baseclass: { extend: o => o }, view: { extend: o => o }
  };
  const load = (file, more = {}) => {
    const all = { ...env, ...more };
    return new Function(...Object.keys(all), readFileSync(join(dir, file), "utf8"))(...Object.values(all));
  };
  const frame = await load(`${view}.js`, { office: load("common.js") }).render();
  const named = (sel, name) => frame.querySelectorAll(sel).find(b => b.textContent == name || b.attrs["aria-label"] == name || b.attrs["data-key"] == name);
  const page = {
    frame, window, location, asked,
    text: () => frame.childNodes.filter(c => c.tag != "style").map(c => c.textContent).join(" "),
    shows: what => until(`the page shows "${what}"; it shows: ${page.text()}`, () => page.text().includes(what)),
    button: name => named("button", name),
    input: name => named("input", name) || named("select", name),
    row: name => frame.querySelectorAll("tr").find(r => r.textContent.startsWith(name))?.textContent,
    click(name) {
      const b = page.button(name);
      if (!b || b.disabled) throw new Error(`no button "${name}" to click; the page shows: ${page.text()}`);
      b.dispatchEvent(new Event("click"));
    },
    set(name, value, event = "change") {
      const i = page.input(name);
      i[typeof value == "boolean" ? "checked" : "value"] = value;
      i.dispatchEvent(new Event(event));
    }
  };
  return page;
}
