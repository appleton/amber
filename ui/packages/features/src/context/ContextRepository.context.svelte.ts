import { createContext } from "svelte";
import { ContextRepositoryWriter, type ContextRepository } from "./ContextRepository.svelte";

const [getContextRepoContext, setContext] = createContext<ContextRepository>();

function setContextRepoContext(
  repo: ContextRepositoryWriter = new ContextRepositoryWriter(),
): ContextRepositoryWriter {
  setContext(repo.publicAPI());
  return repo;
}

// Each composer owns its attachments. Only editor context follows the workspace.
export function setPromptContextRepo(): ContextRepository {
  return setContextRepoContext(new ContextRepositoryWriter(getContextRepoContext())).publicAPI();
}

function _setContextRepoContextForTests(
  repo: ContextRepositoryWriter = new ContextRepositoryWriter(),
): ContextRepositoryWriter {
  setContext(repo.publicAPI());
  return repo;
}

export { _setContextRepoContextForTests, getContextRepoContext, setContextRepoContext };
