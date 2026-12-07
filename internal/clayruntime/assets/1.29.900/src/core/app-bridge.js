// The page side of an HTML Clay app window's bridge. Only the top-level page of
// an app window has the `clay` message handler; in a tab, an iframe, or any
// other browser every app power stays null. The launcher and the host check
// everything again: nothing here is a security boundary.

const MAX_IN_FLIGHT = 8;
const BRIDGED = new Set(["app", "ai", "files"]);

let nextId = 0;
let inFlight = 0;
const queue = [];
const streams = new Map();
const revokeHandlers = new Set();
let listening = false;

export class AppError extends Error {
  constructor(code, message, url) {
    super(message || code);
    this.name = "AppError";
    this.code = code;
    if (url) this.url = url;
  }
}

export function inAppWindow() {
  try {
    return window === window.top && typeof window.webkit?.messageHandlers?.clay?.postMessage === "function";
  } catch {
    return false;
  }
}

function listen() {
  if (listening) return;
  listening = true;
  window.addEventListener("clayapp", (event) => {
    const detail = event.detail;
    if (!detail || typeof detail !== "object") return;
    if (detail.kind === "event" && detail.name === "text") {
      streams.get(String(detail.id))?.(typeof detail.data === "string" ? detail.data : "");
    } else if (detail.kind === "revoke" && Array.isArray(detail.powers)) {
      for (const handler of [...revokeHandlers]) {
        try {
          handler(detail.powers.slice());
        } catch (error) {
          console.error(error);
        }
      }
    }
  });
}

function post(message) {
  return Promise.resolve().then(() => window.webkit.messageHandlers.clay.postMessage(message));
}

// call sends one bridge call. More than eight at once wait in a queue, so a
// page never meets the launcher's own limit.
export function call(power, method, args = {}, { signal, onText } = {}) {
  listen();
  return new Promise((resolve, reject) => {
    if (signal?.aborted) {
      reject(new AppError("stopped"));
      return;
    }
    const run = () => {
      const id = String(++nextId);
      inFlight++;
      if (onText) streams.set(id, onText);
      const abort = () => {
        post({ cancel: id }).catch(() => {});
      };
      signal?.addEventListener("abort", abort, { once: true });
      post({ id, power, method, args })
        .then(
          (reply) => {
            if (reply && reply.ok === true) resolve(reply.value);
            else reject(new AppError(reply?.code || "io_error", reply?.message, reply?.url));
          },
          () => reject(new AppError("host_gone")),
        )
        .finally(() => {
          inFlight--;
          streams.delete(id);
          signal?.removeEventListener("abort", abort);
          queue.shift()?.();
        });
    };
    if (inFlight < MAX_IN_FLIGHT) {
      run();
      return;
    }
    queue.push(run);
    signal?.addEventListener(
      "abort",
      () => {
        const at = queue.indexOf(run);
        if (at >= 0) {
          queue.splice(at, 1);
          reject(new AppError("stopped"));
        }
      },
      { once: true },
    );
  });
}

// appFeature is clay.use(name) for an app power: null unless this is an app
// window and the host says the power is there for this app.
export async function appFeature(name) {
  if (!BRIDGED.has(name) || !inAppWindow()) return null;
  let info;
  try {
    info = await call(name, "use");
  } catch {
    return null;
  }
  if (name === "app") return makeApp(info);
  if (name === "ai") return makeAI();
  if (name === "files") return makeFiles();
  return null;
}

const done = () => undefined;

function makeApp(info) {
  const document = Object.freeze({
    id: "document",
    name: String(info?.document?.name ?? ""),
    readText: () => call("app", "readDocument"),
  });
  return Object.freeze({
    platform: info?.platform ?? "macos",
    document,
    setTitle: (title) => call("app", "setTitle", { title: String(title) }).then(done),
    getBounds: () => call("app", "getBounds"),
    setBounds: (b = {}) => {
      const args = {};
      for (const key of ["x", "y", "width", "height"]) if (b[key] != null) args[key] = Number(b[key]);
      return call("app", "setBounds", args).then(done);
    },
    setBadge: (text) => call("app", "setBadge", { text: text == null ? null : String(text) }).then(done),
    setMenu: () => Promise.reject(new AppError("unavailable", "Custom app menus are not available in this version of HTML Clay, so keep controls inside the page for now.")),
    onMenu: () => () => {},
    onRevoke: (handler) => {
      if (typeof handler !== "function") throw new TypeError("Pass a callback function to app.onRevoke.");
      listen();
      revokeHandlers.add(handler);
      return () => revokeHandlers.delete(handler);
    },
    focus: () => call("app", "focus").then(done),
  });
}

function makeAI() {
  return Object.freeze({
    ask(prompt, o = {}) {
      if (o.read != null) return Promise.reject(new AppError("unavailable", "Ask AI cannot read files in this version of HTML Clay, so pass the text in prompt instead."));
      const args = { prompt: String(prompt) };
      if (o.system != null) args.system = String(o.system);
      if (o.json) args.json = true;
      return call("ai", "ask", args, { signal: o.signal, onText: typeof o.onText === "function" ? o.onText : undefined });
    },
    available: () => call("ai", "available"),
  });
}

function only(o, keys) {
  const out = {};
  for (const key of keys) if (o?.[key] != null) out[key] = o[key];
  return out;
}

function makeFiles() {
  const wrap = (h) => (h && typeof h === "object" ? (h.kind === "directory" ? folderHandle(h) : fileHandle(h)) : null);
  return Object.freeze({
    chooseFolder: (o) => call("files", "chooseFolder", only(o, ["title", "keep"])).then(wrap),
    chooseFile: (o) => call("files", "chooseFile", only(o, ["title", "extensions", "keep"])).then(wrap),
    saveFile: (o) => call("files", "saveFile", only(o, ["suggestedName"])).then(wrap),
    kept: () => call("files", "kept").then((list) => (Array.isArray(list) ? list.map(wrap).filter(Boolean) : [])),
  });
}

function fileHandle(h) {
  const op = (method, extra) => call("files", method, { handle: h.id, ...extra });
  return Object.freeze({
    id: h.id,
    name: h.name,
    kind: "file",
    readText: () => op("readText"),
    readBytes: () => op("readBytes").then(fromBase64),
    writeText: (text) => op("writeText", { text: String(text) }).then(done),
    writeBytes: (bytes) => op("writeBytes", { bytes: toBase64(bytes) }).then(done),
  });
}

function folderHandle(h) {
  const op = (method, rel, extra) => call("files", method, { handle: h.id, path: rel == null ? "" : String(rel), ...extra });
  return Object.freeze({
    id: h.id,
    name: h.name,
    kind: "directory",
    readText: (rel) => op("readText", rel),
    readBytes: (rel) => op("readBytes", rel).then(fromBase64),
    writeText: (rel, text) => op("writeText", rel, { text: String(text) }).then(done),
    writeBytes: (rel, bytes) => op("writeBytes", rel, { bytes: toBase64(bytes) }).then(done),
    list: (rel) => op("list", rel),
    stat: (rel) => op("stat", rel),
    mkdir: (rel) => op("mkdir", rel).then(done),
    remove: (rel) => op("remove", rel).then(done),
  });
}

function toBase64(bytes) {
  const view = bytes instanceof Uint8Array ? bytes : new Uint8Array(bytes);
  let text = "";
  for (let i = 0; i < view.length; i += 0x8000) text += String.fromCharCode(...view.subarray(i, i + 0x8000));
  return btoa(text);
}

function fromBase64(text) {
  const raw = atob(String(text ?? ""));
  const out = new Uint8Array(raw.length);
  for (let i = 0; i < raw.length; i++) out[i] = raw.charCodeAt(i);
  return out;
}
