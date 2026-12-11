// @vitest-environment jsdom
import { Channel, invoke } from "@tauri-apps/api/core";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { installRemotePane, takeRemoteWorkspaceTarget } from "./remotePane";
import {
  openRemoteAgentSettings,
  openRemoteWorkspace,
  signInRemoteAgent,
} from "./workspacePromptSurface";

vi.mock("@tauri-apps/api/core", () => ({ invoke: vi.fn(), Channel: class {} }));

const target = { workspacePath: "/repo", conversationId: "chat" };
let dispose: () => void;
let pane: HTMLElement;

beforeEach(() => {
  vi.mocked(invoke).mockReset().mockResolvedValue(undefined);
  vi.stubGlobal(
    "ResizeObserver",
    class {
      observe() {}
      disconnect() {}
    },
  );
  pane = document.createElement("div");
  pane.dataset.remoteConversationPane = "";
  document.body.append(pane);
  dispose = installRemotePane();
});

afterEach(() => {
  dispose();
  pane.remove();
  vi.unstubAllGlobals();
});

async function opened() {
  await vi.waitFor(() =>
    expect(invoke).toHaveBeenCalledWith("open_remote_pane", expect.anything()),
  );
  return vi.mocked(invoke).mock.calls.find(([command]) => command === "open_remote_pane")![1] as {
    acknowledgement: Channel<string | null>;
    signInHeight?: Channel<[number, boolean]>;
    paneId: string;
  };
}

it("waits for the child to accept the target after the webview has been created", async () => {
  const accepted = vi.fn();
  const result = openRemoteWorkspace("host", target).then(accepted);
  const { acknowledgement } = await opened();
  expect(accepted).not.toHaveBeenCalled();
  acknowledgement.onmessage(null);
  await result;
  expect(accepted).toHaveBeenCalledOnce();
});

it("keeps the inline sign-in pane bound to the selected agent until sign-in is verified", async () => {
  pane.removeAttribute("data-remote-conversation-pane");
  pane.dataset.remoteSignInPane = "";
  const onHeight = vi.fn();
  const result = signInRemoteAgent("build-host", "codex-acp", pane, onHeight);
  const { acknowledgement, signInHeight } = await opened();
  expect(signInHeight).toBeDefined();
  for (const height of [66, 282, 66]) {
    signInHeight!.onmessage([height, height === 282]);
    expect(onHeight).toHaveBeenLastCalledWith(height, height === 282);
  }
  expect(invoke).toHaveBeenCalledWith(
    "open_remote_pane",
    expect.objectContaining({
      id: "build-host",
      target: { agentSettings: true, signInAgent: "codex-acp" },
    }),
  );
  acknowledgement.onmessage(null);
  await result;
});
it("opens Agents settings on the selected host without a workspace target", async () => {
  vi.spyOn(pane, "getBoundingClientRect").mockReturnValue(new DOMRect(80, 40, 400, 300));
  const result = openRemoteAgentSettings("build-host");
  const { acknowledgement } = await opened();
  expect(invoke).toHaveBeenCalledWith(
    "open_remote_pane",
    expect.objectContaining({
      id: "build-host",
      target: { agentSettings: true },
      bounds: { x: 80, y: -301, width: 400, height: 300 },
    }),
  );
  acknowledgement.onmessage(null);
  await result;
  expect(invoke).toHaveBeenCalledWith(
    "set_remote_pane_bounds",
    expect.objectContaining({ bounds: { x: 80, y: 40, width: 400, height: 300 } }),
  );
});

it("closes the child and returns the destination error to the source composer", async () => {
  const result = openRemoteWorkspace("host", target);
  const { acknowledgement, paneId } = await opened();
  acknowledgement.onmessage("Workspace removed");
  await expect(result).rejects.toThrow("Workspace removed");
  expect(invoke).toHaveBeenCalledWith("close_remote_pane", { id: "host", paneId });
});

it("retires the native child when navigating back during delivery", async () => {
  const result = openRemoteWorkspace("host", target);
  const { paneId } = await opened();
  pane.remove();
  await expect(result).rejects.toThrow("pane closed");
  expect(invoke).toHaveBeenCalledWith("close_remote_pane", { id: "host", paneId });
});

it("binds the acknowledgement to the invoking child without a caller-provided destination", async () => {
  vi.mocked(invoke).mockResolvedValueOnce(target);
  const delivered = await takeRemoteWorkspaceTarget();
  expect(delivered).toMatchObject(target);
  await delivered!.acknowledge("Send failed");
  expect(invoke).toHaveBeenCalledWith("ack_remote_workspace_target", { error: "Send failed" });
});

it("finishes replacing the previous native pane before opening the next host", async () => {
  let finishCreation!: () => void;
  vi.mocked(invoke).mockImplementationOnce(
    () => new Promise<void>((resolve) => (finishCreation = resolve)),
  );
  const first = openRemoteWorkspace("one", target);
  const { paneId } = await opened();
  const second = openRemoteWorkspace("two", target);
  await expect(first).rejects.toThrow("pane closed");
  expect(invoke).toHaveBeenCalledTimes(1);
  finishCreation();
  await vi.waitFor(() => expect(invoke).toHaveBeenCalledTimes(3));
  const calls = vi.mocked(invoke).mock.calls;
  expect(calls[1]).toEqual(["close_remote_pane", { id: "one", paneId }]);
  expect(calls[2]).toEqual(["open_remote_pane", expect.objectContaining({ id: "two" })]);
  (calls[2][1] as { acknowledgement: Channel<string | null> }).acknowledgement.onmessage(null);
  await second;
});
