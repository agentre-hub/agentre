// 「点一台设备，去设置 › 设备并展开它」的请求。引擎配置编辑框的「各设备上」是发起方，
// 设备页是接收方：请求只被读一次（consume），免得之后每次打开设备页都重新展开同一台。

import { create } from "zustand";

import { openSettings } from "@/stores/settings-dialog-store";

type State = { fingerprint: string | null };
type Actions = {
  request: (fingerprint: string) => void;
  /** 取走待展开的设备指纹并清掉请求；没有请求时为 null。 */
  consume: () => string | null;
};

export const useDeviceFocusStore = create<State & Actions>((set, get) => ({
  fingerprint: null,
  request: (fingerprint) => set({ fingerprint }),
  consume: () => {
    const fingerprint = get().fingerprint;
    if (fingerprint !== null) set({ fingerprint: null });
    return fingerprint;
  },
}));

export function openDeviceInSettings(fingerprint: string): void {
  useDeviceFocusStore.getState().request(fingerprint);
  openSettings("remote-devices");
}
