import { expect, it, vi } from "vitest";
import * as api from "../index";

it("routes concurrent helper requests by their originating host, including reentrant local requests", async () => {
  const local = { jsonrpcCall: vi.fn(async () => ({})), jsonrpcNotify: vi.fn() };
  api.initializeStatefulModule(local);
  const a = {
    jsonrpcCall: vi.fn(async () => {
      await api.camberAcpNavList({});
      return { projects: [] };
    }),
    jsonrpcNotify: vi.fn(),
  };
  const b = { jsonrpcCall: vi.fn(async () => ({})), jsonrpcNotify: vi.fn() };
  const first = api.bindMethods(a, api);
  const second = api.bindMethods(b, api);
  await Promise.all([
    first.camberAcpNavList({}),
    second.camberGithubAuthStatus(),
    api.camberGithubAuthStatus(),
  ]);
  expect(a.jsonrpcCall).toHaveBeenCalledExactlyOnceWith("camber/acpNav/list", {});
  expect(b.jsonrpcCall).toHaveBeenCalledExactlyOnceWith("camber/github/authStatus", {});
  expect(local.jsonrpcCall.mock.calls).toEqual([
    ["camber/acpNav/list", {}],
    ["camber/github/authStatus", {}],
  ]);
});

it("every public helper binding dispatches to its client before yielding", async () => {
  const local = { jsonrpcCall: vi.fn(), jsonrpcNotify: vi.fn() };
  api.initializeStatefulModule(local);
  const remote = { jsonrpcCall: vi.fn(), jsonrpcNotify: vi.fn() };
  for (const [name, method] of Object.entries(api.bindMethods(remote, api))) {
    if (!name.startsWith("camber") || typeof method !== "function") continue;
    remote.jsonrpcCall.mockClear();
    remote.jsonrpcNotify.mockClear();
    const reply = (method as (param: object) => Promise<unknown>)({});
    expect(
      remote.jsonrpcCall.mock.calls.length + remote.jsonrpcNotify.mock.calls.length,
      name,
    ).toBe(1);
    await reply;
  }
  expect(local.jsonrpcCall).not.toHaveBeenCalled();
  expect(local.jsonrpcNotify).not.toHaveBeenCalled();
});
