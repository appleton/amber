import * as api from "@camber/helperapi";
import { describe, expect, it, vi } from "vitest";
import { getInstalledSkills } from "./InstalledSkillsRepository.svelte";

vi.mock("@camber/helperapi", () => ({}));

const installedSkills = getInstalledSkills(api);

describe("InstalledSkillsRepository", () => {
  it("treats a missing helper method as unavailable", async () => {
    await expect(installedSkills.refresh()).resolves.toBeUndefined();
    expect(installedSkills.commands).toEqual([]);
  });
});
