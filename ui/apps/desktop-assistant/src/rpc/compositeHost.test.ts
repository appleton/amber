import { beforeEach, describe, expect, it, vi } from "vitest";
import { CompositeHost, desktopRoutes, RemoteActionUnavailable } from "./compositeHost";
import type { DesktopHost } from "./host";

const localMethods =
  `getFileIconDefinition openExternalURL showInfoMessage openSettings saveTextFile
 getDesktopSettings getDesktopAppVersion openDesktopChangelog ready reportError reportEvent setColorTheme
 setDesktopThemePreference setDesktopChatPreferences setDesktopCodePreferences setDesktopTerminalPreferences setDesktopToolActivity
 setDesktopSteerWithEnter setDesktopWindowVibrancy setDesktopAppIconTint setDesktopUpdateChannel setDesktopAutoInstallUpdates
 switchDesktopToStable setDesktopFileOpener showDesktopFileTreeContextMenu showDesktopContextMenu showDesktopQuotaPopover
 updateDesktopQuotaPopover closeDesktopQuotaPopover showDesktopSystemContextMenu showNativeConfirmDialog showNativeErrorDialog
 fileUrlPasteboardHasFiles openAcpChat setWebviewFocus writeToClipboard writeImageDataToPasteboard`.split(
    /\s+/,
  );
const unavailable =
  `handleHostRequest handleHelperRequest handleHelperNotifications setFileIconDefinitionResolver getCodeSymbols getPromptContext getContext
 revealPathInFinder getUrlContents openTerminal openAssistantConfigWithOpener fileIconDataUri writeFileUrlToPasteboard updateHelperConfig closeAcpChat`.split(
    /\s+/,
  );
const remoteCases: [string, unknown[], string][] = [
  ["jsonrpc", ["camber/git/diffRead", { id: "session" }], "camber/git/diffRead"],
  ["getConfiguration", [], "camber/acpNav/listAgentServers"],
  ["setACPAgentServers", [{}], "camber/acpNav/setAgentServers"],
  ...["getSecret", "listSecrets", "upsertSecret", "deleteSecret", "mcpOAuthCallback"].map(
    (m): [string, unknown[], string] => [m, [{}], "camber/" + m],
  ),
  ...Object.entries({
    list: "listAssistantTerminals",
    create: "createAssistantTerminal",
    write: "writeAssistantTerminal",
    clear: "clearAssistantTerminal",
    delete: "deleteAssistantTerminal",
    resize: "resizeAssistantTerminal",
    closeForPath: "closeAssistantTerminalsForWorktree",
  }).map(([rpc, m]): [string, unknown[], string] => [m, ["/repo"], "camber/remoteTerminal/" + rpc]),
  ["closeAssistantTerminalsForProject", ["/repo"], "camber/remoteTerminal/closeForPath"],
  ...Object.entries({
    listDirectoryTree: "list",
    listDirectorySubtree: "list",
    getFileContents: "read",
    getImageFileData: "read",
    checkFileExists: "exists",
    trashPath: "trash",
    writeImageToPasteboard: "read",
    selectProjectFolder: "list",
  }).map(([m, rpc]): [string, unknown[], string] => [
    m,
    ["/repo/file"],
    "camber/workspaceFiles/" + rpc,
  ]),
];
const previews = ["openFile", "openPathWithOpener", "openImageFile"];
const request = vi.fn(
  async (_name: string, _params: object): Promise<unknown> => ({
    tab: { id: "terminal" },
    entries: [],
    data: "YWJj",
    exists: true,
  }),
);
const localCall = vi.fn();
const local = new Proxy(
  {},
  {
    get:
      (_, m) =>
      (...args: unknown[]) =>
        localCall(m, ...args),
  },
) as DesktopHost;
const capability = vi.fn();
const notify = vi.fn();
const host = new CompositeHost(local, {
  request,
  capability,
  notify,
  emit: vi.fn(),
  homeDirectory: "/home/daemon",
  clipboardFiles: async () => [new File(["abc"], "client.txt")],
});
beforeEach(() => {
  vi.clearAllMocks();
});
describe("remote window routing", () => {
  it("accounts for every public desktop host method", () => {
    expect(
      [
        ...localMethods,
        ...unavailable,
        ...remoteCases.map((c) => c[0]),
        ...previews,
        "jsonrpcNotify",
        "getConversationCapability",
        "pasteFilesIntoDirectory",
      ].sort(),
    ).toEqual(Object.keys(desktopRoutes).sort());
  });
  it.each(localMethods)("%s uses the viewing Mac", async (method) => {
    await host.handleHostRequest(method, ["value"]);
    expect(localCall).toHaveBeenCalledWith(method, "value");
    expect(request).not.toHaveBeenCalled();
  });
  it.each([...unavailable, "toString", "__proto__", "unknown"])(
    "%s fails explicitly",
    async (method) => {
      await expect(host.handleHostRequest(method, [])).rejects.toBeInstanceOf(
        RemoteActionUnavailable,
      );
      expect(localCall).not.toHaveBeenCalled();
      expect(request).not.toHaveBeenCalled();
    },
  );
  it.each(remoteCases)("%s uses the bound helper", async (method, args, name) => {
    await host.handleHostRequest(method, args);
    expect(request).toHaveBeenCalledWith(name, expect.any(Object));
    if (method === "writeImageToPasteboard")
      expect(localCall).toHaveBeenCalledWith("writeImageDataToPasteboard", "YWJj");
    else if (method === "getConfiguration")
      expect(localCall).toHaveBeenCalledWith("getConfiguration");
    else if (method === "selectProjectFolder")
      expect(localCall).toHaveBeenCalledWith("showDesktopSystemContextMenu", expect.any(Object));
    else expect(localCall).not.toHaveBeenCalled();
  });
  it.each(previews)("%s opens a preview", async (method) => {
    const open = vi.fn();
    window.addEventListener("camber:desktop-open-file-tab", open, { once: true });
    await host.handleHostRequest(
      method,
      method === "openPathWithOpener" ? ["/server/file", "poolside"] : ["/server/file"],
    );
    expect(open).toHaveBeenCalledOnce();
    expect(localCall).not.toHaveBeenCalled();
  });
  it("defers an unreadable server directory until expansion like the native tree", async () => {
    request.mockResolvedValueOnce({
      entries: [{ kind: "directory", relativePath: "private/", inaccessible: true }],
      deferredDirectories: [],
    });
    await expect(
      host.handleHostRequest("listDirectorySubtree", ["/repo", "."]),
    ).resolves.toMatchObject({
      deferredDirectories: ["private/"],
    });
    request.mockRejectedValueOnce(new Error("permission denied"));
    await expect(
      host.handleHostRequest("listDirectorySubtree", ["/repo", "private/"]),
    ).rejects.toThrow("permission denied");
  });
  it("rejects native application openers for server paths", async () => {
    await expect(
      host.handleHostRequest("openPathWithOpener", ["/server/file", "default"]),
    ).rejects.toBeInstanceOf(RemoteActionUnavailable);
    expect(localCall).not.toHaveBeenCalled();
  });
  it.each(["/home/daemon", "/projects/remote"])(
    "reads nested files relative to the tree root %s even if watching fails",
    async (root) => {
      request.mockRejectedValueOnce(new Error("watch unavailable"));
      await host.handleHostRequest("listDirectoryTree", [root]);
      await host.handleHostRequest("listDirectoryTree", [root]);
      expect(request.mock.calls.filter(([method]) => method.endsWith("/watch"))).toHaveLength(1);
      await host.handleHostRequest("getFileContents", [root + "/.config/nvim/init.lua"]);
      expect(request).toHaveBeenCalledWith("camber/workspaceFiles/read", {
        root,
        path: ".config/nvim/init.lua",
      });
    },
  );
  it("opens a private login PTY by server agent name", async () => {
    await host.handleHostRequest("createAssistantTerminal", [
      "/repo",
      "configured-agent",
      undefined,
      "agentLogin",
    ]);
    expect(request).toHaveBeenCalledWith(
      "camber/remoteTerminal/createLogin",
      expect.objectContaining({ cwd: "/repo", agentServer: "configured-agent" }),
    );
  });

  it("routes helper notifications to the remote transport", async () => {
    await host.handleHostRequest("jsonrpcNotify", ["camber/example", {}]);
    expect(notify).toHaveBeenCalledWith("camber/example", {});
    await expect(
      host.handleHostRequest("jsonrpcNotify", ["workspace/didChangeConfiguration", {}]),
    ).rejects.toBeInstanceOf(RemoteActionUnavailable);
  });
  it("gets the negotiated capability from the window transport", async () => {
    await host.handleHostRequest("getConversationCapability", []);
    expect(capability).toHaveBeenCalledOnce();
  });
  it("pastes client content into a remote directory", async () => {
    await expect(host.handleHostRequest("pasteFilesIntoDirectory", ["/server"])).resolves.toEqual({
      pasted: 1,
    });
    expect(request).toHaveBeenCalledWith("camber/workspaceFiles/upload", {
      root: "/server",
      path: "client.txt",
      data: "YWJj",
    });
  });
});
