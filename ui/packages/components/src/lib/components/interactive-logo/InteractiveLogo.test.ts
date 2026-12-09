import { render } from "@testing-library/svelte";
import { expect, it, vi } from "vitest";
import InteractiveLogo from "./InteractiveLogo.svelte";
import { attachViewportLogoTilt } from "./logoTilt.js";

vi.mock("./logoTilt.js", () => ({ attachViewportLogoTilt: vi.fn() }));

it("shows the decorative Amber artwork and detaches the tilt handler on unmount", () => {
  const detach = vi.fn();
  vi.mocked(attachViewportLogoTilt).mockReturnValue(detach);

  const { container, unmount } = render(InteractiveLogo);

  const image = container.querySelector("img");
  expect(image).toHaveAttribute("src", expect.stringContaining("amber.png"));
  expect(image).toHaveAttribute("alt", "");
  expect(attachViewportLogoTilt).toHaveBeenCalledOnce();

  unmount();
  expect(detach).toHaveBeenCalledOnce();
});
