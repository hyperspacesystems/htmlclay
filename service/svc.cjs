'use strict';
// The headless service runner: one HTML file's service code, run under Node's
// permission model with no addons and no code generation from strings. Hyperclay
// Desktop starts it as
//
//   node --permission --allow-fs-read=<this file> --no-addons \
//        --disallow-code-generation-from-strings <this file>
//
// and speaks NDJSON with it on stdin and stdout. Nothing else reaches this
// process: no environment of the host's, no modules but Node's own, and no file
// but this script. The service code arrives in the boot line and is imported
// from a data: URL, once, through a one-shot module hook.

const writeRaw = process.stdout.write.bind(process.stdout);
const stdin = process.stdin;
const util = require('node:util');
const mod = require('node:module');

// Everything the service prints, and anything it writes to stdout, goes to
// stderr, so its own logs never corrupt the NDJSON on stdout.
const stderrWrite = process.stderr.write.bind(process.stderr);
try {
  Object.defineProperty(process.stdout, 'write', {
    value: (...args) => stderrWrite(...args),
    writable: false,
    configurable: false,
  });
} catch {}
const { Console } = require('node:console');
const serviceConsole = new Console(process.stderr, process.stderr);
try {
  Object.defineProperty(globalThis, 'console', {
    value: serviceConsole,
    writable: false,
    configurable: false,
  });
} catch {
  globalThis.console = serviceConsole;
}

function trySendFrame(obj) {
  try {
    writeRaw(JSON.stringify(obj) + '\n');
    return { ok: true };
  } catch (err) {
    return { ok: false, err };
  }
}

function sendFrame(obj) {
  trySendFrame(obj);
}

function denied(message) {
  const err = new TypeError(message);
  err.code = 'ERR_ACCESS_DENIED';
  return err;
}

// The one line each call may not cross: loopback, link-local and private IPv6,
// and every numeric spelling of them. WHATWG URL parsing normalizes most of
// these; the rest are refused here.
function ipv4Parts(host) {
  const dotted = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/.exec(host);
  if (dotted) {
    const parts = dotted.slice(1, 5).map((p) => Number(p));
    if (parts.every((n) => n >= 0 && n <= 255)) return parts;
    return null;
  }
  let value = null;
  if (/^0x[0-9a-f]+$/.test(host)) value = Number.parseInt(host.slice(2), 16);
  else if (/^0[0-7]+$/.test(host)) value = Number.parseInt(host.slice(1), 8);
  else if (/^\d+$/.test(host)) value = Number.parseInt(host, 10);
  if (value === null || !Number.isFinite(value) || value < 0 || value > 0xffffffff) return null;
  return [(value >>> 24) & 255, (value >>> 16) & 255, (value >>> 8) & 255, value & 255];
}

function blockedIPv4(parts) {
  if (!parts) return false;
  const [a, b] = parts;
  return a === 127 || a === 0 || a === 10 || (a === 169 && b === 254) || (a === 172 && b >= 16 && b <= 31) || (a === 192 && b === 168);
}

function blockedHost(rawHost) {
  const host = String(rawHost || '').toLowerCase().replace(/^\[|\]$/g, '');
  if (!host) return true;
  if (host === 'localhost' || host.endsWith('.localhost')) return true;
  if (host === '::' || host === '::1' || host === '0.0.0.0') return true;
  if (blockedIPv4(ipv4Parts(host))) return true;
  // An IPv6 address, possibly carrying an IPv4 tail (::ffff:127.0.0.1 or normalized ::ffff:7f00:1).
  if (host.includes(':')) {
    const mappedHex = /^(?:0*:){0,5}(?::|0:)?ffff:([0-9a-f]{1,4}):([0-9a-f]{1,4})$/.exec(host);
    if (mappedHex) {
      const hi = Number.parseInt(mappedHex[1], 16);
      const lo = Number.parseInt(mappedHex[2], 16);
      if (blockedIPv4([(hi >>> 8) & 255, hi & 255, (lo >>> 8) & 255, lo & 255])) return true;
    }
    const tail = host.slice(host.lastIndexOf(':') + 1);
    if (tail.includes('.') && blockedIPv4(ipv4Parts(tail))) return true;
    if (/^fe[89ab][0-9a-f]/.test(host) || /^fc[0-9a-f]/.test(host) || /^fd[0-9a-f]/.test(host)) return true;
  }
  return false;
}

// fetch reaches the internet through Hyperclay Desktop and nothing on this computer: a
// service cannot ask Hyperclay Desktop's own control port, another local program, or a
// cloud metadata endpoint what it may do. Hyperclay Desktop does the network call
// itself, checking every address and refusing every redirect, so no dispatcher,
// no redirect and no DNS answer can route around this.
const RequestCtor = globalThis.Request;
const HeadersCtor = globalThis.Headers;
const ResponseCtor = globalThis.Response;
const requestUrlGetter = RequestCtor && Object.getOwnPropertyDescriptor(RequestCtor.prototype, 'url')
  ? Object.getOwnPropertyDescriptor(RequestCtor.prototype, 'url').get
  : null;

function fetchInputURL(input) {
  if (typeof RequestCtor === 'function' && requestUrlGetter && input instanceof RequestCtor) {
    return requestUrlGetter.call(input);
  }
  if (input instanceof URL) return input.href;
  if (typeof input === 'string') return input;
  throw denied('fetch requires a URL string, URL, or Request.');
}

async function fetchBody(init, input, method) {
  if (init && Object.prototype.hasOwnProperty.call(init, 'body') && init.body !== undefined && init.body !== null) {
    const body = init.body;
    if (typeof body === 'string') return Buffer.from(body, 'utf8');
    if (body instanceof Uint8Array) return Buffer.from(body.buffer, body.byteOffset, body.byteLength);
    if (body instanceof ArrayBuffer) return Buffer.from(body);
    if (ArrayBuffer.isView(body)) return Buffer.from(body.buffer, body.byteOffset, body.byteLength);
    throw denied('The fetch body must be text or bytes.');
  }
  if (method !== 'GET' && method !== 'HEAD' && typeof RequestCtor === 'function' && input instanceof RequestCtor) {
    return Buffer.from(await input.arrayBuffer());
  }
  return Buffer.alloc(0);
}

const clayFetch = async (input, init) => {
  const options = init && typeof init === 'object' ? init : {};
  const rawUrl = fetchInputURL(input);
  let parsed;
  try {
    parsed = new URL(rawUrl);
  } catch (err) {
    throw denied('This URL cannot be read: ' + String((err && err.message) || err));
  }
  if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
    throw denied('Headless service apps may only fetch http and https URLs.');
  }
  const fromRequest = typeof RequestCtor === 'function' && input instanceof RequestCtor ? input : null;
  const method = String(options.method || (fromRequest && fromRequest.method) || 'GET').toUpperCase();
  const headers = {};
  const source = options.headers !== undefined ? options.headers : fromRequest ? fromRequest.headers : undefined;
  if (source !== undefined && source !== null) {
    new HeadersCtor(source).forEach((value, key) => {
      headers[key] = value;
    });
  }
  const body = await fetchBody(options, input, method);
  const reply = await powerRequest('net', 'fetch', {
    url: parsed.href,
    method,
    headers,
    bodyBase64: body.length ? body.toString('base64') : '',
  }, options.signal);
  if (!reply.ok) {
    if (reply.code === 'ERR_ACCESS_DENIED') throw denied(reply.message || 'Fetch blocked.');
    throw failure(reply);
  }
  const value = valueOf(reply) || {};
  const status = Number(value.status) || 200;
  const responseInit = { status, statusText: value.statusText || '', headers: value.headers || {} };
  const bytes = Buffer.from(value.bodyBase64 || '', 'base64');
  if (status === 204 || status === 205 || status === 304) {
    return new ResponseCtor(null, responseInit);
  }
  return new ResponseCtor(bytes, responseInit);
};
try {
  Object.defineProperty(globalThis, 'fetch', { value: clayFetch, writable: false, configurable: false });
} catch {}

// The network clients and Node internals a service might use to reach around
// Hyperclay Desktop's fetch are closed before any service code runs.
function lockGlobal(name, value) {
  try {
    Object.defineProperty(globalThis, name, { value, writable: false, configurable: false });
  } catch {
    try {
      globalThis[name] = value;
    } catch {}
  }
}
function disabledConstructor(message) {
  return function () {
    throw denied(message);
  };
}
lockGlobal('WebSocket', disabledConstructor('WebSocket is disabled in headless service apps.'));
lockGlobal('EventSource', disabledConstructor('EventSource is disabled in headless service apps.'));
try {
  Object.defineProperty(globalThis, Symbol.for('undici.globalDispatcher.1'), {
    value: Object.freeze({
      dispatch() {
        throw denied('Direct network dispatch is disabled in headless service apps.');
      },
    }),
    writable: false,
    configurable: false,
  });
} catch {}

try {
  Object.defineProperty(process, 'getBuiltinModule', { value: undefined, writable: false, configurable: false });
} catch {}
try {
  delete process.getBuiltinModule;
} catch {}
try {
  Object.defineProperty(process, 'dlopen', {
    value: () => {
      const err = new Error('Native addons are disabled');
      err.code = 'ERR_ACCESS_DENIED';
      throw err;
    },
    writable: false,
    configurable: false,
  });
} catch {}
try {
  Object.defineProperty(process, 'binding', {
    value: () => {
      const err = new Error('Internal bindings are disabled');
      err.code = 'ERR_ACCESS_DENIED';
      throw err;
    },
    writable: false,
    configurable: false,
  });
} catch {}
try {
  Object.defineProperty(process, 'kill', {
    value: () => {
      throw denied('Signalling processes is disabled in headless service apps.');
    },
    writable: false,
    configurable: false,
  });
} catch {}

const handlers = new Map();
const inFlight = new Map();
const pendingPower = new Map();
let booted = false;
let powerSeq = 0;

function abortError(message) {
  const err = new Error(message || 'The call was stopped.');
  err.code = 'cancelled';
  return err;
}

function failure(reply) {
  const err = new Error(reply.message || 'The call failed.');
  err.code = typeof reply.code === 'string' && reply.code ? reply.code : 'service_failed';
  return err;
}

// powerRequest sends one call of a power to Hyperclay Desktop and answers its reply
// object. A signal asks Hyperclay Desktop to stop the work on the other side.
function powerRequest(power, method, args, signal, onStdout, onStderr) {
  return new Promise((resolve, reject) => {
    const id = 'p' + (powerSeq += 1);
    const entry = { resolve, reject, onStdout, onStderr, signal };
    if (signal) {
      if (signal.aborted) {
        reject(abortError());
        return;
      }
      entry.abort = () => {
        if (!pendingPower.delete(id)) return;
        sendFrame({ type: 'power_cancel', id });
        reject(abortError());
      };
      signal.addEventListener('abort', entry.abort, { once: true });
    }
    pendingPower.set(id, entry);
    sendFrame({ type: 'power_call', id, power, method, args: args === undefined ? null : args });
  });
}

function valueOf(reply) {
  return reply && Object.prototype.hasOwnProperty.call(reply, 'value') ? reply.value : null;
}

async function callValue(power, method, args, opts) {
  const options = opts || {};
  const reply = await powerRequest(power, method, args, options.signal, options.onStdout, options.onStderr);
  if (!reply.ok) throw failure(reply);
  return valueOf(reply);
}

function handleID(handle) {
  if (handle && typeof handle === 'object') return String(handle.id);
  return handle === undefined || handle === null ? '' : String(handle);
}

function bytesToBase64(bytes) {
  const view = bytes instanceof Uint8Array ? bytes : new Uint8Array(bytes || []);
  return Buffer.from(view.buffer, view.byteOffset, view.byteLength).toString('base64');
}

function base64ToBytes(text) {
  return new Uint8Array(Buffer.from(String(text || ''), 'base64'));
}

const powerClients = {
  files: () => {
    const op = (method) => (handle, path, extra) =>
      callValue('files', method, Object.assign({ handle: handleID(handle), path: path === undefined ? '' : String(path) }, extra || {}));
    return {
      kept: () => callValue('files', 'kept', null),
      readText: (handle, path) => op('readText')(handle, path),
      readBytes: (handle, path) => op('readBytes')(handle, path).then(base64ToBytes),
      writeText: (handle, path, text) => {
        if (typeof text !== 'string') throw new TypeError('files.writeText takes the text to write.');
        return op('writeText')(handle, path, { text });
      },
      writeBytes: (handle, path, bytes) => op('writeBytes')(handle, path, { bytes: bytesToBase64(bytes) }),
      list: (handle, path) => op('list')(handle, path),
      stat: (handle, path) => op('stat')(handle, path),
      mkdir: (handle, path) => op('mkdir')(handle, path),
      remove: (handle, path) => op('remove')(handle, path),
    };
  },
  'full-access': () => {
    const op = (method) => (path, extra) => callValue('full-access', method, Object.assign({ path: String(path) }, extra || {}));
    return {
      run: (options) => {
        const opts = options || {};
        const args = {
          command: String(opts.command === undefined ? '' : opts.command),
          args: Array.isArray(opts.args) ? opts.args.map(String) : [],
          cwd: opts.cwd === undefined ? '' : String(opts.cwd),
          env: opts.env && typeof opts.env === 'object' ? opts.env : {},
          stdin: opts.stdin === undefined ? '' : String(opts.stdin),
          timeoutMs: Number.isFinite(opts.timeoutMs) ? opts.timeoutMs : 0,
          stream: Boolean(opts.onStdout || opts.onStderr),
        };
        return callValue('full-access', 'run', args, { signal: opts.signal, onStdout: opts.onStdout, onStderr: opts.onStderr });
      },
      readText: (path) => op('readText')(path),
      readBytes: (path) => op('readBytes')(path).then(base64ToBytes),
      writeText: (path, text) => {
        if (typeof text !== 'string') throw new TypeError('full-access.writeText takes the text to write.');
        return op('writeText')(path, { text });
      },
      writeBytes: (path, bytes) => op('writeBytes')(path, { bytes: bytesToBase64(bytes) }),
      list: (path) => op('list')(path),
      stat: (path) => op('stat')(path),
      mkdir: (path) => op('mkdir')(path),
      remove: (path) => op('remove')(path),
    };
  },
  ai: () => ({
    ask: (options) => {
      const opts = options || {};
      return callValue('ai', 'ask', opts, { signal: opts.signal });
    },
  }),
  clipboard: () => ({
    writeText: (text) => {
      if (typeof text !== 'string') throw new TypeError('clipboard.writeText takes the text to copy.');
      return callValue('clipboard', 'writeText', { text });
    },
    readText: () => callValue('clipboard', 'readText', null),
  }),
  notifications: () => ({
    show: (options) => {
      const opts = options || {};
      if (typeof opts.title !== 'string' || !opts.title.trim()) {
        throw new TypeError('notifications.show takes a title.');
      }
      return callValue('notifications', 'show', { title: opts.title, body: opts.body, tag: opts.tag });
    },
  }),
  data: () => ({
    readDocument: () => callValue('data', 'readDocument', null),
  }),
};

async function usePower(power) {
  let reply;
  try {
    reply = await powerRequest(String(power), 'use', null);
  } catch {
    return null;
  }
  if (!reply || !reply.ok) return null;
  const build = powerClients[power];
  if (!build) return null;
  return Object.freeze(build());
}

const clay = Object.freeze({
  provide(opName, fn) {
    if (typeof opName !== 'string' || typeof fn !== 'function') {
      throw new TypeError('clay.provide takes an op name and a function.');
    }
    handlers.set(opName, fn);
  },
  use(power) {
    return usePower(power);
  },
});

try {
  Object.defineProperty(globalThis, 'clay', { value: clay, writable: false, configurable: false });
} catch {
  globalThis.clay = clay;
}

// node:module's hook sees the one import this process makes: the service code.
// Every import the service code itself makes is refused, so it cannot reach a
// module no power brokers.
let allowedEntry = '';
if (typeof mod.registerHooks !== 'function') {
  sendFrame({ type: 'boot_error', message: 'Node 24 module.registerHooks is required.' });
  process.exit(3);
}
try {
  mod.registerHooks({
    resolve(specifier, context, nextResolve) {
      if (allowedEntry && specifier === allowedEntry) {
        allowedEntry = '';
        return nextResolve(specifier, context);
      }
      const err = new Error('Imports are blocked in headless service apps: ' + specifier);
      err.code = 'ERR_ACCESS_DENIED';
      throw err;
    },
  });
} catch (err) {
  sendFrame({ type: 'boot_error', message: 'Could not install module hooks: ' + String((err && err.message) || err) });
  process.exit(3);
}

function invoke(message) {
  const handler = handlers.get(message.op);
  const controller = new AbortController();
  if (!handler) {
    sendFrame({
      type: 'result',
      id: message.id,
      ok: false,
      code: 'unknown_op',
      message: 'This service does not provide ' + String(message.op) + '.',
    });
    return;
  }
  inFlight.set(message.id, controller);
  const args = message.args === undefined || message.args === null ? {} : message.args;
  const api = Object.freeze({
    signal: controller.signal,
    progress(data) {
      const sent = trySendFrame({ type: 'progress', id: message.id, data: data === undefined ? null : data });
      if (!sent.ok) {
        process.stderr.write('service: a progress value could not be serialized to JSON: ' +
          String((sent.err && sent.err.message) || sent.err) + '\n');
      }
    },
    caller: Object.freeze(message.caller && typeof message.caller === 'object' ? message.caller : {}),
  });
  let result;
  try {
    result = Promise.resolve(handler(args, api));
  } catch (err) {
    result = Promise.reject(err);
  }
  result.then(
    (value) => {
      inFlight.delete(message.id);
      const sent = trySendFrame({ type: 'result', id: message.id, ok: true, value: value === undefined ? null : value });
      if (!sent.ok) {
        trySendFrame({
          type: 'result',
          id: message.id,
          ok: false,
          code: 'service_failed',
          message: 'The result could not be serialized to JSON: ' + String((sent.err && sent.err.message) || sent.err),
        });
      }
    },
    (err) => {
      inFlight.delete(message.id);
      const code = controller.signal.aborted ? 'cancelled' : err && typeof err.code === 'string' ? err.code : 'service_failed';
      sendFrame({
        type: 'result',
        id: message.id,
        ok: false,
        code,
        message: String((err && err.message) || err),
      });
    },
  );
}

function powerReply(message) {
  const entry = pendingPower.get(message.id);
  if (!entry) return;
  pendingPower.delete(message.id);
  if (entry.signal && entry.abort) {
    entry.signal.removeEventListener('abort', entry.abort);
  }
  entry.resolve({
    ok: Boolean(message.ok),
    value: message.value,
    code: message.code,
    message: message.message,
  });
}

function powerEvent(message) {
  const entry = pendingPower.get(message.id);
  if (!entry) return;
  const sink = message.stream === 'stderr' ? entry.onStderr : entry.onStdout;
  if (typeof sink !== 'function') return;
  try {
    sink(message.data);
  } catch (err) {
    process.stderr.write('service: a stream callback threw: ' + String((err && err.message) || err) + '\n');
  }
}

function shutdown() {
  for (const controller of inFlight.values()) {
    try {
      controller.abort();
    } catch {}
  }
  inFlight.clear();
  pendingPower.clear();
  process.exit(0);
}

function handleMessage(message) {
  switch (message.type) {
    case 'invoke':
      invoke(message);
      return;
    case 'cancel': {
      const controller = inFlight.get(message.id);
      if (controller) controller.abort();
      return;
    }
    case 'power_reply':
      powerReply(message);
      return;
    case 'power_event':
      powerEvent(message);
      return;
    case 'shutdown':
      shutdown();
      return;
  }
}

async function boot(message) {
  if (!message || typeof message.serviceId !== 'string' || typeof message.serviceName !== 'string' ||
      typeof message.code !== 'string' || !Array.isArray(message.ops)) {
    sendFrame({ type: 'boot_error', message: 'The boot line is not a service boot.' });
    process.exit(3);
  }
  const entryUrl = 'data:text/javascript;base64,' + Buffer.from(message.code, 'utf8').toString('base64');
  allowedEntry = entryUrl;
  try {
    await import(entryUrl);
  } catch (err) {
    sendFrame({ type: 'boot_error', message: String((err && err.stack) || err) });
    process.exit(3);
  }
  booted = true;
  sendFrame({ type: 'ready', ops: Array.from(handlers.keys()) });
}

let pending = '';
let bootSeen = false;
stdin.setEncoding('utf8');
stdin.on('data', (chunk) => {
  pending += chunk;
  let index;
  while ((index = pending.indexOf('\n')) >= 0) {
    const line = pending.slice(0, index);
    pending = pending.slice(index + 1);
    if (!line.trim()) continue;
    let message;
    try {
      message = JSON.parse(line);
    } catch {
      continue;
    }
    if (!bootSeen) {
      if (!message || message.type !== 'boot') {
        sendFrame({ type: 'boot_error', message: 'The first line must be a boot.' });
        process.exit(3);
      }
      bootSeen = true;
      boot(message);
      continue;
    }
    if (!booted) {
      // Top-level service code may await clay.use(...) during boot; deliver
      // power replies, power events and shutdown before ready fires.
      if (message && (message.type === 'power_reply' || message.type === 'power_event' || message.type === 'shutdown')) {
        handleMessage(message);
      }
      continue;
    }
    handleMessage(message);
  }
});
stdin.on('end', shutdown);
stdin.on('close', shutdown);

process.on('uncaughtException', (err) => {
  process.stderr.write('service: uncaught: ' + String((err && err.stack) || err) + '\n');
  process.exit(1);
});
process.on('unhandledRejection', (err) => {
  process.stderr.write('service: unhandled rejection: ' + String((err && err.stack) || err) + '\n');
});
