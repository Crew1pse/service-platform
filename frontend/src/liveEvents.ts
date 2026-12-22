import { accountResourceURL } from "./api";

// A single account-scoped connection for the entire workspace.
// Payloads are intentionally ignored: each subscriber reloads its own API.
type Listener = () => void;
const listeners = new Set<Listener>();
let source: EventSource | undefined;
let connected = false;
let debounce: ReturnType<typeof setTimeout> | undefined;
let retry: ReturnType<typeof setTimeout> | undefined;
let version = 0;
const initialDelay = 3000;
const maxDelay = 30000;

export function liveConnected() { return connected; }

export function subscribeLive(listener: Listener) {
  listeners.add(listener);
  return () => { listeners.delete(listener); };
}

export function stopLive() {
  version++;
  source?.close();
  source = undefined;
  connected = false;
  if (debounce !== undefined) clearTimeout(debounce);
  if (retry !== undefined) clearTimeout(retry);
  debounce = retry = undefined;
}

export function startLive() {
  stopLive();
  if (typeof EventSource === "undefined") return;
  const token = version;
  let delay = initialDelay;

  function scheduleReconnect() {
    if (token !== version || retry !== undefined) return;
    retry = setTimeout(() => {
      retry = undefined;
      if (token === version) connect();
    }, delay);
    delay = Math.min(maxDelay, delay * 2);
  }

  function connect() {
    if (token !== version || source) return;
    let stream: EventSource;
    try {
      stream = new EventSource(accountResourceURL("/events"));
    } catch {
      scheduleReconnect();
      return;
    }
    source = stream;
    const active = () => token === version && source === stream;
    stream.addEventListener("open", () => {
      if (!active()) return;
      connected = true;
      delay = initialDelay;
    });
    stream.addEventListener("error", () => {
      if (!active()) return;
      connected = false;
      // EventSource handles transient errors in CONNECTING itself. A final
      // CLOSED state (e.g. HTTP 503) will never reconnect without a new instance.
      if (stream.readyState !== EventSource.CLOSED) return;
      stream.close();
      source = undefined;
      scheduleReconnect();
    });
    stream.addEventListener("refresh", () => {
      if (!active()) return;
      connected = true;
      delay = initialDelay;
      if (debounce !== undefined) return;
      debounce = setTimeout(() => {
        debounce = undefined;
        if (!active()) return;
        for (const listener of [...listeners]) listener();
      }, 120);
    });
  }

  connect();
}
