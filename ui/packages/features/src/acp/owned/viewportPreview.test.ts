import { readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it, vi } from "vitest";
import {
  captureViewport,
  forgetViewport,
  paintViewport,
  presentSidebarViewport,
  pruneViewports,
  readViewport,
  restoreViewport,
  saveViewport,
  type ViewportPreview,
} from "./viewportPreview";

function view(conversation: string, store = "local"): ViewportPreview {
  return {
    store,
    conversation,
    binding: "leg-one",
    seq: 8,
    at: "first",
    scrollTop: 32,
    scrollHeight: 300,
    historyStart: 1,
    height: 100,
    width: 200,
    bottom: false,
    rows: [
      {
        key: "group-0",
        top: -12,
        left: 0,
        width: 200,
        height: 100,
        html: '<div class="virtual-list__row">hello<button onclick="alert(1)">copy</button></div>',
      },
    ],
  };
}
describe("retained viewport", () => {
  it("requires an identical namespace, binding, and applied head", async () => {
    const local = view("same");
    const remote = { ...local, store: "remote", seq: 10 };
    saveViewport(local);
    saveViewport(remote);
    expect(await readViewport({ ...local, seq: 7 })).toBeUndefined();
    expect(await readViewport({ ...local, at: "reimport" })).toBeUndefined();
    expect(await readViewport({ ...local, binding: "replacement" })).toBeUndefined();
    expect(await readViewport(remote)).toEqual(remote);
    forgetViewport(local.store, local.conversation);
    expect(await readViewport(local)).toBeUndefined();
    expect(await readViewport(remote)).toEqual(remote);
  });
  it("bounds individual entries and retains the 50 most recently used views", async () => {
    for (let i = 0; i < 50; i++) saveViewport(view(String(i)));
    expect(await readViewport(view("0"))).toBeDefined();
    saveViewport(view("50"));
    expect(await readViewport(view("1"))).toBeUndefined();
    expect(await readViewport(view("0"))).toBeDefined();
    const big = view("big");
    big.rows[0]!.html = "界".repeat(23000);
    saveViewport(big);
    expect(await readViewport(big)).toMatchObject({
      anchorOnly: true,
      rows: [{ key: "group-0", html: "" }],
    });
  });
  it("prunes replaced stores when the current store publishes its catalog", async () => {
    const old = view("chat", "replaced");
    const current = view("chat", "current");
    saveViewport(old);
    saveViewport(current);
    pruneViewports(current.store, new Set(["chat"]));
    expect(await readViewport(old)).toBeUndefined();
    expect(await readViewport(current)).toEqual(current);
  });
  it.skipIf(typeof indexedDB === "undefined")(
    "does not rewrite stored HTML on a memory hit",
    async () => {
      const saved = view("memory-read");
      saveViewport(saved);
      const request = indexedDB.open("camber-transcript-viewports-v1");
      const db = await new Promise<IDBDatabase>((resolve, reject) => {
        request.onsuccess = () => resolve(request.result);
        request.onerror = () => reject(request.error);
      });
      const readEntry = async () => {
        const req = db
          .transaction("views")
          .objectStore("views")
          .get(JSON.stringify([saved.store, saved.conversation]));
        return new Promise<{ used: number }>((resolve, reject) => {
          req.onsuccess = () => resolve(req.result);
          req.onerror = () => reject(req.error);
        });
      };
      try {
        const before = await readEntry();
        expect(before.used).toBeGreaterThan(0);
        expect(await readViewport(saved)).toBe(saved);
        expect((await readEntry()).used).toEqual(before.used);
      } finally {
        db.close();
      }
    },
  );
  it("omits non-displayed text and preserves closed details", () => {
    const saved = view("visibility");
    saved.rows[0]!.html =
      '<div>shown<span hidden>copy</span><style>.foo{}</style><script>source</script><span style="display:none">duplicate</span><details><summary>title</summary>closed</details></div>';
    const layer = document.createElement("div");
    paintViewport(layer, saved);
    expect(layer.textContent).toBe("showntitleclosed");
    expect(layer.querySelector("details")?.open).toBe(false);
  });
  it("does not drain deep history for a retained bottom or detached reader", async () => {
    const saved = view("deep");
    const manager = { scrollToBottom: vi.fn(), restoreDetached: vi.fn() };
    const session = {
      hasOlder: true,
      historyStart: 3000,
      loadOlder: vi.fn(async () => {
        session.historyStart--;
      }),
    };
    await restoreViewport(
      document.createElement("div"),
      manager,
      session,
      { ...saved, bottom: true },
      () => true,
    );
    expect(session.loadOlder).not.toHaveBeenCalled();
    expect(manager.scrollToBottom).toHaveBeenCalledTimes(1);
    const host = document.createElement("div");
    Object.defineProperties(host, { clientHeight: { value: 100 }, scrollHeight: { value: 500 } });
    const scrollToKey = vi.fn(async () => false);
    await restoreViewport(host, manager, session, saved, () => true, scrollToKey);
    expect(session.loadOlder).toHaveBeenCalledTimes(3);
    expect(scrollToKey).toHaveBeenCalledTimes(4);
    expect(manager.scrollToBottom).toHaveBeenCalledTimes(1);
    expect(manager.restoreDetached).toHaveBeenLastCalledWith(232);
  });
  it.each([0, 1, 3])(
    "restores the saved visible row as soon as it is loaded (%i prepends)",
    async (pages) => {
      const host = document.createElement("div");
      const row = document.createElement("div");
      row.className = "virtual-list__row";
      row.dataset.vkey = "group-0";
      host.append(row);
      const manager = { scrollToBottom: vi.fn(), restoreDetached: vi.fn() };
      const session = {
        hasOlder: true,
        historyStart: 3000,
        loadOlder: vi.fn(async () => {
          session.historyStart--;
        }),
      };
      const scrollToKey = vi.fn(async () => session.historyStart === 3000 - pages);
      await restoreViewport(host, manager, session, view("deep"), () => true, scrollToKey);
      expect(session.loadOlder).toHaveBeenCalledTimes(pages);
      expect(scrollToKey).toHaveBeenLastCalledWith("group-0", -12);
      expect(manager.scrollToBottom).not.toHaveBeenCalled();
      expect(manager.restoreDetached).toHaveBeenCalledWith(12);
    },
  );
  it("captures a nested list inside its transcript row exactly once on handoff", async () => {
    const host = document.createElement("div");
    host.innerHTML =
      '<div class="virtual-list__row" data-vkey="tail"><div class="virtual-list__row">tool</div></div>';
    host.getBoundingClientRect = () => new DOMRect(0, 0, 200, 100);
    for (const row of host.querySelectorAll(".virtual-list__row"))
      row.getBoundingClientRect = () => new DOMRect(0, 20, 200, 80);
    const identity = view("nested");
    captureViewport(host, identity, true, 1);
    const saved = await readViewport(identity);
    expect(saved?.rows.map((row) => row.key)).toEqual(["tail"]);
    const layer = document.createElement("div");
    paintViewport(layer, saved!);
    expect(layer.children).toHaveLength(1);
    expect(layer.textContent).toBe("tool");
  });
  it("retains the anchor without creating a partial replica of an image row", async () => {
    const host = document.createElement("div");
    const row = document.createElement("div");
    row.className = "virtual-list__row";
    row.dataset.vkey = "photo";
    row.append(document.createElement("img"));
    host.append(row);
    host.getBoundingClientRect = row.getBoundingClientRect = () => new DOMRect(0, 0, 200, 100);
    const identity = view("photo");
    captureViewport(host, identity, false, 1);
    const snapshot = await readViewport(identity);
    expect(snapshot?.anchorOnly).toBe(true);
    expect(snapshot?.rows[0]).toMatchObject({ key: "photo", height: 100, html: "" });
  });

  it("replaces every previous row when a retained layer is repainted", () => {
    const layer = document.createElement("div");
    paintViewport(layer, view("first"));
    const next = view("next");
    next.rows[0]!.html = "<div>Next transcript</div>";
    paintViewport(layer, next);
    expect(layer.children).toHaveLength(1);
    expect(layer.textContent).toBe("Next transcript");
  });

  it("restores display nodes without handlers or fetching embedded resources", () => {
    const layer = document.createElement("div");
    layer.inert = true;
    const snapshot = view("safe");
    snapshot.rows[0]!.html += '<img src="https://example.invalid/">';
    paintViewport(layer, snapshot);
    expect(layer.textContent).toBe("hellocopy");
    expect(layer.querySelector("[onclick],img")).toBeNull();
  });
});

it("presents a validated sidebar selection before navigation and removes it on supersession", async () => {
  const pane = document.createElement("section");
  const host = document.createElement("div");
  host.dataset.chatTranscriptScroller = "";
  const outgoing = document.createElement("div");
  outgoing.dataset.viewId = "previous";
  host.append(outgoing);
  const composer = document.createElement("input");
  pane.append(host, composer);
  const style = document.createElement("style");
  // The unit runner stubs stylesheet imports. Install the production rules in jsdom.
  style.textContent = readFileSync(join(__dirname, "viewportPreview.css"), "utf8");
  document.head.append(style);
  document.body.append(pane);
  composer.focus();
  const hitTest = Object.getOwnPropertyDescriptor(document, "elementFromPoint");
  Object.defineProperty(document, "elementFromPoint", {
    configurable: true,
    value: () => outgoing,
  });
  vi.spyOn(host, "getBoundingClientRect").mockReturnValue(new DOMRect(0, 0, 200, 100));
  Object.defineProperty(host, "clientWidth", { value: 200 });
  const saved = view("destination");
  saveViewport(saved);
  try {
    await presentSidebarViewport("previous", { ...saved, seq: 9 }, () => true);
    expect(pane.querySelector("[data-viewport-preview]")).toBeNull();
    let current = true;
    const presentation = presentSidebarViewport("previous", saved, () => current);
    const layer = pane.querySelector<HTMLElement>("[data-viewport-preview]");
    expect(host).not.toBeVisible();
    expect(layer?.inert).toBe(true);
    expect(layer?.textContent).toBe("hellocopy");
    expect(host.inert).toBe(true);
    expect(document.activeElement).toBe(composer);
    current = false;
    const replacement = document.createElement("div");
    replacement.dataset.viewportPreview = "";
    host.before(replacement);
    await presentation;
    expect(host.inert).toBe(true);
    replacement.remove();
    host.inert = false;
    expect(layer?.isConnected).toBe(false);
    expect(host).toBeVisible();
    expect(document.activeElement).toBe(composer);
  } finally {
    if (hitTest) Object.defineProperty(document, "elementFromPoint", hitTest);
    else Reflect.deleteProperty(document, "elementFromPoint");
    pane.remove();
    style.remove();
  }
});

it("hands off after the saved history is available and cancels if the reader switches away", async () => {
  const host = document.createElement("div");
  const input = document.createElement("input");
  document.body.append(input);
  input.focus();
  const anchor = document.createElement("div");
  anchor.dataset.vkey = "group-0";
  host.append(anchor);
  const saved = view("one");
  let restored: number[] = [];
  const manager = {
    restoreDetached: (top: number) => {
      host.scrollTop = top;
      restored.push(top);
    },
    scrollToBottom: () => {
      throw Error("detached reader");
    },
  };
  let release!: () => void;
  const session = {
    historyStart: 100,
    hasOlder: true,
    loadOlder: () =>
      new Promise<void>((done) => {
        release = () => {
          session.historyStart = 1;
          done();
        };
      }),
  };
  Object.defineProperties(host, { clientHeight: { value: 100 }, scrollHeight: { value: 300 } });
  const swap = restoreViewport(host, manager, session, saved, () => true);
  expect(restored).toEqual([]);
  release();
  await swap;
  expect(restored).toEqual([32, 44]);
  expect(document.activeElement).toBe(input);
  restored = [];
  session.historyStart = 100;
  let active = true;
  const cancelled = restoreViewport(host, manager, session, saved, () => active);
  active = false;
  release();
  await cancelled;
  expect(restored).toEqual([]);
  input.remove();
});
