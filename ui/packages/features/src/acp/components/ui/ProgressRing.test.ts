import { render, screen } from "@testing-library/svelte";
import { expect, it } from "vitest";
import ProgressRing from "./ProgressRing.svelte";

it("identifies the current activity when used as a status indicator", () => {
  render(ProgressRing, { props: { label: "Conversation responding" } });
  expect(screen.getByRole("img", { name: "Conversation responding" })).toBeVisible();
});

it("stays decorative when the surrounding control already describes the activity", () => {
  const { container } = render(ProgressRing);
  expect(container.querySelector("svg")).toHaveAttribute("aria-hidden", "true");
  expect(screen.queryByRole("img")).toBeNull();
});
