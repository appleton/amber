import { fireEvent, render, screen, waitFor, within } from "@testing-library/svelte";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import HostsView from "./HostsView.svelte";
import type {
  RemoteHost,
  RemoteHostsApi,
  RemoteHostSetupApi,
  RemoteHostSetupEvent,
} from "./remoteHosts";

const saved: RemoteHost = {
  id: "profile",
  name: "Build Mac",
  url: "https://build.test:8737",
  transport: "tailscale",
};

function fakeApi(hosts: RemoteHost[] = [saved]) {
  return {
    list: vi.fn(async () => hosts),
    forget: vi.fn(async () => {}),
    update: vi.fn(async (id: string, settings) => ({ ...saved, id, ...settings })),
    setup: fakeSetup().setup,
  } satisfies RemoteHostsApi;
}

function fakeSetup() {
  let listener: ((event: RemoteHostSetupEvent) => void) | undefined;
  const unsubscribe = vi.fn(() => (listener = undefined));
  const setup = {
    listSshHosts: vi.fn(async () => [
      {
        alias: "build-mac",
        user: "andy",
        hostname: "build.example",
        port: 22,
        identityFiles: ["~/.ssh/build_ed25519"],
      },
      {
        alias: "server-dev",
        user: "dev",
        hostname: "10.0.0.5",
        port: 2222,
        identityFiles: [],
        proxyJump: "bastion",
      },
    ]),
    start: vi.fn(async (_target: string, _name?: string) => "first"),
    runFix: vi.fn<NonNullable<RemoteHostSetupApi["runFix"]>>(),
    cancel: vi.fn(async (_id: string) => {}),
    subscribe: vi.fn((receive: (event: RemoteHostSetupEvent) => void) => {
      listener = receive;
      return unsubscribe;
    }),
  } satisfies RemoteHostSetupApi;
  return { setup, emit: (event: RemoteHostSetupEvent) => listener?.(event), unsubscribe };
}

// Each host is one card in the grid, named for editing that host.
function hostRow(name: string) {
  return screen.queryByRole("button", { name: `Edit host… ${name}` });
}

async function showSettings(name = saved.name) {
  await fireEvent.click(await screen.findByRole("button", { name: `Edit host… ${name}` }));
  return screen.getByRole("group", { name: `Settings for ${name}` });
}

describe("HostsView", () => {
  beforeEach(() => {
    // jsdom has no layout, so it lacks scrollIntoView.
    Element.prototype.scrollIntoView = vi.fn();
    vi.stubGlobal(
      "ResizeObserver",
      class {
        observe() {}
        disconnect() {}
      },
    );
  });
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("offers a connection retry after a failed authorization", async () => {
    const onRetryConnection = vi.fn();
    render(HostsView, {
      api: fakeApi(),
      catalogs: [{ host: saved, online: false, status: "accessFailed" }],
      onRetryConnection,
    });
    expect(await screen.findByRole("img", { name: "Offline" })).toBeVisible();
    await fireEvent.click(screen.getByRole("button", { name: "Retry connection" }));
    expect(onRetryConnection).toHaveBeenCalledWith(saved.id);
  });

  it("lists each host as a card, then the Add Remote Host… card", async () => {
    render(HostsView, { api: fakeApi() });
    const edit = await screen.findByRole("button", { name: `Edit host… ${saved.name}` });
    expect(edit).toHaveTextContent("Edit host…");
    const row = edit.closest("li")!;
    expect(row.textContent).toContain(saved.name);
    expect(row.textContent).toContain(saved.url);
    const add = screen.getByRole("button", { name: "Add Remote Host…" });
    expect(row.compareDocumentPosition(add) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(
      within(screen.getByRole("list", { name: "Remote hosts" })).getAllByRole("listitem"),
    ).toHaveLength(2);
    expect(screen.queryByRole("button", { name: /^Manage agents/ })).toBeNull();
    expect(screen.queryByRole("button", { name: /^Connect/ })).toBeNull();
    expect(screen.queryByRole("button", { name: /^Forget/ })).toBeNull();
  });

  it("updates enrolled host status as the background catalog changes", async () => {
    const other = { ...saved, id: "other", name: "Other Mac" };
    const { rerender } = render(HostsView, { api: fakeApi([saved, other]), catalogs: [] });
    const firstRow = (await screen.findByRole("button", { name: "Edit host… Build Mac" })).closest(
      "li",
    )!;
    const secondRow = screen.getByRole("button", { name: "Edit host… Other Mac" }).closest("li")!;
    expect(within(firstRow).getByRole("img", { name: "Checking…" })).toBeVisible();

    await rerender({
      catalogs: [
        { host: other, online: true },
        { host: saved, online: false },
      ],
    });
    expect(within(firstRow).getByRole("img", { name: "Offline" })).toBeVisible();
    expect(within(secondRow).getByRole("img", { name: "Online" })).toBeVisible();

    expect(screen.queryByText(/^(Online|Offline)$/)).toBeNull();

    await rerender({
      catalogs: [
        { host: saved, online: true },
        { host: other, online: false },
      ],
    });
    expect(within(firstRow).getByRole("img", { name: "Online" })).toBeVisible();
    expect(within(secondRow).getByRole("img", { name: "Offline" })).toBeVisible();
  });

  it("shows an empty state when no hosts are enrolled", async () => {
    render(HostsView, { api: fakeApi([]) });
    expect(await screen.findByText("No remote hosts yet.")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Add Remote Host…" })).toBeTruthy();
  });

  it("opens a host's settings in a dialog and closes it again", async () => {
    render(HostsView, { api: fakeApi() });
    expect(screen.queryByRole("dialog")).toBeNull();
    await showSettings();
    const dialog = screen.getByRole("dialog", { name: saved.name });
    expect(within(dialog).getByRole("group", { name: `Settings for ${saved.name}` })).toBeTruthy();

    await fireEvent.click(within(dialog).getByRole("button", { name: "Close" }));
    expect(screen.queryByRole("dialog")).toBeNull();

    await showSettings();
    await fireEvent.keyDown(window, { key: "Escape" });
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("autosaves icon changes immediately", async () => {
    const api = fakeApi();
    render(HostsView, { api });
    const form = within(await showSettings());
    await fireEvent.change(form.getByLabelText("Host icon"), { target: { value: "mac-studio" } });
    expect(api.update).toHaveBeenLastCalledWith(saved.id, {
      name: saved.name,
      icon: "mac-studio",
      color: "#0a84ff",
    });
    expect(screen.queryByRole("button", { name: "Save" })).toBeNull();
  });

  it("autosaves colour changes immediately", async () => {
    const api = fakeApi();
    render(HostsView, { api });
    const form = within(await showSettings());
    const blue = form.getByRole("radio", { name: "Blue" });
    expect(blue.getAttribute("aria-checked")).toBe("true");
    await fireEvent.click(form.getByRole("radio", { name: "Green" }));
    expect(api.update).toHaveBeenLastCalledWith(saved.id, {
      name: saved.name,
      icon: "globe",
      color: "#30d158",
    });
    expect(form.getByRole("radio", { name: "Green" }).getAttribute("aria-checked")).toBe("true");
    // Picking the colour that is already selected is not an edit.
    await fireEvent.click(form.getByRole("radio", { name: "Green" }));
    expect(api.update).toHaveBeenCalledTimes(1);
  });

  it("saves the projects folder for just this host on Done and discards edits on Cancel", async () => {
    const api = fakeApi();
    render(HostsView, { api });
    const form = within(await showSettings());
    const folder = form.getByLabelText("Projects folder");
    expect(folder).toHaveValue("~/projects");
    await fireEvent.input(folder, { target: { value: "/workspace" } });
    await fireEvent.click(form.getByRole("button", { name: "Done" }));
    const again = within(await showSettings());
    expect(again.getByLabelText("Projects folder")).toHaveValue("/workspace");
    await fireEvent.input(again.getByLabelText("Projects folder"), { target: { value: "~/src" } });
    await fireEvent.click(again.getByRole("button", { name: "Cancel" }));
    const restored = within(await showSettings());
    expect(restored.getByLabelText("Projects folder")).toHaveValue("/workspace");
    localStorage.removeItem("amber:projects-folder:" + saved.id);
  });

  it("saves the name once typing pauses, trimmed", async () => {
    const api = fakeApi();
    render(HostsView, { api });
    const form = within(await showSettings());
    await fireEvent.input(form.getByLabelText("Name"), { target: { value: " Stu" } });
    await fireEvent.input(form.getByLabelText("Name"), { target: { value: " Studio " } });
    expect(api.update).not.toHaveBeenCalled();
    // The panel header follows the edit straight away.
    expect(hostRow("Studio")).toBeTruthy();
    await waitFor(() => expect(api.update).toHaveBeenCalledTimes(1));
    expect(api.update).toHaveBeenCalledWith(saved.id, {
      name: "Studio",
      icon: "globe",
      color: "#0a84ff",
    });
  });

  it("never saves an empty name", async () => {
    const api = fakeApi();
    render(HostsView, { api });
    const form = within(await showSettings());
    const name = form.getByLabelText("Name");
    await fireEvent.input(name, { target: { value: "   " } });
    await fireEvent.blur(name);
    await new Promise((resolve) => setTimeout(resolve, 600));
    expect(api.update).not.toHaveBeenCalled();
    expect(form.getByText("Enter a name to save it.")).toBeTruthy();
    expect(form.getByRole("button", { name: "Done" })).toBeDisabled();
  });

  it("keeps edits with Done and only cancels changes from the current dialog", async () => {
    const api = fakeApi();
    render(HostsView, { api });
    const first = within(await showSettings());
    await fireEvent.input(first.getByLabelText("Name"), { target: { value: " Studio " } });
    await fireEvent.click(first.getByRole("button", { name: "Done" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    const studio = { name: "Studio", icon: "globe", color: "#0a84ff" };
    expect(api.update).toHaveBeenLastCalledWith(saved.id, studio);

    const second = within(await showSettings("Studio"));
    await fireEvent.input(second.getByLabelText("Name"), { target: { value: "Renamed" } });
    await fireEvent.change(second.getByLabelText("Host icon"), { target: { value: "server" } });
    await fireEvent.click(second.getByRole("radio", { name: "Green" }));
    await fireEvent.click(second.getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(api.update).toHaveBeenLastCalledWith(saved.id, studio);
    const restored = within(await showSettings("Studio"));
    expect(restored.getByLabelText("Name")).toHaveValue("Studio");
    expect(restored.getByLabelText("Host icon")).toHaveValue("globe");
    expect(restored.getByRole("radio", { name: "Blue" })).toHaveAttribute("aria-checked", "true");
  });

  it("keeps the modal open when Done cannot save the pending edit", async () => {
    const api = fakeApi();
    api.update.mockRejectedValueOnce(new Error("Could not save"));
    render(HostsView, { api });
    const form = within(await showSettings());
    await fireEvent.input(form.getByLabelText("Name"), { target: { value: "New name" } });
    await fireEvent.click(form.getByRole("button", { name: "Done" }));
    expect(await form.findByRole("alert")).toHaveTextContent("Could not save");
    await fireEvent.click(form.getByRole("button", { name: "Done" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(api.update).toHaveBeenCalledTimes(2);
  });

  it("drops a pending name save when reverting", async () => {
    const api = fakeApi();
    render(HostsView, { api });
    const form = within(await showSettings());
    await fireEvent.input(form.getByLabelText("Name"), { target: { value: "Typing" } });
    await fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    await new Promise((resolve) => setTimeout(resolve, 600));
    expect(api.update).toHaveBeenCalledTimes(1);
    expect(api.update).toHaveBeenCalledWith(saved.id, {
      name: saved.name,
      icon: "globe",
      color: "#0a84ff",
    });
  });

  it("reports a failed save in the form", async () => {
    const api = fakeApi();
    api.update.mockRejectedValueOnce(new Error("Enter a server name of up to 128 bytes"));
    render(HostsView, { api });
    const form = within(await showSettings());
    await fireEvent.change(form.getByLabelText("Host icon"), { target: { value: "server" } });
    expect((await form.findByRole("alert")).textContent).toContain("128 bytes");
  });

  it("deletes a host only after confirmation", async () => {
    const api = fakeApi();
    render(HostsView, { api });
    const form = within(await showSettings());
    await fireEvent.click(form.getByRole("button", { name: "Delete Host…" }));
    expect(api.forget).not.toHaveBeenCalled();

    const dialog = within(await screen.findByRole("dialog", { name: "Delete host?" }));
    await fireEvent.click(dialog.getByRole("button", { name: "Delete Host" }));
    await waitFor(() => expect(api.forget).toHaveBeenCalledWith(saved.id));
    await waitFor(() => expect(hostRow(saved.name)).toBeNull());
    expect(screen.queryByRole("dialog", { name: saved.name })).toBeNull();
  });

  it("keeps the host when closing its file edits is cancelled", async () => {
    const api = fakeApi();
    const confirmForget = vi.fn(async () => false);
    render(HostsView, { api, confirmForget });
    const form = within(await showSettings());
    await fireEvent.click(form.getByRole("button", { name: "Delete Host…" }));
    const dialog = within(await screen.findByRole("dialog", { name: "Delete host?" }));
    await fireEvent.click(dialog.getByRole("button", { name: "Delete Host" }));
    expect(confirmForget).toHaveBeenCalledWith(saved.id);
    expect(api.forget).not.toHaveBeenCalled();
    expect(hostRow(saved.name)).toBeTruthy();
  });

  it("keeps the host when deletion is cancelled", async () => {
    const api = fakeApi();
    render(HostsView, { api });
    const form = within(await showSettings());
    await fireEvent.click(form.getByRole("button", { name: "Delete Host…" }));
    const dialog = within(await screen.findByRole("dialog", { name: "Delete host?" }));
    await fireEvent.click(dialog.getByRole("button", { name: "Cancel" }));
    expect(api.forget).not.toHaveBeenCalled();
    expect(hostRow(saved.name)).toBeTruthy();
  });

  it("dismisses only the delete confirmation on Escape", async () => {
    render(HostsView, { api: fakeApi() });
    const form = within(await showSettings());
    await fireEvent.click(form.getByRole("button", { name: "Delete Host…" }));
    await screen.findByRole("dialog", { name: "Delete host?" });
    await fireEvent.keyDown(window, { key: "Escape" });
    await waitFor(() => expect(screen.queryByRole("dialog", { name: "Delete host?" })).toBeNull());
    expect(screen.getByRole("dialog", { name: saved.name })).toBeTruthy();
  });

  async function addHost() {
    await fireEvent.click(await screen.findByRole("button", { name: "Add Remote Host…" }));
  }

  describe("SSH setup", () => {
    async function startWizard(name = "") {
      await addHost();
      await fireEvent.input(screen.getByLabelText("SSH host"), {
        target: { value: "  user@host " },
      });
      await fireEvent.input(screen.getByLabelText("Name"), { target: { value: name } });
      await fireEvent.click(screen.getByRole("button", { name: "Set Up" }));
    }

    it("opens straight into SSH setup with Tailscale selected", async () => {
      render(HostsView, { api: fakeApi() });
      await addHost();
      expect(screen.getByLabelText("SSH host")).toBeTruthy();
      expect(screen.getByRole("radio", { name: "Tailscale (recommended)" })).toBeChecked();
      expect(screen.queryByRole("radio", { name: "Pair with a code" })).toBeNull();
      expect(screen.queryByLabelText("One-time code")).toBeNull();
    });

    it("offers no Back button once setup has started", async () => {
      const { setup, emit } = fakeSetup();
      render(HostsView, { api: { ...fakeApi(), setup } });
      await startWizard();
      emit({ setupId: "first", kind: "error", message: "boom" });
      await screen.findByRole("button", { name: "Try Again" });
      expect(screen.queryByRole("button", { name: "Back" })).toBeNull();
    });

    it("sets up an SSH tunnel when selected and labels the saved host with its SSH target", async () => {
      const { setup, emit } = fakeSetup();
      const api = fakeApi([]);
      render(HostsView, { api: { ...api, setup } });
      await addHost();
      const tunnel = within(screen.getByRole("group", { name: "Connection" })).getByRole("radio", {
        name: "SSH tunnel",
      });
      await fireEvent.click(tunnel);
      expect(tunnel).toBeChecked();
      await fireEvent.input(screen.getByLabelText("SSH host"), { target: { value: "build-mac" } });
      await fireEvent.click(screen.getByRole("button", { name: "Set Up" }));
      expect(setup.start).toHaveBeenCalledExactlyOnceWith("build-mac", undefined, "ssh");
      const host: RemoteHost = {
        ...saved,
        url: "https://127.0.0.1:18737",
        transport: "ssh",
        sshTarget: "build-mac",
      };
      api.list.mockResolvedValue([host]);
      emit({ setupId: "first", kind: "finished", host });
      await screen.findByRole("heading", { name: "Build Mac is ready" });
      await fireEvent.click(screen.getByRole("button", { name: "Done" }));
      expect(await screen.findByText("build-mac via SSH")).toBeTruthy();
    });

    it("previews the chosen icon in the dialog header and saves it once setup finishes", async () => {
      const { setup, emit } = fakeSetup();
      const api = fakeApi([]);
      render(HostsView, { api: { ...api, setup } });
      await addHost();
      const dialog = screen.getByRole("dialog", { name: "Add Remote Host" });
      const headerIcon = () => dialog.querySelector("header [data-icon]");
      expect(headerIcon()?.getAttribute("data-icon")).toBe("globe");
      await fireEvent.change(within(dialog).getByLabelText("Host icon"), {
        target: { value: "server" },
      });
      await fireEvent.click(within(dialog).getByRole("radio", { name: "Pink" }));
      expect(headerIcon()?.getAttribute("data-icon")).toBe("server");
      await fireEvent.input(screen.getByLabelText("SSH host"), { target: { value: "build-mac" } });
      await fireEvent.click(screen.getByRole("button", { name: "Set Up" }));
      emit({ setupId: "first", kind: "finished", host: saved });
      await screen.findByRole("heading", { name: "Build Mac is ready" });
      expect(api.update).toHaveBeenCalledExactlyOnceWith(saved.id, {
        name: saved.name,
        icon: "server",
        color: "#ff375f",
      });
    });

    it("leaves a host with the default icon untouched", async () => {
      const { setup, emit } = fakeSetup();
      const api = fakeApi([]);
      render(HostsView, { api: { ...api, setup } });
      await startWizard();
      emit({ setupId: "first", kind: "finished", host: saved });
      await screen.findByRole("heading", { name: "Build Mac is ready" });
      expect(api.update).not.toHaveBeenCalled();
    });

    function sshHostInput() {
      return screen.getByRole("combobox", { name: "SSH host" });
    }

    async function sshConfigOptions() {
      const list = await screen.findByRole("listbox", { name: "SSH config hosts" });
      return within(list).getAllByRole("option");
    }

    it("keeps the SSH config list closed when the dialog opens", async () => {
      const { setup } = fakeSetup();
      render(HostsView, { api: { ...fakeApi(), setup } });
      await addHost();
      await waitFor(() => expect(setup.listSshHosts).toHaveBeenCalledOnce());
      const input = sshHostInput();
      expect(input).toHaveFocus();
      expect(input).toHaveAttribute("aria-expanded", "false");
    });

    it("lists SSH config hosts with the user, host and key when the field is clicked", async () => {
      render(HostsView, { api: fakeApi() });
      await addHost();
      await fireEvent.click(sshHostInput());
      const options = await sshConfigOptions();
      expect(sshHostInput()).toHaveAttribute("aria-expanded", "true");
      expect(options.map((option) => option.textContent?.replace(/\s+/g, " ").trim())).toEqual([
        "build-mac andy@build.example · ~/.ssh/build_ed25519",
        "server-dev dev@10.0.0.5:2222 · SSH agent · via bastion",
      ]);
    });

    it("filters the list as you type and fills the field with the keyboard", async () => {
      render(HostsView, { api: fakeApi() });
      await addHost();
      const input = sshHostInput();
      await fireEvent.input(input, { target: { value: "10.0" } });
      expect(input).toHaveAttribute("aria-expanded", "true");
      expect(await sshConfigOptions()).toHaveLength(1);
      await fireEvent.keyDown(input, { key: "ArrowDown" });
      await fireEvent.keyDown(input, { key: "Enter" });
      expect(input).toHaveValue("server-dev");
      expect(input).toHaveAttribute("aria-expanded", "false");
      expect(screen.getByText(/Connects as/).textContent?.replace(/\s+/g, " ")).toContain(
        "Connects as dev@10.0.0.5:2222 with your SSH agent's keys.",
      );
    });

    it("closes the SSH config list on Escape without closing the dialog", async () => {
      render(HostsView, { api: fakeApi() });
      await addHost();
      await fireEvent.click(sshHostInput());
      await sshConfigOptions();
      await fireEvent.keyDown(sshHostInput(), { key: "Escape" });
      expect(sshHostInput()).toHaveAttribute("aria-expanded", "false");
      expect(screen.getByRole("dialog", { name: "Add Remote Host" })).toBeTruthy();
    });

    it("fills the field from the list with the mouse", async () => {
      render(HostsView, { api: fakeApi() });
      await addHost();
      await fireEvent.click(sshHostInput());
      const [buildMac] = await sshConfigOptions();
      await fireEvent.click(buildMac!);
      expect(sshHostInput()).toHaveValue("build-mac");
    });

    it("starts with the trimmed target and name and shows only matching step updates", async () => {
      const { setup, emit } = fakeSetup();
      render(HostsView, { api: { ...fakeApi(), setup } });
      await startWizard(" Build machine ");
      expect(setup.start).toHaveBeenCalledExactlyOnceWith(
        "user@host",
        "Build machine",
        "tailscale",
      );

      const rows = within(screen.getByRole("list", { name: "Setup steps" })).getAllByRole(
        "listitem",
      );
      expect(rows).toHaveLength(9);
      const connect = within(rows[0]);
      expect(connect.getByText("Connect over SSH")).toBeTruthy();
      expect(connect.getByText("Pending")).toBeTruthy();
      emit({
        setupId: "first",
        kind: "step",
        step: "connect",
        status: "running",
        message: "Connecting…",
      });
      expect(await connect.findByText("Running")).toBeTruthy();
      expect(connect.getByText("Connecting…")).toBeTruthy();
      emit({
        setupId: "elsewhere",
        kind: "step",
        step: "connect",
        status: "failed",
        message: "Unrelated",
      });
      emit({
        setupId: "first",
        kind: "step",
        step: "connect",
        status: "done",
        message: "Connected",
        detail: "Welcome to the server",
      });
      expect(await connect.findByText("Connected")).toBeTruthy();
      expect(connect.getByText("Done")).toBeTruthy();
      expect(screen.queryByText("Unrelated")).toBeNull();
      expect(connect.queryByText("Connecting…")).toBeNull();
      const disclosure = connect.getByText("Details").closest("details");
      expect(disclosure).not.toHaveAttribute("open");
      expect(disclosure).toHaveTextContent("Welcome to the server");
    });

    it("rechecks requirements automatically after Run and advances to installation", async () => {
      const { setup, emit, unsubscribe } = fakeSetup();
      const writeText = vi.fn(async () => {});
      vi.stubGlobal("navigator", Object.create(navigator, { clipboard: { value: { writeText } } }));
      setup.start.mockResolvedValueOnce("first").mockResolvedValueOnce("retry");
      render(HostsView, { api: { ...fakeApi(), setup } });
      await startWizard("Build machine");
      emit({ setupId: "first", kind: "step", step: "connect", status: "done" });
      emit({ setupId: "first", kind: "step", step: "inspect", status: "done" });
      emit({
        setupId: "first",
        kind: "step",
        step: "prerequisites",
        status: "blocked",
        message: "Sign in to Tailscale to continue.",
        fix: {
          title: "Connect to your tailnet",
          text: "Run this on the host.",
          command: "sudo tailscale up",
          url: "https://tailscale.com/",
        },
      });
      expect(await screen.findByText("Blocked")).toBeTruthy();
      expect(unsubscribe).toHaveBeenCalledOnce();
      expect(screen.getByText("Connect to your tailnet")).toBeTruthy();
      expect(screen.getByText("sudo tailscale up")).toBeTruthy();
      let finish!: () => void;
      setup.runFix.mockImplementationOnce((_id, _step, output) => {
        output("Sign in at https://login.tailscale.com/");
        output("a/example\n");
        return new Promise<void>((resolve) => (finish = resolve));
      });
      expect(setup.runFix).not.toHaveBeenCalled();
      await fireEvent.click(screen.getByRole("button", { name: "Run" }));
      expect(setup.runFix).toHaveBeenCalledExactlyOnceWith(
        "first",
        "prerequisites",
        expect.any(Function),
      );
      const log = within(screen.getByRole("log"));
      expect(log.getByRole("link")).toHaveAttribute(
        "href",
        "https://login.tailscale.com/a/example",
      );
      expect(screen.getByRole("button", { name: "Running…" })).toBeDisabled();
      expect(screen.getByRole("button", { name: "Check Again" })).toBeDisabled();
      expect(screen.getByRole("link", { name: "Open link" })).toHaveAttribute(
        "href",
        "https://tailscale.com/",
      );
      await fireEvent.click(screen.getByRole("button", { name: "Copy" }));
      expect(writeText).toHaveBeenCalledWith("sudo tailscale up");
      expect(await screen.findByText("Copied")).toBeTruthy();
      expect(setup.start).toHaveBeenCalledOnce();
      finish();
      await waitFor(() => expect(setup.start).toHaveBeenCalledTimes(2));
      expect(setup.start).toHaveBeenNthCalledWith(2, "user@host", "Build machine", "tailscale");
      expect(setup.cancel).not.toHaveBeenCalled();
      expect(screen.queryByText("Blocked")).toBeNull();
      expect(screen.queryByText("sudo tailscale up")).toBeNull();
      expect(screen.queryByRole("button", { name: "Run" })).toBeNull();
      emit({ setupId: "retry", kind: "step", step: "connect", status: "running" });
      await waitFor(() => expect(screen.getAllByText("Done")).toHaveLength(2));
      expect(screen.getByText("Running").closest("li")).toHaveTextContent("Check requirements");
      emit({ setupId: "retry", kind: "step", step: "prerequisites", status: "done" });
      emit({ setupId: "retry", kind: "step", step: "install", status: "running" });
      await waitFor(() =>
        expect(screen.getByText("Running").closest("li")).toHaveTextContent("Install Amber"),
      );
      expect(setup.runFix).toHaveBeenCalledOnce();
    });

    it("shows the latest error if the recheck is still blocked and allows a manual check", async () => {
      const { setup, emit } = fakeSetup();
      setup.start.mockResolvedValueOnce("first").mockResolvedValueOnce("retry");
      render(HostsView, { api: { ...fakeApi(), setup } });
      await startWizard();
      const blocked = {
        kind: "step",
        step: "prerequisites",
        status: "blocked",
        fix: { title: "Start Tailscale", text: "Sign in.", command: "sudo tailscale up" },
      } as const;
      emit({ ...blocked, setupId: "first" });
      await fireEvent.click(await screen.findByRole("button", { name: "Run" }));
      await waitFor(() => expect(setup.start).toHaveBeenCalledTimes(2));
      emit({ setupId: "retry", kind: "step", step: "prerequisites", status: "running" });
      emit({ ...blocked, setupId: "retry", message: "Tailscale is still disconnected" });
      expect(await screen.findByRole("alert")).toHaveTextContent("Tailscale is still disconnected");
      expect(setup.runFix).toHaveBeenCalledOnce();
      await fireEvent.click(screen.getByRole("button", { name: "Check Again" }));
      expect(setup.start).toHaveBeenCalledTimes(3);
      expect(screen.queryByText("Tailscale is still disconnected")).toBeNull();
    });

    it("waits for manual confirmation when Run only opens Terminal for SSH", async () => {
      const { setup, emit } = fakeSetup();
      render(HostsView, { api: { ...fakeApi(), setup } });
      await startWizard();
      emit({
        setupId: "first",
        kind: "step",
        step: "connect",
        status: "blocked",
        fix: { title: "Trust this host", text: "Verify the host key.", command: "ssh user@host" },
      });
      await fireEvent.click(await screen.findByRole("button", { name: "Run" }));
      expect(await screen.findByText("Done")).toBeVisible();
      expect(setup.start).toHaveBeenCalledOnce();
      expect(screen.getByRole("button", { name: "Check Again" })).toBeEnabled();
    });

    it("retains failed output, clears it on rerun and stops an active command on dismissal", async () => {
      const { setup, emit } = fakeSetup();
      render(HostsView, { api: { ...fakeApi(), setup } });
      await startWizard();
      emit({
        setupId: "first",
        kind: "step",
        step: "service",
        status: "failed",
        fix: { title: "Inspect logs", text: "Check for errors.", command: "journalctl" },
      });
      setup.runFix.mockImplementationOnce(async (_id, _step, output) => {
        output("Permission denied");
        throw new Error("Command failed");
      });
      await fireEvent.click(await screen.findByRole("button", { name: "Run" }));
      expect(await screen.findByText("Command failed")).toBeVisible();
      expect(screen.getByRole("log")).toHaveTextContent("Permission denied");
      setup.runFix.mockImplementationOnce(() => new Promise<void>(() => {}));
      await fireEvent.click(screen.getByRole("button", { name: "Run" }));
      expect(screen.getByRole("log")).not.toHaveTextContent("Permission denied");
      await requestClose("Cancel");
      await fireEvent.click(await screen.findByRole("button", { name: "Stop Setup" }));
      await waitFor(() => expect(setup.cancel).toHaveBeenCalledExactlyOnceWith("first"));
    });

    it("offers the background daemon restart command for copying only", async () => {
      const { setup, emit } = fakeSetup();
      const writeText = vi.fn(async () => {});
      vi.stubGlobal("navigator", Object.create(navigator, { clipboard: { value: { writeText } } }));
      render(HostsView, { api: { ...fakeApi(), setup } });
      await startWizard();
      const copyCommand = "nohup ~/.local/bin/amber-helper daemon >/dev/null 2>&1 &";
      emit({
        setupId: "first",
        kind: "step",
        step: "service",
        status: "done",
        fix: { title: "Start Amber again after a restart", text: "Run after reboot.", copyCommand },
      });
      emit({ setupId: "first", kind: "finished", host: saved });
      await screen.findByRole("heading", { name: "Build Mac is ready" });
      expect(screen.getByText(copyCommand)).toBeVisible();
      expect(screen.queryByRole("button", { name: "Run" })).toBeNull();
      await fireEvent.click(screen.getByRole("button", { name: "Copy" }));
      expect(writeText).toHaveBeenCalledWith(copyCommand);
      expect(setup.runFix).not.toHaveBeenCalled();
    });

    it("refreshes the hosts and background catalog when setup finishes", async () => {
      const { setup, emit, unsubscribe } = fakeSetup();
      const api = fakeApi([]);
      const onProfilesChange = vi.fn();
      render(HostsView, { api: { ...api, setup }, onProfilesChange });
      await startWizard();
      api.list.mockResolvedValue([saved]);
      emit({ setupId: "first", kind: "finished", host: saved });
      expect(await screen.findByRole("heading", { name: "Build Mac is ready" })).toBeTruthy();
      expect(onProfilesChange).toHaveBeenCalledOnce();
      expect(screen.queryByRole("button", { name: "Open" })).toBeNull();
      await fireEvent.click(screen.getByRole("button", { name: "Done" }));
      await waitFor(() =>
        expect(screen.queryByRole("dialog", { name: "Add Remote Host" })).toBeNull(),
      );
      expect(hostRow(saved.name)).toBeTruthy();
      expect(unsubscribe).toHaveBeenCalledOnce();
      expect(setup.cancel).not.toHaveBeenCalled();
    });

    async function requestClose(action: string) {
      if (action === "Escape") await fireEvent.keyDown(window, { key: "Escape" });
      else await fireEvent.click(screen.getByRole("button", { name: action }));
    }

    it.each(["Close", "Cancel", "Escape"])(
      "asks before cancelling a running attempt on %s",
      async (action) => {
        const { setup, unsubscribe } = fakeSetup();
        render(HostsView, { api: { ...fakeApi(), setup } });
        await startWizard();
        await requestClose(action);
        const confirm = await screen.findByRole("dialog", { name: "Stop setting up this host?" });
        expect(within(confirm).getByText("user@host")).toBeTruthy();
        expect(setup.cancel).not.toHaveBeenCalled();
        await fireEvent.click(within(confirm).getByRole("button", { name: "Stop Setup" }));
        await waitFor(() => expect(setup.cancel).toHaveBeenCalledExactlyOnceWith("first"));
        expect(unsubscribe).toHaveBeenCalledOnce();
        expect(screen.queryByRole("dialog", { name: "Add Remote Host" })).toBeNull();
      },
    );

    it("keeps a running attempt when stopping is cancelled", async () => {
      const { setup } = fakeSetup();
      render(HostsView, { api: { ...fakeApi(), setup } });
      await startWizard();
      await requestClose("Close");
      const confirm = await screen.findByRole("dialog", { name: "Stop setting up this host?" });
      await fireEvent.click(within(confirm).getByRole("button", { name: "Cancel" }));
      await waitFor(() =>
        expect(screen.queryByRole("dialog", { name: "Stop setting up this host?" })).toBeNull(),
      );
      expect(setup.cancel).not.toHaveBeenCalled();
      expect(screen.getByRole("dialog", { name: "Add Remote Host" })).toBeTruthy();
    });

    it("ignores clicks on the background behind the add dialog", async () => {
      const { setup } = fakeSetup();
      render(HostsView, { api: { ...fakeApi(), setup } });
      await startWizard();
      const dialog = screen.getByRole("dialog", { name: "Add Remote Host" });
      const backdrop = dialog.parentElement?.querySelector('[role="presentation"]');
      expect(backdrop).toBeTruthy();
      await fireEvent.click(backdrop!);
      expect(screen.getByRole("dialog", { name: "Add Remote Host" })).toBeTruthy();
      expect(screen.queryByRole("dialog", { name: "Stop setting up this host?" })).toBeNull();
      expect(setup.cancel).not.toHaveBeenCalled();
    });

    it("closes without asking once setup has stopped running", async () => {
      const { setup, emit } = fakeSetup();
      render(HostsView, { api: { ...fakeApi(), setup } });
      await startWizard();
      emit({ setupId: "first", kind: "error", message: "boom" });
      await screen.findByRole("button", { name: "Try Again" });
      await requestClose("Close");
      await waitFor(() =>
        expect(screen.queryByRole("dialog", { name: "Add Remote Host" })).toBeNull(),
      );
      expect(screen.queryByRole("dialog", { name: "Stop setting up this host?" })).toBeNull();
    });

    it("shows the setup error and retries without an optional name", async () => {
      const { setup, emit } = fakeSetup();
      render(HostsView, { api: { ...fakeApi(), setup } });
      await startWizard("  ");
      emit({ setupId: "first", kind: "error", message: "SSH connection dropped" });
      expect(await screen.findByRole("alert")).toHaveTextContent("SSH connection dropped");
      await fireEvent.click(screen.getByRole("button", { name: "Try Again" }));
      expect(setup.start).toHaveBeenNthCalledWith(1, "user@host", undefined, "tailscale");
      expect(setup.start).toHaveBeenNthCalledWith(2, "user@host", undefined, "tailscale");
      expect(screen.queryByRole("alert")).toBeNull();
    });
  });
});
