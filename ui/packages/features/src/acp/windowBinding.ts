export interface WindowBindingPort {
  isRemote(): boolean;
}

export const noopWindowBinding: WindowBindingPort = {
  isRemote: () => false,
};
