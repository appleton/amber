import { rpc, type RPCClient } from "../../hostRpc";

export interface DesktopQuotaPopoverContent {
  buckets: {
    label: string;
    remainingPercent: number;
    valueLabel: string;
    resetLabel?: string;
  }[];
  message?: string;
  usageLinkLabel?: string;
}

export interface DesktopQuotaPopoverRequest {
  id: string;
  anchor: { x: number; y: number; width: number; height: number };
  content: DesktopQuotaPopoverContent;
}

type DesktopQuotaPopoverRPC = RPCClient & {
  showDesktopQuotaPopover(request: DesktopQuotaPopoverRequest): Promise<boolean>;
  updateDesktopQuotaPopover(id: string, content: DesktopQuotaPopoverContent): Promise<void>;
  closeDesktopQuotaPopover(id: string): Promise<void>;
};

export function showDesktopQuotaPopover(
  request: DesktopQuotaPopoverRequest,
  client = rpc,
): Promise<boolean> {
  return (client as DesktopQuotaPopoverRPC).showDesktopQuotaPopover(request);
}

export function updateDesktopQuotaPopover(
  id: string,
  content: DesktopQuotaPopoverContent,
  client = rpc,
): Promise<void> {
  return (client as DesktopQuotaPopoverRPC).updateDesktopQuotaPopover(id, content);
}

export function closeDesktopQuotaPopover(id: string, client = rpc): Promise<void> {
  return (client as DesktopQuotaPopoverRPC).closeDesktopQuotaPopover(id);
}
