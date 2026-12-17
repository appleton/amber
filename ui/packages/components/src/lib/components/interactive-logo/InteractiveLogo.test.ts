import { render, waitFor } from "@testing-library/svelte";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import InteractiveLogo from "./InteractiveLogo.svelte";
import { loadAmberScene } from "./amberScene.js";
import { attachLogoDrag } from "./logoTilt.js";

vi.mock("./amberScene.js", () => ({ loadAmberScene: vi.fn() }));
vi.mock("./logoTilt.js", () => ({ attachLogoDrag: vi.fn() }));

beforeEach(() => vi.clearAllMocks());
afterEach(() => document.documentElement.classList.remove("vscode-dark", "vscode-light"));

it("loads on first press, applies pending motion and releases the scene on unmount", async () => {
  const detach = vi.fn();
  vi.mocked(attachLogoDrag).mockReturnValue(detach);
  const rotate = vi.fn();
  vi.mocked(loadAmberScene).mockResolvedValue({ rotate, setDark: vi.fn() });
  const { container, unmount } = render(InteractiveLogo);

  expect(container.querySelector("img")).toHaveAttribute("alt", "");
  expect(loadAmberScene).not.toHaveBeenCalled();
  const [handle, drag] = vi.mocked(attachLogoDrag).mock.lastCall!;
  handle.dispatchEvent(new PointerEvent("pointerdown", { button: 0 }));
  drag(0.2, 0.4);
  drag(0.25, 0.5, 0.9);
  await waitFor(() => expect(container.querySelector("img")).toBeNull());
  expect(rotate).toHaveBeenCalledWith(0.25, 0.5, 0.9);
  const [canvas, signal] = vi.mocked(loadAmberScene).mock.lastCall!;
  expect(canvas).toBe(container.querySelector("canvas"));
  unmount();
  expect(signal.aborted).toBe(true);
  expect(detach).toHaveBeenCalledOnce();
});

it("keeps the artwork when the renderer is unavailable", async () => {
  vi.mocked(attachLogoDrag).mockReturnValue(vi.fn());
  vi.mocked(loadAmberScene).mockRejectedValue(new Error("WebGL unavailable"));
  const { container } = render(InteractiveLogo);
  const [handle] = vi.mocked(attachLogoDrag).mock.lastCall!;
  handle.dispatchEvent(new PointerEvent("pointerdown", { button: 0 }));
  await waitFor(() => expect(loadAmberScene).toHaveBeenCalled());
  expect(container.querySelector("img")).toHaveAttribute(
    "src",
    expect.stringContaining("amber.webp"),
  );
});

it("switches the resting artwork and relights the existing scene when appearance changes", async () => {
  document.documentElement.classList.add("vscode-light");
  const setDark = vi.fn();
  vi.mocked(attachLogoDrag).mockReturnValue(vi.fn());
  vi.mocked(loadAmberScene).mockResolvedValue({ rotate: vi.fn(), setDark });
  const { container } = render(InteractiveLogo);
  document.documentElement.classList.replace("vscode-light", "vscode-dark");
  await waitFor(() => expect(container.querySelector("img")?.src).toContain("amber-dark.webp"));
  expect(loadAmberScene).not.toHaveBeenCalled();

  const [handle] = vi.mocked(attachLogoDrag).mock.lastCall!;
  handle.dispatchEvent(new PointerEvent("pointerdown", { button: 0 }));
  await waitFor(() => expect(container.querySelector("img")).toBeNull());
  expect(vi.mocked(loadAmberScene).mock.lastCall?.[2]).toBe(true);
  document.documentElement.classList.replace("vscode-dark", "vscode-light");
  await waitFor(() => expect(setDark).toHaveBeenLastCalledWith(false));
  expect(loadAmberScene).toHaveBeenCalledTimes(1);
});
