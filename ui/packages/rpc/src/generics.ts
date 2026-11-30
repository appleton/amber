type anyFunction = (...args: any) => any;

/**
 * Client is the interface which should be implemented to respond to messages from the host process
 */
export type Client<T> = {
  [Property in keyof T]: T[Property] extends anyFunction
    ? (
        ...req: Parameters<T[Property]>
      ) => ReturnType<T[Property]> extends Promise<any>
        ? ReturnType<T[Property]>
        : Promise<ReturnType<T[Property]>>
    : never;
};

/**
 * Messages is the list of RPC messages that can be sent by the Client
 */
export type Messages<T> = {
  [Command in keyof T]: T[Command] extends anyFunction
    ? {
        command: Command;
        payload: Parameters<T[Command]>;
        requestId: string;
      }
    : never;
};

// TODO: discriminate by specific error codes
export type RPCError = { message: string } | ({ message: string } & { code: number; data?: any });

export function isRPCError(e: unknown): e is RPCError {
  return (
    typeof e === "object" &&
    e !== null &&
    "message" in e &&
    typeof (e as RPCError).message === "string"
  );
}

export function isUserConfigInvalidError(e: unknown): e is RPCError & { code: number } {
  return isRPCError(e) && "code" in e && e.code === 1423;
}
