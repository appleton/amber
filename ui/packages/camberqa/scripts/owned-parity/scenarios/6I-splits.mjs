import assert from "node:assert/strict";
import { existsSync, readFileSync, unlinkSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { installMenuDriver, useMenu } from "./6H-native-menu.mjs";
import { prompt, scriptedChat, selectScriptedChat } from "./6I-script.mjs";

export const priorHistory = true;
export const inventory = {
  "subagent-split": ["27", "30", "31", "32", "33", "34"],
  "compaction-live": ["29"],
  "stream-complete": ["29", "30", "31", "33"],
};
const request = "Render fixture split stream";
export function prepare(ctx) {
  installMenuDriver(ctx.state);
  // A settled tool turn folds on all builds. Keep the reader's anchor in
  // earlier history so the same scroll offset still exists after that fold.
  const historyPath = join(ctx.historyDir, "session-99.json");
  const history = JSON.parse(readFileSync(historyPath));
  history.updates.at(-1).content.text +=
    "\n\n" + Array.from({ length: 45 }, (_, i) => "History paragraph " + (i + 1)).join("\n\n");
  writeFileSync(historyPath, JSON.stringify(history));
  const script = JSON.parse(
    readFileSync(new URL("../cases/29-33-rendering.json", import.meta.url)),
  );
  const actions = script.expectedACP.at(-1).actions;
  const nested = actions.find((action) => action.update?.messageId === "nested").update;
  nested.content.text +=
    "\n\n" + Array.from({ length: 50 }, (_, i) => "Child paragraph " + (i + 1)).join("\n\n");
  // Standard ACP uses in_progress. The Pool extension uses started.
  actions.find((action) => action.update?.sessionUpdate === "compaction_update").update.status =
    "in_progress";
  actions.unshift({ update: { sessionUpdate: "usage_update", used: 13, size: 100 } });
  const task = actions.find((action) => action.update?.toolCallId === "fixture-task").update;
  task._meta = { claudeCode: { subagent: true } };
  actions.unshift({
    update: {
      sessionUpdate: "agent_message_chunk",
      messageId: "long-intro",
      content: {
        type: "text",
        text: Array.from({ length: 65 }, (_, i) => "Paragraph " + (i + 1)).join("\n\n"),
      },
    },
  });
  actions.splice(
    actions.findIndex(
      (action) =>
        action.update?.toolCallId === "fixture-task" && action.update.status === "completed",
    ),
    0,
    { gate: "split-open" },
    {
      update: {
        ...nested,
        messageId: "nested-finish",
        content: { type: "text", text: "Subagent finished in the second pane." },
      },
    },
  );
  actions.splice(
    actions.findIndex((action) => action.update?.sessionUpdate === "compaction_summary_chunk") + 1,
    0,
    { gate: "split-compacting" },
  );
  return scriptedChat(
    ctx,
    "render",
    [
      prompt(request, actions),
      { method: "session/close", params: { sessionId: "session-99" } },
      { method: "session/resume", params: { sessionId: "session-99" } },
    ],
    { close: {}, resume: {} },
  );
}

export async function run(ctx, afterRender = async () => {}) {
  const { qa, checkpoint, waitUntil, gateDir, record, state } = ctx;
  const gates = ["split-open", "split-compacting"];
  for (const gate of gates) writeFileSync(join(gateDir, gate + ".hold"), "", { flag: "wx" });
  const scroll = async () =>
    Number(await qa("js", "document.querySelector('[data-chat-transcript-scroller]').scrollTop"));
  const childScroller = `[...document.querySelectorAll("header h1")].find(el=>el.textContent.trim()==="Inspect fixture" && el.checkVisibility()).closest("header").nextElementSibling`;
  try {
    await selectScriptedChat(qa);
    await qa("assertMessage", "Prior fixture answer.");
    await qa("sendMessage", request);
    await qa("wait", '[aria-label^="Open subagent transcript:"]', "30000");
    await qa("click", '[aria-label="Expand tool call"]');
    await qa("click", '[aria-label^="Open subagent transcript:"]');
    await qa("wait", '[role="tab"][title="Inspect fixture"]');
    await checkpoint("subagent-tab");
    await useMenu(ctx, "split-and-move", "Right", () =>
      qa(
        "js",
        `(() => {
      const tab=document.querySelector('[role="tab"][title="Inspect fixture"]');
      const r=tab.getBoundingClientRect();
      tab.dispatchEvent(new MouseEvent("contextmenu",{bubbles:true,cancelable:true,clientX:r.x+8,clientY:r.y+8}));
      return true;
    })()`,
      ),
    );
    await waitUntil(
      async () =>
        (await qa(
          "js",
          `(() => {
      const tabs=[...document.querySelectorAll('[role="tab"][aria-selected="true"]')];
      const chat=tabs.find(el=>el.title.includes("Chatting with"));
      const sub=tabs.find(el=>el.title==="Inspect fixture");
      return !!chat && !!sub && chat.closest("[data-pane-id]")!==sub.closest("[data-pane-id]");
    })()`,
        )) === "true",
      "two visible chat and subagent panes",
    );
    await qa(
      "js",
      `(() => {
        const pane = document.querySelector('[data-chat-transcript-scroller]');
        pane.dispatchEvent(new WheelEvent("wheel", {bubbles:true, deltaY:-600}));
        pane.scrollTo({top:130,behavior:"instant"});
        pane.dispatchEvent(new Event("scroll"));
        ${childScroller}.scrollTo({top:210,behavior:"instant"});
        return true;
      })()`,
    );
    await qa("wait", '[aria-label="Jump to bottom"]', "15000");
    const before = await scroll();
    const childBefore = Number(await qa("js", childScroller + ".scrollTop"));
    assert(before > 0);
    assert(childBefore > 0, "the subagent split has its own scroll position");
    await checkpoint("subagent-split");
    unlinkSync(join(gateDir, "split-open.hold"));
    await waitUntil(
      () => existsSync(join(gateDir, "split-compacting.reached")),
      "compaction started",
    );
    // Snapshot while the provider is still blocked, including on a build
    // where the live banner is absent. Finish independent checks before failing.
    const compacting = async () =>
      JSON.parse(
        await qa(
          "js",
          `({
      visible:[...document.querySelectorAll("span")].some(el=>el.textContent.trim()==="Compacting conversation…" && el.checkVisibility()),
      transcript:[...document.querySelectorAll("button")].map(el=>el.textContent.trim()).filter(text=>/compact/i.test(text))
    })`,
        ),
      );
    let live;
    for (let i = 0; i < 20; i++) {
      live = await compacting();
      if (live.visible) break;
      await new Promise((resolve) => setTimeout(resolve, 150));
    }
    record("compaction-controls", live);
    await checkpoint("compaction-live");
    unlinkSync(join(gateDir, "split-compacting.hold"));
    await qa("assertMessage", "Fixture streamed answer.");
    const after = await scroll();
    const childAfter = Number(await qa("js", childScroller + ".scrollTop"));
    assert.equal(
      await qa(
        "js",
        childScroller + '.textContent.includes("Subagent finished in the second pane.")',
      ),
      "true",
    );
    record("split-scroll", { before, after, childBefore, childAfter });
    await checkpoint("stream-complete");
    const summary = "[data-session-compaction] button[data-disclosure]";
    await qa("wait", summary);
    await qa(
      "js",
      `document.querySelector('${summary}').scrollIntoView({block:"center",behavior:"instant"}); true`,
    );
    await qa("click", summary);
    await qa("assertMessage", "Fixture compacted summary.");
    await checkpoint("compaction-summary");
    const audit = readFileSync(join(state, "render.jsonl.scenario"), "utf8")
      .trim()
      .split("\n")
      .map(JSON.parse);
    assert.deepEqual(
      audit.map((row) => row.method),
      ["initialize", "session/load", "session/prompt"],
    );
    record("render-agent", audit);
    await afterRender(ctx);
    assert.equal(live.visible, true, "visible standard compaction banner");
    assert.equal(after, before, "detached parent scroll position through streaming");
    assert.equal(childAfter, childBefore, "child scroll position through streaming");
  } finally {
    for (const gate of gates)
      if (existsSync(join(gateDir, gate + ".hold"))) unlinkSync(join(gateDir, gate + ".hold"));
  }
}
