import { randomUUID } from "node:crypto";
import { readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";

// The runner imports the scenario once per comparison. All three databases
// get the same synthetic identity, unique to this comparison.
const id = randomUUID();

// The default agent handles unrelated startup probes. Only this seeded chat
// uses the strict opt-in script, with its own request counter and history.
export function scriptedChat(
  { state, fixture, dbPath, historyDir },
  name,
  turns,
  sessionCapabilities = {},
) {
  const config = JSON.parse(readFileSync(join(state, "assistant.json")));
  const agent = "fixture-" + name;
  const file = join(state, name + ".json");
  config.agent_servers[agent] = {
    type: "custom",
    command: fixture,
    args: [
      "--history-dir",
      historyDir,
      "--counter",
      join(state, name + ".jsonl"),
      "--gate-dir",
      join(state, "gates"),
      "--scenario",
      file,
    ],
  };
  writeFileSync(join(state, "assistant.json"), JSON.stringify(config));
  writeFileSync(
    file,
    JSON.stringify({
      id: name,
      expectedACP: [
        {
          method: "initialize",
          reply: {
            protocolVersion: 1,
            agentCapabilities: { loadSession: true, sessionCapabilities },
            authMethods: [],
          },
        },
        { method: "session/load", params: { sessionId: "session-99" }, replay: true },
        ...turns,
      ],
    }),
  );
  const db = new DatabaseSync(dbPath);
  try {
    db.prepare("UPDATE conversations SET agent_server=?, id=? WHERE id='previous-chat'").run(
      agent,
      id,
    );
    return [{ id }];
  } finally {
    db.close();
  }
}

export async function selectScriptedChat(qa) {
  // A reused WKWebView slot can retain the preceding build's split and tabs.
  // Reset only the layout for this comparison's synthetic conversation.
  await qa(
    "js",
    `(() => {
    const key = "camber.desktop.layouts.v1";
    const store = JSON.parse(localStorage.getItem(key) || "null");
    if (store?.conversations && Object.hasOwn(store.conversations, ${JSON.stringify(id)})) {
      delete store.conversations[${JSON.stringify(id)}];
      localStorage.setItem(key, JSON.stringify(store));
    }
    return true;
  })()`,
  );
  await qa("selectConversation", "Prior fixture chat");
}

export function prompt(text, actions) {
  const block = { type: "text", text };
  return {
    method: "session/prompt",
    params: { sessionId: "session-99", prompt: { $prefix: [block] } },
    rememberPrompt: [block],
    actions,
    reply: { stopReason: "end_turn" },
  };
}
