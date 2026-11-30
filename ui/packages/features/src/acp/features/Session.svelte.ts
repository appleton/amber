import { ACPSession as LegacySession } from "./session";
import type { PublicSession } from "./session/public";

// The value remains the legacy constructor. Consumers of its type use the shared facade.
export const ACPSession = LegacySession;
export type ACPSession = PublicSession;
export * from "./session";
export type {
  PublicAgentRepository,
  PublicSession,
  PublicSessionRepository,
} from "./session/public";
