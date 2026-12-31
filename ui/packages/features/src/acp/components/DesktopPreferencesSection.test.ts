import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/svelte";
import { afterEach, describe, expect, it, vi } from "vitest";
import { desktopUpdate } from "../desktopUpdate";
import { initializeStatefulModule } from "../hostRpc";
import DesktopPreferencesSection from "./DesktopPreferencesSection.svelte";

type UpdateChannel = "stable" | "nightly";

interface StableSwitchResult {
  status: "alreadyStable" | "noUpdate" | "cancelled" | "available";
  currentVersion: string;
  version?: string;
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason: unknown) => void;
  const promise = new Promise<T>((promiseResolve, promiseReject) => {
    resolve = promiseResolve;
    reject = promiseReject;
  });
  return { promise, resolve, reject };
}

function desktopSettings(updateChannel: UpdateChannel) {
  return {
    themePreference: "system",
    chatFontSize: 15,
    codeFontFamily: "Menlo",
    codeFontFamilies: ["Menlo"],
    codeFontSize: 13,
    editorLineWrap: "markdown",
    editorCursorBlink: true,
    terminalFontFamily: "Menlo",
    terminalFontFamilies: ["Menlo"],
    terminalFontSize: 12,
    terminalCursorStyle: "block",
    terminalCursorBlink: true,
    toolActivity: "grouped",
    steerWithEnter: false,
    windowVibrancy: true,
    updateChannel,
    fileOpenerId: "default",
    fileOpeners: [],
  };
}

afterEach(() => {
  cleanup();
  desktopUpdate.set({ available: false, busy: false, downloading: false });
});

describe("DesktopPreferencesSection", () => {
  it("defaults to fading panels and remembers the outline option across settings visits", async () => {
    initializeStatefulModule(async () => desktopSettings("stable"));
    const key = "camber.desktop.panelFocus";
    const toggle = () => screen.getByRole("switch", { name: "Outline the active panel" });
    localStorage.removeItem(key);
    try {
      const view = render(DesktopPreferencesSection);
      expect(toggle()).not.toBeChecked();
      await fireEvent.click(toggle());
      expect(localStorage.getItem(key)).toBe("outline");
      view.unmount();

      render(DesktopPreferencesSection);
      expect(toggle()).toBeChecked();
      await fireEvent.click(toggle());
      expect(localStorage.getItem(key)).toBe("fade");
    } finally {
      localStorage.removeItem(key);
    }
  });

  it("offers the two Amber icons and restores the saved choice", async () => {
    const platform = vi.spyOn(window.navigator, "platform", "get").mockReturnValue("MacIntel");
    try {
      let settings = { ...desktopSettings("stable"), appIconVariant: "default" };
      const writes: string[] = [];
      initializeStatefulModule(async (method, args) => {
        if (method === "getDesktopSettings") return settings;
        if (method === "setDesktopAppIconVariant") {
          const appIconVariant = args[0] as string;
          writes.push(appIconVariant);
          settings = { ...settings, appIconVariant };
          return settings;
        }
        throw new Error(`Unexpected desktop RPC: ${method}`);
      });

      const mounted = render(DesktopPreferencesSection);
      const picker = within(screen.getByRole("radiogroup", { name: "App icon" }));
      const standard = picker.getByRole("radio", { name: "Default" });
      const plain = picker.getByRole("radio", { name: "Alternate" });
      expect(picker.getAllByRole("radio")).toHaveLength(2);
      await waitFor(() => expect(plain).toBeEnabled());
      expect(standard).toBeChecked();

      await fireEvent.click(plain);
      await waitFor(() => expect(writes).toEqual(["plain"]));
      await waitFor(() => expect(plain).toBeEnabled());
      mounted.unmount();

      render(DesktopPreferencesSection);
      const restored = screen.getByRole("radio", { name: "Alternate" });
      await waitFor(() => expect(restored).toBeChecked());
      await fireEvent.click(screen.getByRole("radio", { name: "Default" }));
      await waitFor(() => expect(writes).toEqual(["plain", "default"]));
    } finally {
      platform.mockRestore();
    }
  });

  it("saves and restores line wrapping with the editor preferences", async () => {
    let settings = desktopSettings("stable");
    const writes: unknown[][] = [];
    initializeStatefulModule(async (method, args) => {
      if (method === "getDesktopSettings") return settings;
      if (method === "setDesktopCodePreferences") {
        writes.push(args);
        settings = { ...settings, editorLineWrap: args[2] as string };
        return settings;
      }
      throw new Error(`Unexpected desktop RPC: ${method}`);
    });

    const mounted = render(DesktopPreferencesSection);
    const picker = screen.getByRole("combobox", { name: "Wrap lines" });
    await waitFor(() => expect(picker).toBeEnabled());
    expect(picker).toHaveDisplayValue("Markdown only");
    expect(within(picker).getAllByRole("option")).toHaveLength(3);
    await fireEvent.change(picker, { target: { value: "always" } });
    await waitFor(() => expect(writes).toEqual([["Menlo", 13, "always"]]));
    mounted.unmount();

    render(DesktopPreferencesSection);
    const restored = screen.getByRole("combobox", { name: "Wrap lines" });
    await waitFor(() => expect(restored).toHaveDisplayValue("Always"));
    await fireEvent.change(restored, { target: { value: "never" } });
    await waitFor(() => expect(writes.at(-1)).toEqual(["Menlo", 13, "never"]));
  });

  it("keeps the last wrap choice when switching back during a save", async () => {
    const settings = desktopSettings("stable");
    const firstSave = deferred<typeof settings>();
    const writes: unknown[] = [];
    initializeStatefulModule(async (method, args) => {
      if (method === "getDesktopSettings") return settings;
      if (method === "setDesktopCodePreferences") {
        writes.push(args[2]);
        return writes.length === 1 ? firstSave.promise : settings;
      }
      throw new Error(`Unexpected desktop RPC: ${method}`);
    });

    render(DesktopPreferencesSection);
    const picker = screen.getByRole("combobox", { name: "Wrap lines" });
    await waitFor(() => expect(picker).toBeEnabled());
    await fireEvent.change(picker, { target: { value: "always" } });
    await fireEvent.change(picker, { target: { value: "markdown" } });
    expect(writes).toEqual(["always"]);
    firstSave.resolve({ ...settings, editorLineWrap: "always" });
    await waitFor(() => expect(writes).toEqual(["always", "markdown"]));
    expect(picker).toHaveDisplayValue("Markdown only");
  });

  it("saves editor and terminal cursor blink independently", async () => {
    let settings = desktopSettings("stable");
    const writes: unknown[][] = [];
    initializeStatefulModule(async (method, args) => {
      if (method === "getDesktopSettings") return settings;
      if (method === "setDesktopCursorBlink") {
        const [target, enabled] = args;
        writes.push(args);
        const key = target === "editor" ? "editorCursorBlink" : "terminalCursorBlink";
        settings = { ...settings, [key]: enabled };
        return settings;
      }
      throw new Error(`Unexpected desktop RPC: ${method}`);
    });

    render(DesktopPreferencesSection);
    const editor = await screen.findByRole("switch", { name: "Editor cursor blink" });
    const terminal = screen.getByRole("switch", { name: "Terminal cursor blink" });
    expect(editor).toBeChecked();
    expect(terminal).toBeChecked();

    await waitFor(() => expect(editor).toBeEnabled());
    await fireEvent.click(editor);
    await waitFor(() => expect(editor).not.toBeChecked());
    expect(terminal).toBeChecked();

    await fireEvent.click(terminal);
    await waitFor(() => expect(terminal).not.toBeChecked());
    expect(writes).toEqual([
      ["editor", false],
      ["terminal", false],
    ]);
  });

  it("persists the Steer with Enter preference", async () => {
    let settings = desktopSettings("stable");
    const writes: boolean[] = [];

    initializeStatefulModule(async (method, args) => {
      if (method === "getDesktopSettings") return settings;
      if (method === "setDesktopSteerWithEnter") {
        const steerWithEnter = args[0] as boolean;
        writes.push(steerWithEnter);
        settings = { ...settings, steerWithEnter };
        return settings;
      }
      throw new Error(`Unexpected desktop RPC: ${method}`);
    });

    render(DesktopPreferencesSection);
    const preference = await screen.findByRole("switch", { name: "Steer with Enter" });
    expect(preference).not.toBeChecked();

    await fireEvent.click(preference);

    await waitFor(() => expect(writes).toEqual([true]));
    expect(preference).toBeChecked();
  });

  it("keeps preference toggles interactive while changes are being saved", async () => {
    const settings = desktopSettings("stable");
    const firstSteerSave = deferred<ReturnType<typeof desktopSettings>>();
    const secondSteerSave = deferred<ReturnType<typeof desktopSettings>>();
    const steerWrites: boolean[] = [];

    initializeStatefulModule(async (method, args) => {
      if (method === "getDesktopSettings") return settings;
      if (method === "setDesktopSteerWithEnter") {
        steerWrites.push(args[0] as boolean);
        return await (steerWrites.length === 1 ? firstSteerSave.promise : secondSteerSave.promise);
      }
      throw new Error(`Unexpected desktop RPC: ${method}`);
    });

    render(DesktopPreferencesSection);
    const steer = await screen.findByRole("switch", { name: "Steer with Enter" });

    await fireEvent.click(steer);
    expect(steer).toBeEnabled();
    expect(steer).toBeChecked();

    await fireEvent.click(steer);
    expect(steer).toBeEnabled();
    expect(steer).not.toBeChecked();
    expect(steerWrites).toEqual([true]);

    firstSteerSave.resolve({ ...settings, steerWithEnter: true });
    await waitFor(() => expect(steerWrites).toEqual([true, false]));
    secondSteerSave.resolve({ ...settings, steerWithEnter: false });
  });

  it("does not show a saving state for the preferred editor dropdown", async () => {
    const saveFileOpener = deferred<unknown>();
    const settings = {
      ...desktopSettings("stable"),
      fileOpeners: [
        { id: "default", label: "Default", kind: "default" as const },
        { id: "app:code", label: "Visual Studio Code", kind: "application" as const },
      ],
    };
    let writeCalls = 0;

    initializeStatefulModule(async (method) => {
      if (method === "getDesktopSettings") return settings;
      if (method === "setDesktopFileOpener") {
        writeCalls += 1;
        return await saveFileOpener.promise;
      }
      throw new Error(`Unexpected desktop RPC: ${method}`);
    });

    render(DesktopPreferencesSection);
    await fireEvent.click(await screen.findByRole("button", { name: "Open files in" }));
    await fireEvent.click(await screen.findByText("Visual Studio Code"));
    await waitFor(() => expect(writeCalls).toBe(1));

    expect(screen.queryByText("Saving")).not.toBeInTheDocument();

    saveFileOpener.resolve({ ...settings, fileOpenerId: "app:code" });
  });

  it("renders a compact Updates channel control after Default Layout", async () => {
    initializeStatefulModule(async (method) => {
      if (method === "getDesktopSettings") return desktopSettings("stable");
      throw new Error(`Unexpected desktop RPC: ${method}`);
    });

    render(DesktopPreferencesSection);

    const channelSelect = await screen.findByRole("combobox", { name: "Updates channel" });
    const defaultLayoutHeading = screen.getByRole("heading", { name: "Default Layout" });
    const updatesHeading = screen.getByRole("heading", { name: "Updates channel" });

    expect(channelSelect.parentElement).toHaveClass("max-w-[360px]");
    expect(
      screen.queryByText("Which release channel this app updates from"),
    ).not.toBeInTheDocument();
    expect(
      defaultLayoutHeading.compareDocumentPosition(updatesHeading) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
  });

  const scenarios: Array<{
    name: string;
    settle: (operation: ReturnType<typeof deferred<StableSwitchResult>>) => void;
    expectedMessage: string;
  }> = [
    {
      name: "cancelled switch",
      settle: ({ resolve }) =>
        resolve({
          status: "cancelled",
          currentVersion: "1.3.0",
          version: "1.2.0",
        }),
      expectedMessage: "The Stable switch was cancelled, so Preview remains selected.",
    },
    {
      name: "missing Stable build",
      settle: ({ resolve }) =>
        resolve({
          status: "noUpdate",
          currentVersion: "1.3.0",
        }),
      expectedMessage: "No Stable build is currently available, so Preview remains selected.",
    },
    {
      name: "updater error",
      settle: ({ reject }) => reject(new Error("feed unavailable")),
      expectedMessage: "Couldn't switch to Stable: feed unavailable. Preview remains selected",
    },
  ];

  it.each(scenarios)(
    "keeps the selector locked and restores Preview after a $name",
    async ({ settle, expectedMessage }) => {
      const stableSwitch = deferred<StableSwitchResult>();
      const channelWrites: UpdateChannel[] = [];
      const messages: string[] = [];
      let switchCalls = 0;
      let settings = desktopSettings("nightly");

      initializeStatefulModule(async (method, args) => {
        switch (method) {
          case "getDesktopSettings":
            return settings;
          case "setDesktopUpdateChannel": {
            const updateChannel = args[0] as UpdateChannel;
            channelWrites.push(updateChannel);
            settings = desktopSettings(updateChannel);
            // The native command emits this event before its promise resolves.
            window.dispatchEvent(
              new CustomEvent("camber:desktop-settings-changed", { detail: settings }),
            );
            return settings;
          }
          case "switchDesktopToStable":
            switchCalls += 1;
            return await stableSwitch.promise;
          case "showInfoMessage":
            messages.push(args[0] as string);
            return;
          default:
            throw new Error(`Unexpected desktop RPC: ${method}`);
        }
      });

      render(DesktopPreferencesSection);
      const stableOption = await screen.findByRole("option", { name: "Stable (recommended)" });
      const channelSelect = stableOption.parentElement as HTMLSelectElement;
      await waitFor(() => expect(channelSelect).toHaveValue("nightly"));

      await fireEvent.change(channelSelect, { target: { value: "stable" } });
      await waitFor(() => expect(switchCalls).toBe(1));

      // The settings event above marks updateChannelStatus as saved. The
      // independent transition flag must keep the selector locked regardless.
      expect(channelSelect).toBeDisabled();
      expect(screen.getByText("Switching")).toBeInTheDocument();

      settle(stableSwitch);

      await waitFor(() => {
        expect(channelWrites).toEqual(["stable", "nightly"]);
        expect(channelSelect).toHaveValue("nightly");
        expect(channelSelect).toBeEnabled();
      });
      expect(messages.some((message) => message.includes(expectedMessage))).toBe(true);
    },
  );
});
