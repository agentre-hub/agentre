import * as React from "react";

/** 宿主保管的一份选择：现值与改它的办法。 */
export type HostState<T> = readonly [value: T, set: (next: T) => void];

/** 宿主给了就用宿主的（切走再回来还在），没给就自己记，卸载即忘。 */
export function useHostState<T>(
  host: HostState<T> | undefined,
  initial: T,
): HostState<T> {
  const own = React.useState(initial);
  return host ?? own;
}
