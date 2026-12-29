import { amberAcpNavCreateChat } from "@amber/helperapi";

export async function createACPChatWorkingDirectory(
  sessionId: string,
  createChat = amberAcpNavCreateChat,
): Promise<string> {
  const result = await createChat({ sessionId });
  return result.path;
}
