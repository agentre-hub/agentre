import * as React from "react";

import { RemoteDeviceList } from "../../../../wailsjs/go/app/App";
import { EventsOn } from "../../../../wailsjs/runtime/runtime";

/** 设备上下线、设备清单变化；与 new-session-device-host 订的是同两条。 */
const DEVICE_EVENTS = ["remote.device.state", "remote.devices.changed"];

type RemoteDeviceState = { name: string; online: boolean };

/** 配对设备（按配对行号）的名字与在线状态；null = 还没读到。读不出来按「不知道」给空表。 */
export function useRemoteDeviceStates(): ReadonlyMap<
  number,
  RemoteDeviceState
> | null {
  const [states, setStates] = React.useState<ReadonlyMap<
    number,
    RemoteDeviceState
  > | null>(null);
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
    const offs = DEVICE_EVENTS.map((name) => EventsOn(name, load));
    return () => {
      latest++;
      for (const off of offs) off?.();
    };
  }, []);
  return states;
}
