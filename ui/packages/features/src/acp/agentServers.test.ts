import { describe, expect, it } from "vitest";

import {
  DEFAULT_AGENT_SERVER,
  LEGACY_DEFAULT_AGENT_SERVER,
  LOCAL_AGENT_SERVER,
  agentServerNames,
  normalizeAgentServerName,
  resolveAgentServers,
} from "./agentServers";

describe("resolveAgentServers", () => {
  it("lists only configured agents", () => {
    const servers = resolveAgentServers({
      echo: {
        command: "node",
        args: ["echo-acp.mjs"],
      },
    });

    expect(servers).not.toHaveProperty(DEFAULT_AGENT_SERVER);
    expect(servers).not.toHaveProperty(LOCAL_AGENT_SERVER);
    expect(servers.echo).toEqual({
      command: "node",
      args: ["echo-acp.mjs"],
    });
  });

  it("preserves configured Amber entries", () => {
    const servers = resolveAgentServers({
      [DEFAULT_AGENT_SERVER]: {
        command: "pool",
        args: ["custom-acp"],
        default_config_options: { mode: "plan" },
      },
      echo: {
        command: "node",
      },
    });

    expect(servers[DEFAULT_AGENT_SERVER]).toEqual({
      command: "pool",
      args: ["custom-acp"],
      default_config_options: { mode: "plan" },
    });
    expect(Object.keys(servers)).toEqual([DEFAULT_AGENT_SERVER, "echo"]);
  });

  it("ignores legacy self placeholders", () => {
    for (const command of ["{{SELF}}", "{{$SELF}}"]) {
      const servers = resolveAgentServers({
        [DEFAULT_AGENT_SERVER]: {
          command,
          args: ["acp"],
          default_config_options: { mode: "plan" },
        },
      });

      expect(servers).not.toHaveProperty(DEFAULT_AGENT_SERVER);
    }
  });

  it("treats legacy default as an alias for Amber", () => {
    const servers = resolveAgentServers({
      [LEGACY_DEFAULT_AGENT_SERVER]: {
        command: "pool",
        args: ["custom-acp"],
      },
    });

    expect(Object.keys(servers)).toEqual([DEFAULT_AGENT_SERVER]);
    expect(normalizeAgentServerName(LEGACY_DEFAULT_AGENT_SERVER)).toBe(DEFAULT_AGENT_SERVER);
    expect(agentServerNames({ [LEGACY_DEFAULT_AGENT_SERVER]: { command: "pool" } })).toEqual([
      DEFAULT_AGENT_SERVER,
    ]);
  });

  it("preserves the Desktop-managed local agent when the helper advertises it", () => {
    const servers = resolveAgentServers({
      [LOCAL_AGENT_SERVER]: { type: "local" },
    });

    expect(servers[LOCAL_AGENT_SERVER]).toEqual({
      type: "local",
      command: "",
      args: undefined,
    });
  });
});
