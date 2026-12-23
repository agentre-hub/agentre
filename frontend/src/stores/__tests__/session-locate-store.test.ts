import { beforeEach, describe, expect, it } from "vitest";

import {
  requestLocateSession,
  useSessionLocateStore,
} from "../session-locate-store";

describe("session-locate-store", () => {
  beforeEach(() => {
    useSessionLocateStore.getState().__reset();
  });

  it("Given a valid sessionId, When requestLocateSession is called, Then it records the request with clearFilters and a unique id", () => {
    requestLocateSession(42, { clearFilters: true });
    const first = useSessionLocateStore.getState().request;
    expect(first).toEqual({
      id: expect.any(Number),
      sessionId: 42,
      clearFilters: true,
    });

    // 同一会话重复定位必须分配新的 id，消费方据此重新滚入并再次高亮。
    requestLocateSession(42, { clearFilters: false });
    const second = useSessionLocateStore.getState().request;
    expect(second).toEqual({
      id: expect.any(Number),
      sessionId: 42,
      clearFilters: false,
    });
    expect(second!.id).toBeGreaterThan(first!.id);
  });

  it("Given a non-positive or non-finite sessionId, When requestLocateSession is called, Then it is ignored", () => {
    requestLocateSession(0, { clearFilters: true });
    requestLocateSession(-5, { clearFilters: true });
    requestLocateSession(Number.NaN, { clearFilters: true });
    expect(useSessionLocateStore.getState().request).toBeNull();
  });

  it("Given a newer request superseded an older one, When consume is called with the older id, Then the newer request stays intact", () => {
    requestLocateSession(10, { clearFilters: false });
    const oldId = useSessionLocateStore.getState().request!.id;

    requestLocateSession(20, { clearFilters: true });
    const newId = useSessionLocateStore.getState().request!.id;

    useSessionLocateStore.getState().consume(oldId);
    expect(useSessionLocateStore.getState().request?.id).toBe(newId);

    useSessionLocateStore.getState().consume(newId);
    expect(useSessionLocateStore.getState().request).toBeNull();
  });
});
