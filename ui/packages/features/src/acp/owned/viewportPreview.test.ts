import { describe, expect, it, vi } from "vitest";
import {
  forgetViewport,
  paintViewport,
  presentSidebarViewport,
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
    expect(await readViewport(big)).toBeUndefined();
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
    expect(layer?.inert).toBe(true);
    expect(layer?.textContent).toBe("hellocopy");
    expect(host.inert).toBe(true);
    expect(document.activeElement).toBe(composer);
    current = false;
    await presentation;
    expect(host.inert).toBe(false);
    expect(layer?.isConnected).toBe(false);
    expect(document.activeElement).toBe(composer);
  } finally {
    if (hitTest) Object.defineProperty(document, "elementFromPoint", hitTest);
    else Reflect.deleteProperty(document, "elementFromPoint");
    pane.remove();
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
