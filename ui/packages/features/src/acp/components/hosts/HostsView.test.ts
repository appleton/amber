import { fireEvent, render, screen, waitFor, within } from "@testing-library/svelte";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import HostsView from "./HostsView.svelte";
import type { RemoteHost, RemoteHostsApi } from "./remoteHosts";

const saved: RemoteHost = { id: "profile", name: "Build Mac", url: "https://build.test:8737" };

function fakeApi(hosts: RemoteHost[] = [saved]) {
  return {
    list: vi.fn(async () => hosts),
    open: vi.fn(async () => {}),
    forget: vi.fn(async () => {}),
    enroll: vi.fn(async () => saved),
    update: vi.fn(async (id: string, settings) => ({ ...saved, id, ...settings })),
  } satisfies RemoteHostsApi;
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
    const row = await screen.findByRole("button", { name: `Edit ${saved.name}` });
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

  async function fillEnrolment() {
    await fireEvent.click(await screen.findByRole("button", { name: "Add Remote Host…" }));
    await fireEvent.input(screen.getByLabelText("Server URL"), { target: { value: saved.url } });
    await fireEvent.input(screen.getByLabelText("Server name"), { target: { value: saved.name } });
    await fireEvent.input(screen.getByLabelText("One-time code"), {
      target: { value: "fixture-code" },
    });
  }

  it("keeps enrolment errors in the form and never opens a failed host", async () => {
    const api = fakeApi([]);
    api.enroll.mockRejectedValueOnce("Server returned HTTP 401");
    render(HostsView, { api });
    await fillEnrolment();
    await fireEvent.submit(screen.getByRole("form", { name: "Add remote host" }));

    expect((await screen.findByRole("alert")).textContent).toContain("401");
    expect(api.enroll).toHaveBeenCalledWith({
      name: saved.name,
      url: saved.url,
      code: "fixture-code",
      caPem: undefined,
    });
    expect(api.open).not.toHaveBeenCalled();
    expect(screen.getByRole("form", { name: "Add remote host" })).toBeTruthy();
  });

  it("enrols, then opens the new host and closes the dialog", async () => {
    const api = fakeApi([]);
    render(HostsView, { api });
    await fillEnrolment();
    api.list.mockResolvedValue([saved]);
    await fireEvent.submit(screen.getByRole("form", { name: "Add remote host" }));

    await waitFor(() => expect(api.open).toHaveBeenCalledWith(saved.id));
    expect(hostRow(saved.name)).toBeTruthy();
    expect(screen.queryByRole("form", { name: "Add remote host" })).toBeNull();
  });
});
