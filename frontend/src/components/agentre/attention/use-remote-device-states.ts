import * as React from "react";

import { RemoteDeviceList } from "../../../../wailsjs/go/app/App";
import { EventsOn } from "../../../../wailsjs/runtime/runtime";
import { DEVICE_LIST_CHANGED_EVENT } from "../remote-devices/use-remote-devices";

// remote_device_watcher_svc 的在线态推送通道。
const REMOTE_DEVICE_STATE_EVENT = "remote.device.state";

type RemoteDeviceState = { name: string; online: boolean };

/**
 * 配对设备（按配对行号）的名字与在线状态；null = 还没读到。读不出来按「不知道」给空表。
 *
 * 清单里的 online 是「最近 5 分钟见过」，刚断开的设备在那里仍算在线；推送说的才是此刻，
 * 有推送就以推送为准。
 */
export function useRemoteDeviceStates(): ReadonlyMap<
  number,
  RemoteDeviceState
> | null {
  const [states, setStates] = React.useState<ReadonlyMap<
    number,
    RemoteDeviceState
  > | null>(null);
  const [pushed, setPushed] = React.useState<ReadonlyMap<number, boolean>>(
    new Map(),
  );
  React.useEffect(() => {
    let latest = 0;
    const load = () => {
      const seq = ++latest;
      RemoteDeviceList().then(
        (devices) => {
          if (seq !== latest) return;
          setStates(
            new Map(
              (devices ?? []).map((d) => [
                d.id,
                { name: d.name, online: d.online },
              ]),
            ),
          );
        },
        () => {
          if (seq === latest) setStates((prev) => prev ?? new Map());
        },
      );
    };
    load();
    const offs = [
      EventsOn(DEVICE_LIST_CHANGED_EVENT, load),
      EventsOn(REMOTE_DEVICE_STATE_EVENT, (payload: unknown) => {
        const { id, online } = payload as { id: number; online: boolean };
        setPushed((prev) =>
          prev.get(id) === online ? prev : new Map(prev).set(id, online),
        );
        load();
      }),
    ];
    return () => {
      latest++;
      for (const off of offs) off?.();
    };
  }, []);
  return React.useMemo(
    () =>
      states &&
      new Map(
        [...states].map(([id, state]) => [
          id,
          { ...state, online: pushed.get(id) ?? state.online },
        ]),
      ),
    [pushed, states],
  );
}
