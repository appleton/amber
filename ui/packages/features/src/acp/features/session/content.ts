import type { ContentBlock } from "@agentclientprotocol/sdk";

export function textPromptContent(text: string): ContentBlock[] {
  return [{ type: "text", text }];
}

export function titleFromPrompt(prompt: string, maxLength = 512): string {
  const title = prompt.replace(/\s+/g, " ").trim();
  if (!title) {
    return "Untitled Conversation";
  }
  return title.length > maxLength ? `${title.slice(0, maxLength - 3)}...` : title;
}
