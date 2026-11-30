import type { InitializeResponse } from "@agentclientprotocol/sdk";
import { describe, expect, it } from "vitest";
import { sessionSteeringTransport, supportsSessionSteering } from "./steering";

describe("ACP session steering", () => {
  it("uses the native extension advertised by Codex or Claude", () => {
    const response = {
      protocolVersion: 1,
      agentCapabilities: {},
      authMethods: [],
      _meta: { steering: { supported: true } },
    } as InitializeResponse;

    expect(sessionSteeringTransport(response)).toEqual({ kind: "extension" });
    expect(supportsSessionSteering(response)).toBe(true);
  });

  it("ignores prompt commands when the native extension is unavailable", () => {
    const response = {
      protocolVersion: 1,
      agentCapabilities: {},
      authMethods: [],
    } as InitializeResponse;

    expect(sessionSteeringTransport(response)).toBeNull();
    expect(supportsSessionSteering(response)).toBe(false);
  });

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
