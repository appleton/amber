export * from "./gen/api";
export * from "./manualApi";
export { bindMethods } from "./orval/clientHelpers";
import { runtime } from "./orval/clientHelpers";

/**
 * initializeStatefulModule readies the generated helper API methods for use, e.g. `amberHello`
 */
export const initializeStatefulModule = runtime.setImplementation;
