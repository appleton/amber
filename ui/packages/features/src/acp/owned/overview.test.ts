import { initializeStatefulModule } from "@camber/helperapi";
import type {
  ConversationOverviewResult,
  ConversationOverviewSummary,
  ConversationPendingApproval,
  ConversationRespond,
} from "@camber/helperapi/schemas";
import { describe, expect, it, vi } from "vitest";
import { ElicitationRepository } from "../../elicitation/ElicitationRepository.svelte";
import { ACPConversationRepositoryWriter } from "../features/ConversationRepository.svelte";
import { ACPConversationStatusRepositoryWriter } from "../features/ConversationStatusRepository.svelte";
import { NotificationRepositoryWriter } from "../features/NotificationRepository.svelte";
import { OwnedPermissionCoordinator } from "../features/PermissionCoordinator";
import { ACP_SESSION_CLOSE_EVENT, type ACPNavConversation } from "../navTypes";
import { OwnedOverview } from "./overview";

const agentServer = "agent-a";

const summary = (id: string, unreadThrough = 0): ConversationOverviewSummary => ({
  conversationId: id,
  agentServer,
  title: id,
  binding: {
    legId: `leg-${id}`,
    agentServer,
    sessionId: `session-${id}`,
    cwd: "/workspace",
    workingDirectories: ["/workspace"],
  },
  draft: false,
  readOnly: false,
  liveStatus: "idle",
  unreadThrough,
});

const permission = (conversationId: string, requestSeq: number): ConversationPendingApproval => ({
  conversationId,
  requestSeq,
  generation: String(requestSeq),
  approval: {
    agentServer,
    sessionId: `session-${conversationId}`,
    kind: "permission",
    id: "reused-id",
    permission: {
      toolCall: { toolCallId: "reused-id", kind: "read" },
      options: [{ optionId: "once", name: "Allow once", kind: "allow_once" }],
    },
  },
});

const form = (requestSeq: number): ConversationPendingApproval => ({
  ...permission("form", requestSeq),
  approval: {
    agentServer,
    sessionId: "session-form",
    kind: "elicitation",
    id: "reused-id",
    elicitation: {
      mode: "form",
      elicitationId: "reused-id",
      message: "Enter a value",
      requestedSchema: { type: "object", properties: { name: { type: "string" } } },
    },
  },
});

const page = (revision: number): ConversationOverviewResult => ({
  revision,
  summaries: [],
  agentStates: [],
  pending: [],
});

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (error: Error) => void;
  const promise = new Promise<T>((yes, no) => {
    resolve = yes;
    reject = no;
  });
  return { promise, resolve, reject };
}

function fakeHelper(initial: ConversationOverviewResult) {
  let snapshot = initial;
  const subscribers = new Set<(change: { revision: number }) => void>();
  const ack = { commandId: "ack", seq: 99 };
  const rpc = {
    read: vi.fn(async () => snapshot),
    markRead: vi.fn(async (_params: { conversationId: string; throughSeq: number }) => ack),
    respond: vi.fn(async (_params: ConversationRespond) => ack),
  };
  const subscribe = (cb: (change: { revision: number }) => void) => {
    subscribers.add(cb);
    return () => subscribers.delete(cb);
  };
  const publish = (next: ConversationOverviewResult) => {
    snapshot = next;
    for (const cb of subscribers) cb({ revision: next.revision });
  };
  return { rpc, publish, subscribe, subscribers };
}

describe("owned overview", () => {
  it("subscribes before paging and restarts a stale revision without publishing partial data", async () => {
    const stale = { code: -32040, data: { reason: "STALE_REVISION" } };
    const read = vi
      .fn()
      .mockResolvedValueOnce({ ...page(1), summaries: [summary("old")], nextCursor: "1:old" })
      .mockRejectedValueOnce(stale)
      .mockResolvedValueOnce({ ...page(2), summaries: [summary("new")], nextCursor: "2:new" })
      .mockResolvedValueOnce({ ...page(2), pending: [permission("new", 3)] });
    const helper = fakeHelper(page(0));
    const overview = new OwnedOverview({ ...helper.rpc, read });
    const apply = vi.fn();
    const subscribe = vi.fn(helper.subscribe);
    const stop = overview.start(subscribe, apply);
    await overview.refresh();

    expect(subscribe.mock.invocationCallOrder[0]).toBeLessThan(read.mock.invocationCallOrder[0]!);
    expect(read.mock.calls).toEqual([[{}], [{ cursor: "1:old" }], [{}], [{ cursor: "2:new" }]]);
    expect(apply).toHaveBeenCalledExactlyOnceWith(
      { ...page(2), summaries: [summary("new")], pending: [permission("new", 3)] },
      false,
    );
    stop();
    expect(helper.subscribers.size).toBe(0);
  });

  it("drops a page overtaken by invalidation and retires old connection reads", async () => {
    const first = deferred<ConversationOverviewResult>();
    const stale = deferred<ConversationOverviewResult>();
    const helper = fakeHelper(page(2));
    helper.rpc.read.mockReturnValueOnce(first.promise).mockReturnValueOnce(stale.promise);
    const overview = new OwnedOverview(helper.rpc);
    const apply = vi.fn();
    const stop = overview.start(helper.subscribe, apply);
    const oldRead = overview.refresh();

    helper.publish(page(2));
    first.resolve({ ...page(1), nextCursor: "1:old" });
    await vi.waitFor(() => expect(helper.rpc.read).toHaveBeenCalledTimes(2));
    overview.reconnect();
    await overview.refresh();
    stale.resolve(page(1));
    await oldRead;
    expect(apply.mock.calls).toEqual([[page(2), false]]);
    stop();
  });

  it("revalidates a painted view only while a newer overview is in flight", async () => {
    const helper = fakeHelper(page(1));
    const overview = new OwnedOverview(helper.rpc);
    const stop = overview.start(helper.subscribe, vi.fn());
    await overview.refresh();
    const next = deferred<ConversationOverviewResult>();
    helper.rpc.read.mockReturnValueOnce(next.promise);
    helper.publish(page(2));
    expect(overview.currentSnapshot).toBeUndefined();
    expect(overview.revalidatingSnapshot).toBe(true);
    next.resolve(page(2));
    await overview.refresh();
    expect(overview.currentSnapshot?.revision).toBe(2);
    expect(overview.revalidatingSnapshot).toBe(false);
    stop();
  });

  it("coalesces two focused panes' reads by conversation and completion sequence", async () => {
    const draft = {
      ...summary("draft"),
      agentServer: "draft-agent",
      binding: undefined,
      draft: true,
      liveStatus: "running",
    } as const;
    const initial = { ...page(2), summaries: [summary("left", 10), summary("right", 20), draft] };
    const helper = fakeHelper(initial);
    const read = deferred<{ commandId: string; seq: number }>();
    helper.rpc.markRead.mockReturnValue(read.promise);
    const overview = new OwnedOverview(helper.rpc);
    const status = new ACPConversationStatusRepositoryWriter(undefined, overview);
    const stop = overview.start(helper.subscribe, (snapshot, live) =>
      status.syncOwnedOverview(snapshot, live),
    );
    await overview.refresh();
    expect(status.hasWorkingConversationForAgent("draft-agent")).toBe(true);
    const focus = (id: string) => {
      if (status.getConversationStatus(`session-${id}`, agentServer).unread) {
        status.clearUnread(`session-${id}`, agentServer);
      }
    };
    focus("left");
    focus("left");
    focus("right");
    expect(helper.rpc.markRead.mock.calls.map(([p]) => [p.conversationId, p.throughSeq])).toEqual([
      ["left", 10],
      ["right", 20],
    ]);
    helper.publish({ ...page(3), summaries: [summary("left", 11), summary("right")] });
    await overview.refresh();
    focus("left");
    expect(helper.rpc.markRead).toHaveBeenLastCalledWith(
      expect.objectContaining({ conversationId: "left", throughSeq: 11 }),
    );
    read.resolve({ commandId: "ack", seq: 21 });
    stop();
  });

  it("allows the phone to answer a held card before either surface opens the chat", async () => {
    const card = permission("cold", 4);
    const waiting = { ...summary("cold"), liveStatus: "running" } as const;
    const helper = fakeHelper({ ...page(1), summaries: [waiting], pending: [card] });
    const desktop = new OwnedOverview(helper.rpc);
    const phone = new OwnedOverview(helper.rpc);
    const desktopPermissions = new OwnedPermissionCoordinator(desktop);
    const phonePermissions = new OwnedPermissionCoordinator(phone);
    const status = new ACPConversationStatusRepositoryWriter(undefined, desktop);
    const stopDesktop = desktop.start(helper.subscribe, (snapshot, live) => {
      desktopPermissions.reconcile(snapshot.pending);
      status.syncOwnedOverview(snapshot, live);
    });
    const stopPhone = phone.start(helper.subscribe, (snapshot) =>
      phonePermissions.reconcile(snapshot.pending),
    );
    await Promise.all([desktop.refresh(), phone.refresh()]);
    const [held] = phonePermissions.pendingApprovals;
    expect(held).toBeDefined();
    expect(status.getConversationStatus("session-cold", agentServer)).toEqual({
      working: true,
      waitingForUser: true,
      unread: false,
    });
    const replacement = permission("cold", 6);
    const delayed = deferred<{ commandId: string; seq: number }>();
    helper.rpc.respond.mockReturnValueOnce(delayed.promise);
    phonePermissions.selectPermissionOption(held!.id, "once", ["allow /workspace"]);
    expect(phonePermissions.pendingApprovals).toEqual([]);
    expect(helper.rpc.respond).toHaveBeenCalledExactlyOnceWith({
      conversationId: "cold",
      requestSeq: 4,
      commandId: expect.any(String),
      answer: {
        agentServer,
        sessionId: "session-cold",
        kind: "permission",
        id: "reused-id",
        optionId: "once",
        overrideRules: ["allow /workspace"],
      },
    });
    helper.publish({ ...page(2), summaries: [waiting], pending: [replacement] });
    await Promise.all([desktop.refresh(), phone.refresh()]);
    delayed.reject(
      Object.assign(new Error("already resolved"), {
        code: -32040,
        data: { reason: "ALREADY_RESOLVED" },
      }),
    );
    await delayed.promise.catch(() => {});
    await phone.refresh();
    phonePermissions.selectPermissionOption(held!.id, "once");
    expect(helper.rpc.respond).toHaveBeenCalledTimes(1);
    expect(desktopPermissions.pendingApprovals).toEqual(phonePermissions.pendingApprovals);
    const current = phonePermissions.pendingApprovals[0]!;
    expect(current.id).not.toBe(held!.id);
    helper.rpc.respond.mockImplementationOnce(async () => {
      helper.publish({ ...page(3), summaries: [waiting] });
      return { commandId: "phone", seq: 7 };
    });
    phonePermissions.selectPermissionOption(current.id, "once");
    await Promise.all([desktop.refresh(), phone.refresh()]);
    expect(helper.rpc.respond).toHaveBeenLastCalledWith(
      expect.objectContaining({ conversationId: "cold", requestSeq: 6 }),
    );
    expect(desktopPermissions.pendingApprovals).toEqual([]);
    expect(phonePermissions.pendingApprovals).toEqual([]);
    expect(status.getConversationStatus("session-cold", agentServer).waitingForUser).toBe(false);
    stopPhone();
    stopDesktop();
  });

  it.each(["invalid", "rejected"])(
    "restores a hidden approval on %s reply failure",
    async (message) => {
      const card = permission("open", 2),
        helper = fakeHelper({ ...page(1), pending: [card] });
      const overview = new OwnedOverview(helper.rpc),
        permissions = new OwnedPermissionCoordinator(overview);
      const stop = overview.start(helper.subscribe, (s) => permissions.reconcile(s.pending));
      await overview.refresh();
      const original = permissions.pendingApprovals[0]!;
      const failed = deferred<{ commandId: string; seq: number }>();
      helper.rpc.respond.mockReturnValueOnce(failed.promise);
      permissions.selectPermissionOption(original.id, "once");
      expect(permissions.pendingApprovals).toEqual([]);
      failed.reject(new Error(message));
      await vi.waitFor(() => expect(permissions.pendingApprovals[0]).toBe(original));
      stop();
    },
  );

  it("clears only same-group unread descendants that are not waiting for the user", async () => {
    const helper = fakeHelper({
      ...page(1),
      summaries: [summary("root"), summary("child", 3), summary("waiting", 5), summary("other", 4)],
      pending: [permission("waiting", 6)],
    });
    const overview = new OwnedOverview(helper.rpc);
    const status = new ACPConversationStatusRepositoryWriter(undefined, overview);
    const stop = overview.start(helper.subscribe, (snapshot, live) =>
      status.syncOwnedOverview(snapshot, live),
    );
    await overview.refresh();
    status.clearDescendantUnread(
      "root",
      ["root", "child", "waiting", "other"].map((id) => ({
        id,
        parentId: id === "root" ? undefined : "root",
        cwd: id === "other" ? "/another-worktree" : "/workspace",
        sessionId: `session-${id}`,
        agentServer,
      })),
    );
    expect(helper.rpc.markRead).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({ conversationId: "child", throughSeq: 3 }),
    );
    stop();
  });

  it("keeps form drafts across a failed reply and discards them when the generation changes", async () => {
    const helper = fakeHelper({ ...page(1), pending: [form(5)] });
    const overview = new OwnedOverview(helper.rpc);
    const forms = new ElicitationRepository();
    const stop = overview.start(helper.subscribe, (snapshot) =>
      forms.reconcileOwnedApprovals(snapshot.pending, overview),
    );
    await overview.refresh();
    expect(forms.firstPendingForChat("session-other", agentServer)).toBeUndefined();
    const card = forms.firstPendingForChat("session-form", agentServer)!;
    forms.rememberAnswer(card.elicitationId, "name", "draft");
    helper.rpc.respond.mockRejectedValueOnce(new Error("offline"));
    forms.accept(card.elicitationId, { name: "draft" });
    expect(forms.isElicitationPending(card.elicitationId)).toBe(false);
    await vi.waitFor(() => expect(forms.isElicitationPending(card.elicitationId)).toBe(true));
    expect(forms.draftFor(card.elicitationId)).toEqual({ name: "draft" });
    expect(helper.rpc.respond).toHaveBeenCalledExactlyOnceWith({
      conversationId: "form",
      requestSeq: 5,
      commandId: expect.any(String),
      answer: {
        agentServer,
        sessionId: "session-form",
        kind: "elicitation",
        id: "reused-id",
        action: "accept",
        content: { name: "draft" },
      },
    });
    helper.publish({ ...page(2), pending: [form(7)] });
    await overview.refresh();
    const replacement = forms.firstPendingForChat("session-form", agentServer)!;
    expect(replacement.elicitationId).not.toBe(card.elicitationId);
    expect(forms.draftFor(card.elicitationId)).toBeUndefined();
    forms.decline(card.elicitationId);
    forms.decline(replacement.elicitationId);
    expect(helper.rpc.respond).toHaveBeenCalledTimes(2);
    expect(helper.rpc.respond).toHaveBeenLastCalledWith(
      expect.objectContaining({
        requestSeq: 7,
        answer: expect.objectContaining({ action: "decline", id: "reused-id" }),
      }),
    );
    stop();
  });

  it("suppresses bootstrap and reconnect alerts and retires permission checks for replaced cards", async () => {
    const baseline = { ...page(1), summaries: [summary("cold", 2)] };
    const helper = fakeHelper(baseline);
    const permissionCheck = deferred<boolean>();
    const currentCheck = deferred<boolean>();
    const send = vi.fn();
    const ensurePermission = vi
      .fn<() => Promise<boolean>>()
      .mockReturnValueOnce(permissionCheck.promise)
      .mockReturnValueOnce(currentCheck.promise);
    const goToSession = vi.fn();
    const notification = new NotificationRepositoryWriter(
      goToSession,
      () => "Agent",
      () => true,
      () => false,
      { isSupported: () => true, ensurePermission, send },
    );
    const overview = new OwnedOverview(helper.rpc);
    const status = new ACPConversationStatusRepositoryWriter(notification, overview);
    const stop = overview.start(helper.subscribe, (snapshot, live) =>
      status.syncOwnedOverview(snapshot, live),
    );
    await overview.refresh();
    expect(ensurePermission).not.toHaveBeenCalled();

    helper.publish({ ...page(2), summaries: [summary("cold")], pending: [permission("cold", 3)] });
    await overview.refresh();
    helper.publish({ ...page(3), summaries: [summary("cold")], pending: [permission("cold", 4)] });
    await overview.refresh();
    expect(ensurePermission).toHaveBeenCalledTimes(2);
    permissionCheck.resolve(true);
    await permissionCheck.promise;
    expect(send).not.toHaveBeenCalled();
    currentCheck.resolve(true);
    await currentCheck.promise;
    await vi.waitFor(() =>
      expect(send).toHaveBeenCalledExactlyOnceWith(
        expect.objectContaining({
          title: "Agent",
          body: "Approval needed to read file",
        }),
      ),
    );
    send.mock.calls[0]?.[0].onClick();
    expect(goToSession).toHaveBeenCalledExactlyOnceWith(agentServer, "session-cold");

    overview.disconnect();
    helper.publish({ ...page(4), summaries: [summary("cold", 6)] });
    overview.reconnect();
    await overview.refresh();
    expect(status.getConversationStatus("session-cold", agentServer).unread).toBe(true);
    expect(ensurePermission).toHaveBeenCalledTimes(2);
    stop();
  });
});

describe("owned navigation", () => {
  it("persists a new draft on the existing creation trigger through open", async () => {
    const opening = deferred<unknown>();
    const jsonrpcCall = vi
      .fn()
      .mockReturnValueOnce(opening.promise)
      .mockResolvedValueOnce({ projects: [], conversations: [] });
    initializeStatefulModule({ jsonrpcCall, jsonrpcNotify: vi.fn() });
    const repository = new ACPConversationRepositoryWriter({
      snapshot: page(1),
      refresh: vi.fn(async () => {}),
    });
    const created = repository.createPendingConversation("/workspace", "/workspace", agentServer);
    const draft = repository.sessions[0]!;
    expect(draft.sessionId).toBeNull();
    expect(jsonrpcCall).toHaveBeenCalledExactlyOnceWith("camber/conversation/open", {
      conversationId: draft.id,
      intent: "draft",
      cwd: "/workspace",
      workspace: "/workspace",
      agentServer,
      workingDirectories: ["/workspace"],
    });
    opening.resolve({});
    expect((await created).id).toBe(draft.id);
    expect(jsonrpcCall.mock.calls.map(([method]) => method)).toEqual([
      "camber/conversation/open",
      "camber/acpNav/list",
    ]);
  });

  it("routes rename, archive cascade, restore and delete through typed commands", async () => {
    const row = (id: string, parentId?: string, cwd = "/workspace"): ACPNavConversation => ({
      id,
      parentId,
      workspacePath: cwd,
      cwd,
      agentServer,
      sessionId: `session-${id}`,
      active: true,
      archived: false,
      workingDirectories: [cwd],
    });
    const parent = row("parent");
    const child = row("child", "parent");
    const independent = row("other", "parent", "/another-worktree");
    let rows = [parent, child, independent];
    const jsonrpcCall = vi.fn(async (method: string, params: unknown) => {
      switch (method) {
        case "camber/acpNav/list":
          return { projects: [], conversations: rows };
        case "camber/conversation/rename":
          rows = [{ ...parent, nickname: "New name" }, child, independent];
          return {};
        case "camber/conversation/manage": {
          const { action, conversationId } = params as { action: string; conversationId: string };
          if (action === "delete") rows = rows.filter(({ id }) => id !== conversationId);
          else
            rows = rows.map((entry) => {
              if (entry.id === conversationId || (action === "archive" && entry.id === child.id)) {
                return { ...entry, archived: action === "archive", active: action === "restore" };
              }
              return entry;
            });
          return {};
        }
        default:
          throw new Error(`Unexpected call ${method}`);
      }
    });
    initializeStatefulModule({ jsonrpcCall, jsonrpcNotify: vi.fn() });
    const repository = new ACPConversationRepositoryWriter({
      snapshot: { ...page(1), summaries: [summary("parent"), summary("child"), summary("other")] },
      refresh: vi.fn(async () => {}),
    });
    await repository.refresh();
    const closed = vi.fn();
    repository.emitter.addEventListener(ACP_SESSION_CLOSE_EVENT, closed);
    expect((await repository.renameConversation("parent", " New name "))?.nickname).toBe(
      "New name",
    );
    const restore = repository.sessions.find(({ id }) => id === "parent")!;
    expect(
      await repository.archiveSession(parent.cwd, "session-parent", agentServer, "parent"),
    ).toEqual(["parent", "child"]);
    expect(repository.sessions.map(({ id }) => id)).toEqual(["other"]);
    expect(closed.mock.calls.map(([event]) => event.detail.conversationId)).toEqual([
      "parent",
      "child",
    ]);
    expect((await repository.restoreConversation(parent.cwd, restore))?.id).toBe("parent");
    await repository.deleteSession("session-parent", agentServer);
    expect(repository.sessions.map(({ id }) => id)).toEqual(["other"]);
    const writes = jsonrpcCall.mock.calls.filter(([method]) => method !== "camber/acpNav/list");
    expect(writes).toEqual([
      ["camber/conversation/rename", expect.objectContaining({ title: "New name" })],
      ...["archive", "restore", "delete"].map((action) => [
        "camber/conversation/manage",
        expect.objectContaining({ action }),
      ]),
    ]);
    for (const [, params] of writes) {
      expect(params).toEqual(
        expect.objectContaining({
          commandId: expect.any(String),
          conversationId: "parent",
          expectedBinding: { legId: "leg-parent", sessionId: "session-parent", agentServer },
        }),
      );
    }
  });

  it("removes exactly the acknowledged cascade even when the follow-up nav read fails", async () => {
    const root: ACPNavConversation = {
      id: "root",
      sessionId: "session-root",
      agentServer,
      workspacePath: "/workspace",
      cwd: "/workspace",
      active: true,
      archived: false,
      workingDirectories: ["/workspace"],
    };
    const child = { ...root, id: "child", sessionId: "session-child", parentId: "root" };
    const other = { ...root, id: "other", sessionId: "session-other" };
    const state = { projects: [], conversations: [root, child, other] };
    const jsonrpcCall = vi
      .fn()
      .mockResolvedValueOnce(state)
      .mockResolvedValueOnce({ commandId: "archive", seq: 5, archivedIds: ["root", "child"] })
      .mockRejectedValueOnce(new Error("offline"));
    initializeStatefulModule({ jsonrpcCall, jsonrpcNotify: vi.fn() });
    const repository = new ACPConversationRepositoryWriter({
      snapshot: { ...page(1), summaries: [summary("root")] },
      refresh: vi.fn(async () => {}),
    });
    repository.replaceConversations(state.conversations);
    const closed = vi.fn();
    repository.emitter.addEventListener(ACP_SESSION_CLOSE_EVENT, closed);

    expect(await repository.archiveSession(root.cwd, "session-root", agentServer, "root")).toEqual([
      "root",
      "child",
    ]);
    expect(repository.sessions.map((row) => row.id)).toEqual(["other"]);
    expect(closed.mock.calls.map(([event]) => event.detail.conversationId)).toEqual([
      "root",
      "child",
    ]);
  });
});

it("skips remaining pages and subscribers for an unchanged poll", async () => {
  const helper = fakeHelper(page(4));
  const apply = vi.fn();
  const overview = new OwnedOverview(helper.rpc);
  const stop = overview.start(helper.subscribe, apply);
  await overview.refresh();
  helper.rpc.read.mockResolvedValueOnce({ ...page(4), nextCursor: "more" });
  await overview.refresh();
  expect(helper.rpc.read).toHaveBeenCalledTimes(2);
  expect(apply).toHaveBeenCalledTimes(1);
  stop();
});
