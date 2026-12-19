import type { ACPNavProjectIconsState } from "@camber/helperapi/schemas";
import { fireEvent, render, screen, waitFor } from "@testing-library/svelte";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ACPProjectRepository } from "../features/ProjectRepository.svelte";
import { initializeStatefulModule } from "../hostRpc";
import type { ACPNavProject, ACPNavProjectSettings } from "../navTypes";
import { groupFederatedProjects } from "./hosts/federatedProjects";
import Harness from "./ProjectSettingsView.test.svelte";

const PROJECT_PATH = "/tmp/project";

beforeEach(() => {
  vi.stubGlobal(
    "ResizeObserver",
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
  );
});
afterEach(() => vi.unstubAllGlobals());

function makeProjectsRepo(initial: Partial<ACPNavProjectSettings> = {}) {
  const getProjectSettings = vi.fn(async (path: string) => ({
    path,
    setupScript: "",
    teardownScript: "",
    userPrompt: "",
    ...initial,
  }));
  // Mirror the helper, which trims scripts before persisting and echoes the
  // trimmed settings back in the save response.
  const setProjectSettings = vi.fn(async (settings: ACPNavProjectSettings) => ({
    path: settings.path,
    setupScript: settings.setupScript.trim(),
    teardownScript: settings.teardownScript.trim(),
    userPrompt: settings.userPrompt.trim(),
  }));
  const listProjectIcons = vi.fn(async (_path: string): Promise<ACPNavProjectIconsState> => ({}));
  const setProjectIcon = vi.fn(async (_path: string, _iconPath: string, _iconData?: string) => {});
  return {
    repo: {
      projects: [],
      getProjectSettings,
      setProjectSettings,
      listProjectIcons,
      setProjectIcon,
      renameProject: vi.fn(async () => {}),
      removeProject: vi.fn(async () => {}),
    } as unknown as ACPProjectRepository,
    getProjectSettings,
    setProjectSettings,
    listProjectIcons,
    setProjectIcon,
  };
}

it("chooses a suggested icon or imports an image through the native picker", async () => {
  const { repo, listProjectIcons, setProjectIcon } = makeProjectsRepo();
  listProjectIcons.mockResolvedValue({
    icons: [{ path: "app/favicon.ico", dataUrl: "data:image/x-icon;base64,AA==" }],
  });
  const nativePicker = vi.fn().mockResolvedValue({ name: "mark.png", data: "selected-image" });
  initializeStatefulModule(nativePicker);
  render(Harness, { projects: repo });

  await fireEvent.click(await screen.findByRole("button", { name: "app/favicon.ico" }));
  expect(setProjectIcon).toHaveBeenCalledWith(PROJECT_PATH, "app/favicon.ico", undefined);
  expect(screen.getByRole("button", { name: "Clear icon" })).toBeDisabled();
  await fireEvent.click(screen.getByRole("button", { name: "Change icon" }));
  expect(nativePicker).toHaveBeenCalledWith("selectProjectIconFile", [PROJECT_PATH]);
  expect(setProjectIcon).toHaveBeenCalledWith(PROJECT_PATH, "mark.png", "selected-image");

  nativePicker.mockResolvedValue(undefined);
  await fireEvent.click(screen.getByRole("button", { name: "Change icon" }));
  expect(setProjectIcon).toHaveBeenCalledTimes(2);
});

it("keeps a same-named suggestion unselected when an imported icon differs", async () => {
  const { repo, listProjectIcons, setProjectIcon } = makeProjectsRepo();
  const path = "logo.png";
  listProjectIcons.mockResolvedValue({
    icons: [{ path, dataUrl: "data:image/png;base64,AA==" }],
  });
  render(Harness, {
    projects: {
      ...repo,
      projects: [
        {
          path: PROJECT_PATH,
          name: "Project",
          isWorktree: false,
          collapsed: false,
          displayOrder: 0,
          createdAt: "",
          updatedAt: "",
          icon: { path, dataUrl: "data:image/png;base64,AQ==" },
        },
      ],
    },
  });

  expect(await screen.findByRole("button", { name: path })).toHaveAttribute(
    "aria-pressed",
    "false",
  );
  const clear = screen.getByRole("button", { name: "Clear icon" });
  expect(clear).toBeEnabled();
  await fireEvent.click(clear);
  expect(setProjectIcon).toHaveBeenCalledWith(PROJECT_PATH, "", undefined);
});

it("explains when the active helper predates project icons", async () => {
  const { repo, listProjectIcons } = makeProjectsRepo();
  listProjectIcons.mockRejectedValue({
    code: -32601,
    message: "method not supported: camber/acpNav/listProjectIcons",
  });
  render(Harness, { projects: repo });

  expect(await screen.findByRole("alert")).toHaveTextContent(
    "Update amber-helper to a version that supports project icons.",
  );
  expect(screen.getByRole("button", { name: "Change icon" })).toBeDisabled();
});

it("shows a structured save error and allows choosing another image", async () => {
  const { repo, setProjectIcon } = makeProjectsRepo();
  setProjectIcon.mockRejectedValueOnce({ code: -32603, message: "Invalid PNG image" });
  initializeStatefulModule(vi.fn().mockResolvedValue({ name: "image.png", data: "invalid" }));
  render(Harness, { projects: repo });

  const changeIcon = screen.getByRole("button", { name: "Change icon" });
  await fireEvent.click(changeIcon);
  expect(await screen.findByRole("alert")).toHaveTextContent("Invalid PNG image");
  expect(changeIcon).toBeEnabled();
});

const rootProject: ACPNavProject = {
  path: PROJECT_PATH,
  name: "Project",
  isWorktree: false,
  collapsed: false,
  displayOrder: 0,
  createdAt: "",
  updatedAt: "",
};
const remoteHost = {
  id: "build",
  name: "Build host",
  transport: "ssh",
  url: "https://build.test",
} as const;

it("opens the requested linked checkout and switches between hosts with the same project path", async () => {
  const local = makeProjectsRepo({ setupScript: "local setup" });
  const remote = makeProjectsRepo({ setupScript: "remote setup" });
  const localProject = { ...rootProject, projectId: "local-project" };
  const remoteProject = { ...rootProject, projectId: "remote-project" };
  const federatedProjects = groupFederatedProjects(
    [localProject],
    [{ host: remoteHost, online: true, state: { projects: [remoteProject], conversations: [] } }],
    [["local-project", "remote-project"]],
  );
  render(Harness, {
    projects: { ...local.repo, projects: [localProject] },
    projectHostId: remoteHost.id,
    remoteProjects: { [remoteHost.id]: remote.repo },
    federatedProjects,
  });

  const script = await screen.findByRole("textbox", { name: "Workspace setup script" });
  await waitFor(() => expect(script).toHaveValue("remote setup"));
  expect(local.getProjectSettings).not.toHaveBeenCalled();
  await fireEvent.input(script, { target: { value: "updated remote setup" } });
  const name = screen.getByRole("textbox", { name: "Project name" });
  await fireEvent.input(name, { target: { value: "Renamed remote project" } });

  await fireEvent.change(screen.getByRole("combobox", { name: "Checkout" }), {
    target: { value: JSON.stringify(["local", PROJECT_PATH]) },
  });
  await waitFor(() =>
    expect(screen.getByRole("textbox", { name: "Workspace setup script" })).toHaveValue(
      "local setup",
    ),
  );
  expect(local.getProjectSettings).toHaveBeenCalledExactlyOnceWith(PROJECT_PATH);
  expect(remote.setProjectSettings).toHaveBeenCalledExactlyOnceWith(
    expect.objectContaining({ path: PROJECT_PATH, setupScript: "updated remote setup" }),
  );
  expect(remote.repo.renameProject).toHaveBeenCalledExactlyOnceWith(
    PROJECT_PATH,
    "Renamed remote project",
  );
  expect(local.setProjectSettings).not.toHaveBeenCalled();
  expect(local.repo.renameProject).not.toHaveBeenCalled();
});

it("lists remote-only roots and opens their settings without a local project", async () => {
  const local = makeProjectsRepo();
  const remote = makeProjectsRepo({ teardownScript: "remote teardown" });
  const federatedProjects = groupFederatedProjects(
    [],
    [{ host: remoteHost, online: true, state: { projects: [rootProject], conversations: [] } }],
  );
  render(Harness, {
    projects: local.repo,
    projectPath: "",
    remoteProjects: { [remoteHost.id]: remote.repo },
    federatedProjects,
  });
  await fireEvent.click(screen.getByRole("button", { name: "Show settings for Project" }));
  await waitFor(() =>
    expect(screen.getByRole("textbox", { name: "Workspace teardown script" })).toHaveValue(
      "remote teardown",
    ),
  );
  expect(local.getProjectSettings).not.toHaveBeenCalled();
});

async function flushTimersAndMicrotasks(ms: number) {
  await vi.advanceTimersByTimeAsync(ms);
}

describe("ProjectSettingsView setup script editing", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("keeps a newline inserted at the top after the debounced auto-save", async () => {
    const { repo, setProjectSettings } = makeProjectsRepo({ setupScript: "pnpm install" });
    render(Harness, { projects: repo, projectPath: PROJECT_PATH });

    const textarea = (await vi.waitFor(() =>
      screen.getByLabelText("Workspace setup script"),
    )) as HTMLTextAreaElement;
    await vi.waitFor(() => expect(textarea.value).toBe("pnpm install"));

    await fireEvent.input(textarea, { target: { value: "\npnpm install" } });
    await flushTimersAndMicrotasks(400);

    expect(setProjectSettings).toHaveBeenCalledWith({
      path: PROJECT_PATH,
      setupScript: "\npnpm install",
      teardownScript: "",
      userPrompt: "",
    });
    // The helper's trimmed echo must not rewrite the textarea mid-edit.
    expect(textarea.value).toBe("\npnpm install");
  });

  it("does not re-save when nothing changed after the save settles", async () => {
    const { repo, setProjectSettings } = makeProjectsRepo({ setupScript: "pnpm install" });
    render(Harness, { projects: repo, projectPath: PROJECT_PATH });

    const textarea = (await vi.waitFor(() =>
      screen.getByLabelText("Workspace setup script"),
    )) as HTMLTextAreaElement;
    await vi.waitFor(() => expect(textarea.value).toBe("pnpm install"));

    await fireEvent.input(textarea, { target: { value: "\npnpm install" } });
    await flushTimersAndMicrotasks(400);
    expect(setProjectSettings).toHaveBeenCalledTimes(1);

    await flushTimersAndMicrotasks(1000);
    expect(setProjectSettings).toHaveBeenCalledTimes(1);
  });

  it("saves a follow-up edit made while a save is in flight", async () => {
    const { repo, setProjectSettings } = makeProjectsRepo({ setupScript: "pnpm install" });
    render(Harness, { projects: repo, projectPath: PROJECT_PATH });

    const textarea = (await vi.waitFor(() =>
      screen.getByLabelText("Workspace setup script"),
    )) as HTMLTextAreaElement;
    await vi.waitFor(() => expect(textarea.value).toBe("pnpm install"));

    await fireEvent.input(textarea, { target: { value: "\npnpm install" } });
    await flushTimersAndMicrotasks(400);
    await fireEvent.input(textarea, { target: { value: "cd ui\npnpm install" } });
    await flushTimersAndMicrotasks(400);

    expect(setProjectSettings).toHaveBeenCalledTimes(2);
    expect(setProjectSettings).toHaveBeenLastCalledWith({
      path: PROJECT_PATH,
      setupScript: "cd ui\npnpm install",
      teardownScript: "",
      userPrompt: "",
    });
    expect(textarea.value).toBe("cd ui\npnpm install");
  });
});
