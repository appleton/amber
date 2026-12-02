import { tick } from "svelte";
import type { ScrollManager } from "../components/chat/ScrollManager";
import type { PublicSession } from "../features/session/public";
import "./viewportPreview.css";

export type ViewIdentity = {
  store: string;
  conversation: string;
  binding: string;
  seq: number;
  at: string;
};

type Row = { top: number; left: number; width: number; height: number; key: string; html: string };
export type ViewportPreview = ViewIdentity & {
  width: number;
  height: number;
  historyStart: number;
  scrollTop: number;
  scrollHeight: number;
  bottom: boolean;
  /** Only restore the anchor when the visible content cannot be serialized faithfully. */
  anchorOnly?: boolean;
  rows: Row[];
};

const limit = 50;
const maxBytes = 64 * 1024;
const keyOf = (store: string, id: string) => JSON.stringify([store, id]);
const persistedKeys = new Set<string>();
const memory = new Map<string, ViewportPreview>();
// Revisit from RAM can clone the sanitized row nodes prepared on departure.
const preparedRows = new WeakMap<ViewportPreview, HTMLElement[]>();
type RecordEntry = { key: string; used: number; view: ViewportPreview };
let database: Promise<IDBDatabase> | undefined;

function openDatabase() {
  database ??= new Promise<IDBDatabase>((resolve, reject) => {
    const request = indexedDB.open("camber-transcript-viewports-v1", 2);
    request.onupgradeneeded = () => {
      if (request.result.objectStoreNames.contains("views"))
        request.result.deleteObjectStore("views");
      request.result.createObjectStore("views", { keyPath: "key" }).createIndex("used", "used");
    };
    request.onsuccess = () => {
      request.result.onversionchange = () => {
        request.result.close();
        database = undefined;
      };
      resolve(request.result);
    };
    request.onerror = () => reject(request.error);
  }).catch((error) => {
    database = undefined;
    throw error;
  });
  return database;
}

function remember(key: string, view: ViewportPreview) {
  memory.delete(key);
  memory.set(key, view);
  if (memory.size > limit) memory.delete(memory.keys().next().value!);
}

function rememberPersistedKey(key: string) {
  persistedKeys.delete(key);
  persistedKeys.add(key);
  if (persistedKeys.size > limit) persistedKeys.delete(persistedKeys.values().next().value!);
}

function writeRecent(table: IDBObjectStore, key: string, view: ViewportPreview) {
  const index = table.index("used");
  const newest = index.openKeyCursor(null, "prev");
  newest.onsuccess = () => {
    const used = Number(newest.result?.key ?? 0) + 1;
    table.put({ key, used, view } satisfies RecordEntry).onsuccess = () =>
      rememberPersistedKey(key);
    const count = table.count();
    count.onsuccess = () => {
      if (count.result <= limit) return;
      const oldest = index.openKeyCursor();
      oldest.onsuccess = () => {
        if (oldest.result) {
          persistedKeys.delete(String(oldest.result.primaryKey));
          table.delete(oldest.result.primaryKey);
        }
      };
    };
  };
}
async function persist(key: string, view?: ViewportPreview) {
  const db = await openDatabase();
  const table = db.transaction("views", "readwrite").objectStore("views");
  if (view) writeRecent(table, key, view);
  else table.delete(key);
}

export function forgetViewport(store: string, id: string) {
  const key = keyOf(store, id);
  memory.delete(key);
  persistedKeys.delete(key);
  void persist(key).catch(() => {});
}

export function saveViewport(view: ViewportPreview) {
  if (new TextEncoder().encode(JSON.stringify(view)).length > maxBytes) {
    forgetViewport(view.store, view.conversation);
    return;
  }
  const key = keyOf(view.store, view.conversation);
  remember(key, view);
  void persist(key, view).catch(() => {});
}

export function matchesViewport(view: ViewIdentity | undefined, current: ViewIdentity | undefined) {
  return (
    view &&
    current &&
    view.store === current.store &&
    view.conversation === current.conversation &&
    view.seq === current.seq &&
    view.at === current.at &&
    view.binding === current.binding
  );
}

export function readViewport(
  current: ViewIdentity,
): ViewportPreview | Promise<ViewportPreview | undefined> | undefined {
  const key = keyOf(current.store, current.conversation);
  const cached = memory.get(key);
  if (cached) {
    if (!matchesViewport(cached, current)) return undefined;
    remember(key, cached);
    void persist(key, cached).catch(() => {});
    return cached;
  }
  return openDatabase()
    .then(
      (db) =>
        new Promise<ViewportPreview | undefined>((resolve, reject) => {
          const table = db.transaction("views", "readwrite").objectStore("views");
          const req = table.get(key);
          req.onsuccess = () => {
            const entry: RecordEntry | undefined = req.result;
            if (!entry || !matchesViewport(entry.view, current)) {
              resolve(undefined);
              return;
            }
            writeRecent(table, key, entry.view);
            remember(key, entry.view);
            resolve(entry.view);
          };
          req.onerror = () => reject(req.error);
        }),
    )
    .catch(() => undefined);
}

// The preview contains text, presentational elements and icon geometry only.
// Reconstruct with the same allowlist when reading persisted markup.
const tags = new Set(
  "div span p pre code strong em b i u s small blockquote ul ol li h1 h2 h3 h4 h5 h6 table thead tbody tr td th br hr a button svg path circle rect line polyline polygon g".split(
    " ",
  ),
);
const attrs = new Set(
  "class viewBox fill stroke stroke-width stroke-linecap stroke-linejoin d x y width height cx cy r x1 x2 y1 y2 points transform".split(
    " ",
  ),
);
function displayNode(node: Node): Node {
  if (!(node instanceof Element))
    return document.createTextNode(
      node.nodeType === Node.TEXT_NODE ? (node.textContent ?? "") : "",
    );
  const tag = node.localName;
  const svg = node.namespaceURI === "http://www.w3.org/2000/svg";
  const el =
    tags.has(tag) && svg
      ? document.createElementNS(node.namespaceURI, tag)
      : document.createElement(tags.has(tag) ? tag : "span");
  for (const attr of node.attributes) {
    if (attrs.has(attr.name) && !/url\s*\(/i.test(attr.value))
      el.setAttribute(attr.name, attr.value);
  }
  for (const child of node.childNodes) el.appendChild(displayNode(child));
  return el;
}

export function captureViewport(
  host: HTMLElement,
  identity: ViewIdentity,
  bottom: boolean,
  historyStart: number,
) {
  const rect = host.getBoundingClientRect();
  if (!rect.width || !rect.height) return;
  const rows: Row[] = [];
  const nodes: HTMLElement[] = [];
  let anchorOnly = false;
  for (const el of host.querySelectorAll<HTMLElement>(".virtual-list__row")) {
    if (el.parentElement?.closest(".virtual-list__row")) continue;
    const b = el.getBoundingClientRect();
    if (!b.height || b.bottom <= rect.top || b.top >= rect.bottom) continue;
    if (
      el.querySelector("img, video, canvas, iframe, diffs-container") ||
      (el.textContent?.length ?? 0) > maxBytes
    )
      anchorOnly = true;
    const node = anchorOnly ? undefined : (displayNode(el) as HTMLElement);
    if (node) nodes.push(node);
    rows.push({
      key: el.dataset.vkey ?? "",
      top: b.top - rect.top,
      left: b.left - rect.left,
      width: b.width,
      height: b.height,
      html: node?.outerHTML ?? "",
    });
  }
  if (rows.length) {
    const view = {
      ...identity,
      historyStart,
      width: rect.width,
      height: rect.height,
      scrollTop: host.scrollTop,
      scrollHeight: host.scrollHeight,
      bottom,
      anchorOnly,
      rows: anchorOnly ? rows.map((row) => ({ ...row, html: "" })) : rows,
    };
    if (!anchorOnly) preparedRows.set(view, nodes);
    saveViewport(view);
  }
}

export function paintViewport(layer: HTMLElement, view: ViewportPreview) {
  const rows = document.createDocumentFragment();
  const nodes = preparedRows.get(view);
  for (const [index, row] of view.rows.entries()) {
    let el: HTMLElement;
    const cached = nodes?.[index];
    if (cached) el = cached.cloneNode(true) as HTMLElement;
    else {
      const template = document.createElement("template");
      template.innerHTML = row.html;
      if (!template.content.firstElementChild) continue;
      el = displayNode(template.content.firstElementChild) as HTMLElement;
    }
    el.dataset.vkey = row.key;
    Object.assign(el.style, {
      position: "absolute",
      ...(view.bottom && view.scrollHeight > view.height
        ? { bottom: view.height - row.top - row.height + "px" }
        : { top: row.top + "px" }),
      left: row.left + "px",
      width: row.width + "px",
      height: row.height + "px",
      margin: "0",
    });
    rows.append(el);
  }
  layer.replaceChildren(rows);
}

export function pruneViewports(store: string, ids: ReadonlySet<string>) {
  for (const [key, view] of memory)
    if (view.store === store && !ids.has(view.conversation)) memory.delete(key);
  void openDatabase()
    .then((db) => {
      const req = db.transaction("views", "readwrite").objectStore("views").openKeyCursor();
      req.onsuccess = () => {
        const cursor = req.result;
        if (!cursor) return;
        const pair: unknown = JSON.parse(String(cursor.key));
        const [namespace, id] = Array.isArray(pair) ? pair : [];
        if (namespace === store && typeof id === "string") {
          if (ids.has(id)) rememberPersistedKey(String(cursor.key));
          else {
            persistedKeys.delete(String(cursor.key));
            (req.source as IDBObjectStore).delete(cursor.key);
          }
        }
        cursor.continue();
      };
    })
    .catch(() => {});
}

export async function restoreViewport(
  host: HTMLElement,
  manager: Pick<ScrollManager, "scrollToBottom" | "restoreDetached">,
  session: Pick<PublicSession, "loadOlder" | "historyStart" | "hasOlder">,
  view: ViewportPreview,
  active: () => boolean,
) {
  // Materialize the same history before matching row geometry. This also joins
  // an in-flight background fill without queuing another read.
  while (
    active() &&
    session.hasOlder &&
    session.loadOlder &&
    (session.historyStart ?? 1) > view.historyStart
  ) {
    const start = session.historyStart;
    try {
      await session.loadOlder();
      await tick();
    } catch {
      break;
    }
    if (start === session.historyStart) break;
  }
  if (!active()) return;
  if (view.bottom) {
    manager.scrollToBottom("instant");
    return;
  }
  const fromBottom = view.scrollHeight - view.height - view.scrollTop;
  manager.restoreDetached(host.scrollHeight - host.clientHeight - fromBottom);
  await tick();
  if (!active()) return;
  const first = view.rows[0];
  const target = first && host.querySelector<HTMLElement>(`[data-vkey="${CSS.escape(first.key)}"]`);
  if (target)
    manager.restoreDetached(
      host.scrollTop +
        target.getBoundingClientRect().top -
        host.getBoundingClientRect().top -
        first.top,
    );
}

// A sidebar click can present the destination before switching the pane shell.
// For split layouts the destination pane owns placement after selection.
export async function presentSidebarViewport(
  previous: string,
  identity: ViewIdentity,
  stillValid: () => boolean,
) {
  const key = keyOf(identity.store, identity.conversation);
  if (!memory.has(key) && !persistedKeys.has(key)) return;
  const hosts = Array.from(
    document.querySelectorAll<HTMLElement>("[data-chat-transcript-scroller]"),
  ).filter((el) => {
    const b = el.getBoundingClientRect();
    return (
      b.width &&
      b.height &&
      el.contains(document.elementFromPoint(b.left + b.width / 2, b.top + b.height / 2))
    );
  });
  const host = hosts[0];
  if (
    hosts.length !== 1 ||
    !host?.querySelector(`[data-view-id="${CSS.escape(previous)}"]`) ||
    host.inert
  )
    return;
  const candidate = readViewport(identity);
  // A blocked database must never hold up navigation.
  const view =
    candidate instanceof Promise
      ? await Promise.race([
          candidate,
          new Promise<undefined>((resolve) => setTimeout(resolve, 32)),
        ])
      : candidate;
  if (
    !view ||
    view.anchorOnly ||
    !stillValid() ||
    !host.isConnected ||
    host.inert ||
    !host.querySelector(`[data-view-id="${CSS.escape(previous)}"]`) ||
    Math.abs(host.clientWidth - view.width) > 1
  )
    return;
  const layer = document.createElement("div");
  layer.dataset.viewportPreview = "";
  layer.inert = true;
  layer.setAttribute("aria-hidden", "true");
  layer.className =
    "bg-psx-editor-background pointer-events-none absolute inset-x-0 top-0 z-10 overflow-hidden";
  layer.style.height = host.clientHeight + "px";
  paintViewport(layer, view);
  host.before(layer);
  host.inert = true;
  try {
    // Keep the normal selection work off the presentation opportunity. Hidden
    // windows can suspend animation frames, hence the timer fallback.
    await new Promise<void>((resolve) => {
      const timer = setTimeout(resolve, 100);
      const done = () => {
        clearTimeout(timer);
        resolve();
      };
      requestAnimationFrame(() => {
        if (stillValid()) requestAnimationFrame(done);
        else done();
      });
    });
  } finally {
    layer.remove();
    host.inert = false;
  }
}
