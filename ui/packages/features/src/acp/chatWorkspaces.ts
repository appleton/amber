import { camberAcpNavCreateChat } from "@camber/helperapi";

export async function createACPChatWorkingDirectory(
  sessionId: string,
  createChat = camberAcpNavCreateChat,
): Promise<string> {
  const result = await createChat({ sessionId });
  return result.path;
}
