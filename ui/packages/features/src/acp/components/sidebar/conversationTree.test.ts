import { describe, expect, it } from "vitest";
import { collectDescendantIds, type SubAgentCandidate } from "../../conversationDescendants";
import { needsAttention, sliceVisibleSessions } from "./conversationTree";

const node = (id: string, parentId?: string, rootId?: string): SubAgentCandidate => ({
  id,
  parentId,
  rootId,
});
const ids = (items: readonly SubAgentCandidate[]) => items.map((item) => item.id);

describe("sliceVisibleSessions", () => {
  it("keeps flagged sessions past the limit in original order", () => {
    const sessions = ["a", "b", "c", "d", "e"];
    expect(sliceVisibleSessions(sessions, 2, (id) => id === "d")).toEqual(["a", "b", "d"]);
  });
});

it("keeps working, waiting, unread or selected conversations visible", () => {
  expect(needsAttention({})).toBe(false);
  for (const state of [
    { working: true },
    { waitingForUser: true },
    { unread: true },
    { selected: true },
  ]) {
    expect(needsAttention(state)).toBe(true);
  }
});

describe("collectDescendantIds", () => {
  const items = [node("p"), node("m", "p", "p"), node("g", "m", "p"), node("x"), node("y", "x")];

  it("walks parent links transitively, independent of the rendered tree", () => {
    expect(ids(collectDescendantIds(items, "p"))).toEqual(["m", "g"]);
  });

  it("finds grandchildren of a mid-level child", () => {
    expect(ids(collectDescendantIds(items, "m"))).toEqual(["g"]);
  });

  it("returns nothing for leaves and unknown ids", () => {
    expect(collectDescendantIds(items, "g")).toEqual([]);
    expect(collectDescendantIds(items, "nope")).toEqual([]);
  });

  it("is cycle-safe and never returns the root", () => {
    const cyclic = [node("a", "c"), node("b", "a"), node("c", "b"), node("s", "s")];
    expect(ids(collectDescendantIds(cyclic, "a"))).toEqual(["b", "c"]);
    expect(collectDescendantIds(cyclic, "s")).toEqual([]);
  });
});
