import * as React from "react";

import type { WorkRootsSnapshot, WorkRootsSource } from "./ports";

const NOOP_SUBSCRIBE = () => () => {};
const EMPTY_SNAPSHOT: WorkRootsSnapshot = { current: "", rootArg: "" };
const GET_EMPTY = () => EMPTY_SNAPSHOT;

/**
 * Subscribe to an optional WorkRootsSource.
 * When omitted, returns null so callers fall back to session directory (root = "").
 */
export function useWorkRoots(
  source?: WorkRootsSource,
): WorkRootsSnapshot | null {
  const subscribe = source ? source.subscribe : NOOP_SUBSCRIBE;
  const getSnapshot = source ? source.getSnapshot : GET_EMPTY;
  const snap = React.useSyncExternalStore(subscribe, getSnapshot, getSnapshot);
  return source ? snap : null;
}
