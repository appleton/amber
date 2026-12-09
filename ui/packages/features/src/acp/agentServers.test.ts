import { describe, expect, it } from "vitest";

import {
  DEFAULT_AGENT_SERVER,
  LEGACY_DEFAULT_AGENT_SERVER,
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
    expect(servers).not.toHaveProperty("local");
    expect(servers.echo).toEqual({
      command: "node",
      args: ["echo-acp.mjs"],
    });
  });

  it("drops the retired local agent but keeps a custom agent named local", () => {
    expect(resolveAgentServers({ local: { type: "local" } as never })).not.toHaveProperty("local");
    expect(resolveAgentServers({ local: {} })).not.toHaveProperty("local");
    expect(resolveAgentServers({ local: { command: "{{$SELF}}", binary: {} } })).not.toHaveProperty(
      "local",
    );
    expect(resolveAgentServers({ local: { command: "my-agent" } }).local).toEqual({
      command: "my-agent",
    });
    expect(resolveAgentServers({ local: { type: "registry", binary: {} } })).toHaveProperty(
      "local",
    );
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
});
