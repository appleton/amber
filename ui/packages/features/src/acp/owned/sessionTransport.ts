import type { ContentBlock } from "@agentclientprotocol/sdk";
import * as helper from "@camber/helperapi";
import type {
  ConversationContentBlock,
  ConversationPayloadReference,
} from "@camber/helperapi/schemas";
import type { Assistant } from "@camber/rpc/assistant";
import { get } from "svelte/store";
import { appState } from "../hostAdapter";
import { isRecord, ownedErrorReason } from "./wire";

export const sessionMethods = {
  readTurns: helper.camberConversationReadTurns,
  open: helper.camberConversationOpen,
  subscribeV2: helper.camberConversationSubscribeV2,
  activateSubscription: helper.camberConversationActivateSubscription,
  unsubscribe: helper.camberConversationUnsubscribe,
  setPresence: helper.camberConversationSetPresence,
  sendBlocks: helper.camberConversationSendBlocks,
  updateQueue: helper.camberConversationUpdateQueue,
  retry: helper.camberConversationRetry,
  cancelTurn: helper.camberConversationCancelTurn,
  configure: helper.camberConversationConfigure,
  goalAction: helper.camberConversationGoalAction,
  stageHandoff: helper.camberConversationStageHandoff,
  readPayload: helper.camberConversationReadPayload,
  beginUpload: helper.camberConversationBeginUpload,
  writeUpload: helper.camberConversationWriteUpload,
  finishUpload: helper.camberConversationFinishUpload,
};

export interface SessionTransport {
  readonly batchDelivery?: boolean;
  turnPaging?: boolean;
  packedTail?: boolean;
  boundedTail?: boolean;
  readonly storeId: string;
  methods: typeof sessionMethods;
  onAppend(listener: Assistant["conversationDidAppend"]): () => void;
  onReconnect(listener: (subscriptionId?: string) => void): () => void;
  onDisconnect?(listener: () => void): () => void;
}
const CHUNK_SIZE = 256 * 1024;

async function sha256(bytes: Uint8Array<ArrayBuffer>): Promise<string> {
  const hash = new Uint8Array(await crypto.subtle.digest("SHA-256", bytes));
  return Array.from(hash, (byte) => byte.toString(16).padStart(2, "0")).join("");
}

export class PayloadReadError extends Error {}

export async function hydratePayload(
  port: SessionTransport,
  conversationId: string,
  eventSeq: number,
  ref: ConversationPayloadReference,
): Promise<unknown> {
  if (
    !Number.isSafeInteger(ref.size) ||
    ref.size <= 0 ||
    ref.size > 256 * 1024 * 1024 ||
    !/^[a-f0-9]{64}$/.test(ref.digest)
  )
    throw new Error("Invalid payload reference");
  const bytes = new Uint8Array(ref.size);
  for (let offset = 0; offset < bytes.length; ) {
    const length = Math.min(CHUNK_SIZE, bytes.length - offset);
    const page = await port.methods
      .readPayload({ conversationId, eventSeq, offset, length })
      .catch((error) => {
        if (
          ownedErrorReason(error) === "NOT_FOUND" ||
          (isRecord(error) &&
            (error.code === -32602 || error.message === "owned payload is missing or corrupt"))
        )
          throw error;
        throw new PayloadReadError(error instanceof Error ? error.message : String(error), {
          cause: error,
        });
      });
    const chunk = atob(page.bytes);
    if (chunk.length !== length || page.total !== ref.size || page.digest !== ref.digest)
      throw new Error("Inconsistent payload page");
    for (let i = 0; i < length; i++) bytes[offset + i] = chunk.charCodeAt(i);
    offset += length;
  }
  if ((await sha256(bytes)) !== ref.digest) throw new Error("Payload digest mismatch");
  return JSON.parse(new TextDecoder("utf-8", { fatal: true }).decode(bytes));
}

export async function prepareContent(
  port: SessionTransport,
  conversationId: string,
  content: ContentBlock[],
) {
  const bytes = new TextEncoder().encode(JSON.stringify(content));
  const remoteAttachment =
    get(appState).environment.isRemote &&
    content.some(
      (block) => block.type === "image" || block.type === "resource" || block.type === "audio",
    );
  if (!remoteAttachment && bytes.length <= CHUNK_SIZE)
    return { content: content as ConversationContentBlock[] };
  const digest = await sha256(bytes);
  const uploadId = crypto.randomUUID();
  await port.methods.beginUpload({ conversationId, uploadId, digest, size: bytes.length });
  for (let offset = 0; offset < bytes.length; offset += CHUNK_SIZE) {
    const chunk = bytes.subarray(offset, offset + CHUNK_SIZE);
    let binary = "";
    for (const byte of chunk) binary += String.fromCharCode(byte);
    await port.methods.writeUpload({ conversationId, uploadId, offset, bytes: btoa(binary) });
  }
  const { handle } = await port.methods.finishUpload({ conversationId, uploadId, digest });
  return { content: [], uploadHandle: handle };
}
