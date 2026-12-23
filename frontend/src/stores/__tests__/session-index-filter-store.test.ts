import { beforeEach, describe, expect, it } from "vitest";

import {
  mountSessionIndexFilter,
  useSessionIndexFilterStore,
} from "../session-index-filter-store";

describe("session-index-filter-store", () => {
  beforeEach(() => {
    useSessionIndexFilterStore.getState().__reset();
  });

  it("Given initial state, When setQuery and setStatusFilter are called with values or updaters, Then state updates in memory", () => {
    expect(useSessionIndexFilterStore.getState()).toMatchObject({
      query: "",
      statusFilter: null,
    });

    useSessionIndexFilterStore.getState().setQuery("alpha");
    useSessionIndexFilterStore.getState().setStatusFilter("unread");
    expect(useSessionIndexFilterStore.getState()).toMatchObject({
      query: "alpha",
      statusFilter: "unread",
    });

    useSessionIndexFilterStore.getState().setQuery((prev) => `${prev} beta`);
    useSessionIndexFilterStore
      .getState()
      .setStatusFilter((prev) => (prev === "unread" ? "running" : null));
    expect(useSessionIndexFilterStore.getState()).toMatchObject({
      query: "alpha beta",
      statusFilter: "running",
    });
  });

  it("Given filters set on the index page, When the page unmounts (leaving /chat), Then query and statusFilter reset", async () => {
    const unmount = mountSessionIndexFilter();
    useSessionIndexFilterStore.getState().setQuery("deploy");
    useSessionIndexFilterStore.getState().setStatusFilter("running");

    unmount();
    await Promise.resolve();

    expect(useSessionIndexFilterStore.getState()).toMatchObject({
      query: "",
      statusFilter: null,
    });
  });

  it("Given a command sets statusFilter before navigating to /chat under StrictMode double-mount, Then the pre-set filter survives", async () => {
    useSessionIndexFilterStore.getState().setStatusFilter("unread");

    // 模拟 React StrictMode 的同步 mount -> cleanup -> mount。
    const cleanup1 = mountSessionIndexFilter();
    cleanup1();
    const cleanup2 = mountSessionIndexFilter();
    await Promise.resolve();

    expect(useSessionIndexFilterStore.getState().statusFilter).toBe("unread");

    cleanup2();
    await Promise.resolve();
    expect(useSessionIndexFilterStore.getState().statusFilter).toBeNull();
  });
});
