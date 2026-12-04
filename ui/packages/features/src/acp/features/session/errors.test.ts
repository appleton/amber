import { describe, expect, it } from "vitest";
import { ACP_AUTH_REQUIRED_ERROR_CODE } from "../../authMethods";
import { ACPError } from "../../errors";
import { isAuthRequiredError } from "./errors";

describe("isAuthRequiredError", () => {
  it("recognizes the protocol auth-required error code", () => {
    expect(
      isAuthRequiredError(
        new ACPError({
          code: ACP_AUTH_REQUIRED_ERROR_CODE,
          message: "Authentication required",
        }),
      ),
    ).toBe(true);
  });

  it("recognizes nested 401 ACP failures from agents", () => {
    expect(
      isAuthRequiredError(
        new ACPError({
          code: -32603,
          message: "Internal error",
          data: {
            error: "starting conversation: API request failed with status 401",
          },
        }),
      ),
    ).toBe(true);
  });

  it("recognizes unauthorized ACP failures", () => {
    expect(
      isAuthRequiredError(
        new ACPError({
          code: -32603,
          message: "Unauthorized",
        }),
      ),
    ).toBe(true);
  });

  it("recognizes 401 Error instances thrown by the ACP SDK", () => {
    expect(
      isAuthRequiredError(
        new Error(
          "Internal error: Failed to authenticate. API Error: 401 Invalid authentication credentials",
        ),
      ),
    ).toBe(true);
  });

  it("recognizes structured authentication_failed errors", () => {
    expect(
      isAuthRequiredError(
        new ACPError({
          code: -32603,
          message: "Internal error",
          data: { errorKind: "authentication_failed" },
        }),
      ),
    ).toBe(true);
  });

  it("recognizes protocol auth_required errors", () => {
    expect(
      isAuthRequiredError(
        new ACPError({
          code: -32603,
          message: "Internal error",
          data: { error: "auth_required" },
        }),
      ),
    ).toBe(true);
  });

  it("recognizes could-not-authenticate errors", () => {
    expect(isAuthRequiredError(new Error("Could not authenticate"))).toBe(true);
  });

  it("does not treat unrelated ACP failures as auth-required", () => {
    expect(
      isAuthRequiredError(
        new ACPError({
          code: -32603,
          message: "Internal error",
          data: {
            error: "model unavailable",
          },
        }),
      ),
    ).toBe(false);
  });

  it("does not mistake MCP connector credentials for agent authentication", () => {
    expect(
      isAuthRequiredError(
        new ACPError({
          code: -32603,
          message:
            "MCP connector credentials were rejected; reconnect the connector in Settings, then retry",
        }),
      ),
    ).toBe(false);
  });
});
