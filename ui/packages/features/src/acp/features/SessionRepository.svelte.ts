import { createContext } from "svelte";
import type { PublicSessionRepository } from "./session/public";

export type ACPSessionRepository = PublicSessionRepository;
export const [getACPContext, setACPRepositoryContext] = createContext<ACPSessionRepository>();
export { setACPRepositoryContext as _setACPContextForTests, getACPContext as getACPSessionRepo };
