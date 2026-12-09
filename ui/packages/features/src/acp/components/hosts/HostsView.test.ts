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
    open: vi.fn(async () => {}),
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
  return screen.queryByRole("button", { name: `Edit ${name}` });
}

async function showSettings(name = saved.name) {
  await fireEvent.click(await screen.findByRole("button", { name: `Edit ${name}` }));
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

  it("lists each host as a card, then the Add Remote Host… card", async () => {
    render(HostsView, { api: fakeApi() });
    const edit = await screen.findByRole("button", { name: `Edit ${saved.name}` });
    const row = edit.closest("li")!;
    expect(row.textContent).toContain(saved.name);
    expect(row.textContent).toContain(saved.url);
    const add = screen.getByRole("button", { name: "Add Remote Host…" });
    expect(row.compareDocumentPosition(add) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(
      within(screen.getByRole("list", { name: "Remote hosts" })).getAllByRole("listitem"),
    ).toHaveLength(2);
    // Open/Forget live behind the panel now, not on it.
    expect(screen.queryByRole("button", { name: /^Open/ })).toBeNull();
    expect(screen.queryByRole("button", { name: /^Forget/ })).toBeNull();
  });

  it("connects to a host from its card", async () => {
    const api = fakeApi();
    render(HostsView, { api });
    await fireEvent.click(await screen.findByRole("button", { name: `Connect to ${saved.name}` }));
    expect(api.open).toHaveBeenCalledExactlyOnceWith(saved.id);
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("shows a failed connection on the host's card", async () => {
    const api = fakeApi();
    api.open.mockRejectedValueOnce("SSH tunnel could not start");
    render(HostsView, { api });
    await fireEvent.click(await screen.findByRole("button", { name: `Connect to ${saved.name}` }));
    expect(await screen.findByText("SSH tunnel could not start")).toBeTruthy();
    expect(screen.getByRole("button", { name: `Connect to ${saved.name}` })).toBeEnabled();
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
  });

  it("offers Revert Changes once a host differs from when the page opened", async () => {
    const api = fakeApi();
    render(HostsView, { api });
    const form = within(await showSettings());
    expect(screen.queryByRole("button", { name: `Revert changes to ${saved.name}` })).toBeNull();

    await fireEvent.input(form.getByLabelText("Name"), { target: { value: "Renamed" } });
    await fireEvent.blur(form.getByLabelText("Name"));
    await fireEvent.change(form.getByLabelText("Host icon"), { target: { value: "server" } });
    await fireEvent.click(await screen.findByRole("button", { name: "Revert changes to Renamed" }));

    await waitFor(() =>
      expect(api.update).toHaveBeenLastCalledWith(saved.id, {
        name: saved.name,
        icon: "globe",
        color: "#0a84ff",
      }),
    );
    expect(hostRow(saved.name)).toBeTruthy();
    const reverted = within(screen.getByRole("group", { name: `Settings for ${saved.name}` }));
    expect((reverted.getByLabelText("Name") as HTMLInputElement).value).toBe(saved.name);
    expect((reverted.getByLabelText("Host icon") as HTMLSelectElement).value).toBe("globe");
    expect(screen.queryByRole("button", { name: /^Revert changes/ })).toBeNull();
  });

  it("puts Revert Changes after Delete Host… in the form", async () => {
    render(HostsView, { api: fakeApi() });
    const group = await showSettings();
    await fireEvent.change(within(group).getByLabelText("Host icon"), {
      target: { value: "server" },
    });
    const revert = await within(group).findByRole("button", {
      name: `Revert changes to ${saved.name}`,
    });
    const remove = within(group).getByRole("button", { name: "Delete Host…" });
    expect(remove.compareDocumentPosition(revert) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it("drops a pending name save when reverting", async () => {
    const api = fakeApi();
    render(HostsView, { api });
    const form = within(await showSettings());
    await fireEvent.input(form.getByLabelText("Name"), { target: { value: "Typing" } });
    await fireEvent.click(screen.getByRole("button", { name: "Revert changes to Typing" }));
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

    it("suggests SSH config hosts with the user, host and key each resolves to", async () => {
      const { setup } = fakeSetup();
      render(HostsView, { api: { ...fakeApi(), setup } });
      await addHost();
      const input = screen.getByRole("combobox", { name: "SSH host" });
      await fireEvent.click(
        await screen.findByRole("button", { name: "Auto Fill from SSH Config" }),
      );
      const list = screen.getByRole("listbox", { name: "SSH config hosts", hidden: true });
      const options = await within(list).findAllByRole("option");
      expect(options.map((option) => option.textContent?.replace(/\s+/g, " ").trim())).toEqual([
        "build-mac andy@build.example · ~/.ssh/build_ed25519",
        "server-dev dev@10.0.0.5:2222 · SSH agent · via bastion",
      ]);
      expect(setup.listSshHosts).toHaveBeenCalledOnce();

      await fireEvent.input(input, { target: { value: "10.0" } });
      expect(within(list).getAllByRole("option")).toHaveLength(1);
      await fireEvent.keyDown(input, { key: "ArrowDown" });
      await fireEvent.keyDown(input, { key: "Enter" });
      expect(input).toHaveValue("server-dev");
      expect(input).toHaveAttribute("aria-expanded", "false");
      expect(screen.getByText(/Connects as/).textContent?.replace(/\s+/g, " ")).toContain(
        "Connects as dev@10.0.0.5:2222 with your SSH agent's keys.",
      );
    });

    it("closes the suggestions on Escape without closing the dialog", async () => {
      render(HostsView, { api: fakeApi() });
      await addHost();
      const input = screen.getByRole("combobox", { name: "SSH host" });
      await fireEvent.click(
        await screen.findByRole("button", { name: "Auto Fill from SSH Config" }),
      );
      await screen.findByRole("listbox", { name: "SSH config hosts" });
      await fireEvent.keyDown(input, { key: "Escape" });
      expect(input).toHaveAttribute("aria-expanded", "false");
      expect(screen.getByRole("dialog", { name: "Add Remote Host" })).toBeTruthy();
    });

    it("keeps the SSH config list closed when the field is clicked", async () => {
      render(HostsView, { api: fakeApi() });
      await addHost();
      await screen.findByRole("button", { name: "Auto Fill from SSH Config" });
      const input = screen.getByRole("combobox", { name: "SSH host" });
      await fireEvent.focus(input);
      await fireEvent.click(input);
      expect(input).toHaveAttribute("aria-expanded", "false");
    });

    it("lists every SSH config host from the dropdown button and fills the field", async () => {
      render(HostsView, { api: fakeApi() });
      await addHost();
      const input = screen.getByRole("combobox", { name: "SSH host" });
      await fireEvent.input(input, { target: { value: "build" } });
      await fireEvent.blur(input);
      await fireEvent.click(
        await screen.findByRole("button", { name: "Auto Fill from SSH Config" }),
      );
      const list = screen.getByRole("listbox", { name: "SSH config hosts" });
      expect(within(list).getAllByRole("option")).toHaveLength(2);
      await fireEvent.click(within(list).getByRole("option", { name: /^server-dev/ }));
      expect(input).toHaveValue("server-dev");
      expect(input).toHaveAttribute("aria-expanded", "false");
    });

    it("picks a suggestion with the mouse", async () => {
      render(HostsView, { api: fakeApi() });
      await addHost();
      const input = screen.getByRole("combobox", { name: "SSH host" });
      await fireEvent.click(
        await screen.findByRole("button", { name: "Auto Fill from SSH Config" }),
      );
      await fireEvent.click(
        await within(await screen.findByRole("listbox")).findByRole("option", {
          name: /^build-mac/,
        }),
      );
      expect(input).toHaveValue("build-mac");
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

    it("shows a blocked step's fix, copies its command, and checks again with fresh steps", async () => {
      const { setup, emit, unsubscribe } = fakeSetup();
      const writeText = vi.fn(async () => {});
      vi.stubGlobal("navigator", Object.create(navigator, { clipboard: { value: { writeText } } }));
      setup.start.mockResolvedValueOnce("first").mockResolvedValueOnce("retry");
      render(HostsView, { api: { ...fakeApi(), setup } });
      await startWizard("Build machine");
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
      expect(screen.getByRole("link", { name: "Open link" })).toHaveAttribute(
        "href",
        "https://tailscale.com/",
      );
      await fireEvent.click(screen.getByRole("button", { name: "Copy" }));
      expect(writeText).toHaveBeenCalledWith("sudo tailscale up");
      expect(await screen.findByText("Copied")).toBeTruthy();
      await fireEvent.click(screen.getByRole("button", { name: "Check Again" }));
      expect(setup.start).toHaveBeenNthCalledWith(2, "user@host", "Build machine", "tailscale");
      expect(setup.cancel).not.toHaveBeenCalled();
      expect(screen.queryByText("Blocked")).toBeNull();
      expect(screen.queryByText("sudo tailscale up")).toBeNull();
      expect(screen.getAllByText("Pending")).toHaveLength(9);
    });

    it.each(["Open", "Done"])(
      "refreshes the hosts list when setup finishes and closes with %s",
      async (action) => {
        const { setup, emit, unsubscribe } = fakeSetup();
        const api = fakeApi([]);
        render(HostsView, { api: { ...api, setup } });
        await startWizard();
        api.list.mockResolvedValue([saved]);
        emit({ setupId: "first", kind: "finished", host: saved });
        expect(await screen.findByRole("heading", { name: "Build Mac is ready" })).toBeTruthy();
        expect(screen.getByRole("button", { name: "Open" })).toBeTruthy();
        expect(screen.getByRole("button", { name: "Done" })).toBeTruthy();
        await fireEvent.click(screen.getByRole("button", { name: action }));
        await waitFor(() =>
          expect(screen.queryByRole("dialog", { name: "Add Remote Host" })).toBeNull(),
        );
        expect(hostRow(saved.name)).toBeTruthy();
        expect(unsubscribe).toHaveBeenCalledOnce();
        expect(setup.cancel).not.toHaveBeenCalled();
        if (action === "Open") expect(api.open).toHaveBeenCalledExactlyOnceWith(saved.id);
        else expect(api.open).not.toHaveBeenCalled();
      },
    );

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
