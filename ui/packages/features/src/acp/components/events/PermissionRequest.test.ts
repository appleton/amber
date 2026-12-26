import { fireEvent, render, screen, waitFor } from "@testing-library/svelte";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { ACPPendingPermissionRequest } from "../../features/Session.svelte";
import { appState } from "../../hostAdapter";
import { initializeStatefulModule } from "../../hostRpc";
import { ACP_PERMISSION_SUGGESTED_RULES_META_KEY } from "../../permissionMeta";
import Harness from "./PermissionRequest.test.svelte";

function makeRequest(): ACPPendingPermissionRequest {
  return {
    id: "perm-1",
    agentServer: "poolside",
    sessionId: "session-test",
    toolCall: { toolCallId: "tc-1", title: "Run command", kind: "execute" },
    options: [
      {
        optionId: "allow-always",
        kind: "allow_always",
        name: "Always Allow",
        _meta: { [ACP_PERMISSION_SUGGESTED_RULES_META_KEY]: ["git commit --amend *"] },
      },
      { optionId: "reject-once", kind: "reject_once", name: "Deny" },
    ],
  } as unknown as ACPPendingPermissionRequest;
}

function setEnvironment(assistantHost: string, operatingSystem?: string): void {
  appState.update((state) => ({
    ...state,
    environment: { ...state.environment, assistantHost, operatingSystem },
  }));
}

describe("PermissionRequest always-allow alternatives", () => {
  afterEach(() => {
    setEnvironment("", undefined);
    appState.update((state) => ({ ...state, homeDirectory: undefined }));
  });

  it("shortens Claude file arguments without rewriting edit contents", () => {
    appState.update((state) => ({ ...state, homeDirectory: "/Users/test" }));
    const request = makeRequest();
    request.agentServer = "claude-acp";
    request.toolCall = {
      toolCallId: "edit",
      title: "Edit /Users/test/qa draft",
      kind: "edit",
      status: "pending",
      rawInput: { file_path: "/Users/test/qa draft", new_string: "/Users/test/literal" },
    };
    render(Harness, { props: { request, selectPermissionOption: vi.fn() } });
    expect(screen.getByText("Edit ~/qa draft")).toBeInTheDocument();
    expect(screen.getByText(/file_path:/).textContent).toBe(
      'file_path: ~/qa draft\nnew_string: "/Users/test/literal"',
    );
  });

  it.each([
    [{ key: "a", code: "KeyA", altKey: true }, "allow-once"],
    [{ key: "Escape", code: "Escape" }, "reject-once"],
  ] as const)("only lets the focused request consume %s", async (event, option) => {
    const inactive = vi.fn();
    const active = vi.fn();
    const request = makeRequest();
    request.options.push({ optionId: "allow-once", kind: "allow_once", name: "Allow" });
    render(Harness, {
      props: { request, selectPermissionOption: inactive, shortcutsActive: false },
    });
    render(Harness, { props: { request, selectPermissionOption: active } });
    await fireEvent.keyDown(window, event);
    expect(active).toHaveBeenCalledExactlyOnceWith("perm-1", option);
    expect(inactive).not.toHaveBeenCalled();
  });

  it("leaves Escape with the sidebar rename input", async () => {
    const selectPermissionOption = vi.fn();
    render(Harness, { props: { request: makeRequest(), selectPermissionOption } });
    const input = document.body.appendChild(document.createElement("input"));
    try {
      expect(await fireEvent.keyDown(input, { key: "Escape", code: "Escape" })).toBe(true);
      expect(selectPermissionOption).not.toHaveBeenCalled();
    } finally {
      input.remove();
    }
  });
  it("includes access details even without a matching shell event", () => {
    const request = makeRequest();
    appState.update((state) => ({ ...state, homeDirectory: "/Users/test" }));
    request.agentServer = "custom-codex";
    request.toolCall.rawInput = {
      itemId: "tc-1",
      threadId: "native",
      turnId: "turn",
      command: "pwd",
      cwd: "/Users/test/work",
      reason: "Read the current directory",
      additionalPermissions: {
        fileSystem: { read: ["/tmp/shared"] },
        other: { scope: "new permission" },
      },
      networkApprovalContext: { host: "api.example.org", protocol: "https" },
    };
    render(Harness, { props: { request, selectPermissionOption: vi.fn() } });
    const panel = screen.getByTestId("acp-permission-command");
    for (const detail of [
      "pwd",
      "~/work",
      "Read the current directory",
      "/tmp/shared",
      "new permission",
      "api.example.org",
      "https",
    ])
      expect(panel).toHaveTextContent(detail);
    expect(screen.getByText("~/work").textContent).toBe("~/work");
    expect(screen.getByText("/tmp/shared")).toHaveClass("font-mono");
  });

  it("shows the full Codex grant instead of treating its title as a command", () => {
    const request = makeRequest();
    appState.update((state) => ({ ...state, homeDirectory: "/Users/test/" }));
    request.agentServer = "codex-acp";
    request.toolCall = {
      toolCallId: "item",
      kind: "other",
      status: "pending",
      title: "Grant requested permissions",
      rawInput: {
        reason: "Download dependencies",
        threadId: "native",
        turnId: "turn",
        itemId: "item",
        permissions: {
          network: { enabled: true },
          fileSystem: {
            read: ["/Users/test/qa read", "/Users/test-other/qa-read"],
            entries: [{ access: "write", path: { type: "path", path: "/Users/test/theme" } }],
            write: ["/tmp/qa-work"],
            future: { path: "/tmp/extra" },
          },
          extra: { access: "future grant" },
        },
      },
    };
    request.options = [
      { optionId: "allow-once", name: "Allow for this turn", kind: "allow_once" },
      { optionId: "allow-session", name: "Allow for this session", kind: "allow_always" },
      { optionId: "reject", name: "Deny", kind: "reject_once" },
    ];
    render(Harness, { props: { request, selectPermissionOption: vi.fn() } });
    const grant = screen.getByTestId("acp-permission-grant");
    expect(grant).toHaveTextContent("Download dependencies");
    expect(grant).toHaveTextContent("Network access");
    expect(grant).toHaveTextContent("Enabled");
    expect(grant).toHaveTextContent("Read files");
    expect(screen.getByText(/qa read/).textContent).toBe("~/qa read\n/Users/test-other/qa-read");
    expect(grant).toHaveTextContent("access: write path: ~/theme");
    expect(grant).not.toHaveTextContent(/"[/~]/);
    expect(grant).toHaveTextContent("Write files");
    expect(grant).toHaveTextContent("/tmp/extra");
    expect(grant).toHaveTextContent("/tmp/qa-work");
    expect(grant).toHaveTextContent("future grant");
    expect(screen.queryByTestId("acp-permission-command")).toBeNull();
    expect(screen.getByText("Allow for this session")).toBeVisible();
  });

  it("keeps session grants, policy changes and turn cancellation distinct", async () => {
    const request = makeRequest();
    request.options = [
      { optionId: "allow-session", name: "Allow for this session", kind: "allow_always" },
      {
        optionId: "policy-1",
        name: "Always deny network access to example.org",
        kind: "reject_always",
      },
      { optionId: "reject", name: "Deny", kind: "reject_once" },
      { optionId: "cancel-turn", name: "Cancel turn", kind: "reject_once" },
    ];
    const selectPermissionOption = vi.fn();
    render(Harness, { props: { request, selectPermissionOption } });
    expect(screen.getByText("Allow for this session")).toBeInTheDocument();
    expect(screen.getByText("Always deny network access to example.org")).toBeInTheDocument();
    await fireEvent.click(screen.getByText("Cancel turn"));
    expect(selectPermissionOption.mock.calls[0]?.slice(0, 2)).toEqual(["perm-1", "cancel-turn"]);
  });

  describe("DOM fallback", () => {
    it("lists the broader glob variants and reports the selected override", async () => {
      const selectPermissionOption = vi.fn();
      render(Harness, { props: { request: makeRequest(), selectPermissionOption } });

      await fireEvent.click(screen.getByTestId("always-allow-alternatives-trigger"));

      expect(screen.getByRole("button", { name: "git commit *" })).toBeInTheDocument();
      expect(screen.getByRole("button", { name: "git *" })).toBeInTheDocument();

      await fireEvent.click(screen.getByRole("button", { name: "git commit *" }));

      expect(selectPermissionOption).toHaveBeenCalledExactlyOnceWith("perm-1", "allow-always", [
        "git commit *",
      ]);
    });
  });

  describe("native menu host", () => {
    it("presents the native menu and reports the selected override", async () => {
      setEnvironment("desktop", "darwin");
      const sender = vi.fn().mockResolvedValue("git *");
      initializeStatefulModule(sender);
      const selectPermissionOption = vi.fn();

      render(Harness, { props: { request: makeRequest(), selectPermissionOption } });

      await fireEvent.click(screen.getByTestId("always-allow-alternatives-trigger"));
      await waitFor(() =>
        expect(selectPermissionOption).toHaveBeenCalledExactlyOnceWith("perm-1", "allow-always", [
          "git *",
        ]),
      );

      // No DOM popover renders; the OS owns the surface.
      expect(screen.queryByText("git commit *")).toBeNull();

      expect(sender).toHaveBeenCalledTimes(1);
      const [method, args] = sender.mock.calls[0];
      expect(method).toBe("showDesktopContextMenu");
      expect(args[0]).toMatchObject({
        align: "end",
        items: [
          { kind: "action", id: "git commit *", label: "git commit *" },
          { kind: "action", id: "git *", label: "git *" },
        ],
      });
    });

    it("does not report a selection when the native menu is dismissed", async () => {
      setEnvironment("desktop", "darwin");
      const sender = vi.fn().mockResolvedValue(null);
      initializeStatefulModule(sender);
      const selectPermissionOption = vi.fn();

      render(Harness, { props: { request: makeRequest(), selectPermissionOption } });

      await fireEvent.click(screen.getByTestId("always-allow-alternatives-trigger"));
      await waitFor(() => expect(sender).toHaveBeenCalledTimes(1));
      await Promise.resolve();
      await Promise.resolve();

      expect(selectPermissionOption).not.toHaveBeenCalled();
    });
  });
});
