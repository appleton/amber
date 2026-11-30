import type { InitializeResponse } from "@agentclientprotocol/sdk";
import { describe, expect, it } from "vitest";
import { supportsSessionSteering } from "./steering";

describe("ACP session steering", () => {
  it("requires native steering metadata", () => {
    expect(
      supportsSessionSteering({
        protocolVersion: 1,
        agentCapabilities: {},
        authMethods: [],
        _meta: { steering: { supported: true } },
      } as InitializeResponse),
    ).toBe(true);
    expect(
      supportsSessionSteering({
        protocolVersion: 1,
        agentCapabilities: {},
        authMethods: [],
        _meta: { steering: { supported: false } },
      } as InitializeResponse),
    ).toBe(false);
    expect(
      supportsSessionSteering({
        protocolVersion: 1,
        agentCapabilities: {},
        authMethods: [],
      } as InitializeResponse),
    ).toBe(false);
    expect(supportsSessionSteering(null)).toBe(false);
  });
});
