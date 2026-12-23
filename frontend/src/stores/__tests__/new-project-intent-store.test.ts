import { beforeEach, describe, expect, it, vi } from "vitest";

import { useNewProjectIntentStore } from "../new-project-intent-store";

const request = () => useNewProjectIntentStore.getState().request();
const consume = () => useNewProjectIntentStore.getState().consume();
const subscribe = (listener: () => void) =>
  useNewProjectIntentStore.subscribe((state) => state.revision, listener);

describe("new-project intent store", () => {
  beforeEach(() => {
    consume();
  });

  it("Given no pending intent, when requested and consumed, then it is cleared", () => {
    expect(consume()).toBe(false);

    request();

    expect(consume()).toBe(true);
    expect(consume()).toBe(false);
  });

  it("Given a subscriber, when the intent is requested twice, then each request is observable and consumption stays idempotent", () => {
    const listener = vi.fn();
    const unsubscribe = subscribe(listener);

    request();
    request();

    expect(listener).toHaveBeenCalledTimes(2);
    expect(consume()).toBe(true);
    expect(consume()).toBe(false);

    unsubscribe();
    request();
    expect(listener).toHaveBeenCalledTimes(2);
    expect(consume()).toBe(true);
  });
});
