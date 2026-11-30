import { createContext } from "svelte";
import { ElicitationRepository } from "./ElicitationRepository.svelte";

const [getElicitationContext, setContext] = createContext<ElicitationRepository>();

export function setElicitationContext() {
  return setContext(new ElicitationRepository());
}

export { getElicitationContext };
