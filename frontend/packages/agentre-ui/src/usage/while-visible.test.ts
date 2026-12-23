import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { USAGE_POLL_MS, whileVisible } from "./while-visible";

let hidden = false;
const setHidden = (value: boolean) => {
  hidden = value;
  document.dispatchEvent(new Event("visibilitychange"));
};

beforeEach(() => {
  vi.useFakeTimers();
  hidden = false;
  vi.spyOn(document, "visibilityState", "get").mockImplementation(() =>
    hidden ? "hidden" : "visible",
  );
});
afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe("页面看得见时才通知", () => {
  it("每分钟一次；停下之后不再有", () => {
    const notify = vi.fn();
    const stop = whileVisible(notify);
    expect(notify).not.toHaveBeenCalled();
    vi.advanceTimersByTime(USAGE_POLL_MS * 3);
    expect(notify).toHaveBeenCalledTimes(3);
    stop();
    vi.advanceTimersByTime(USAGE_POLL_MS * 3);
    setHidden(true);
    setHidden(false);
    expect(notify).toHaveBeenCalledTimes(3);
    expect(vi.getTimerCount()).toBe(0);
  });

  it("藏起来就停；回来时满了一分钟的立刻补一次，没满的等够", () => {
    const notify = vi.fn();
    whileVisible(notify);
    vi.advanceTimersByTime(USAGE_POLL_MS / 2);
    setHidden(true);
    vi.advanceTimersByTime(USAGE_POLL_MS / 4);
    setHidden(false);
    vi.advanceTimersByTime(USAGE_POLL_MS / 4 - 1);
    expect(notify).not.toHaveBeenCalled();
    vi.advanceTimersByTime(1);
    expect(notify).toHaveBeenCalledTimes(1);

    setHidden(true);
    vi.advanceTimersByTime(USAGE_POLL_MS * 5);
    expect(notify).toHaveBeenCalledTimes(1);
    setHidden(false);
    vi.advanceTimersByTime(0);
    expect(notify).toHaveBeenCalledTimes(2);
  });

  it("别处来的通知看得见时照转；藏着时攒成一次，回来再给", () => {
    const notify = vi.fn();
    let emit = () => {};
    const off = vi.fn();
    const stop = whileVisible(notify, (changed) => {
      emit = changed;
      return off;
    });
    emit();
    expect(notify).toHaveBeenCalledTimes(1);
    setHidden(true);
    emit();
    emit();
    expect(notify).toHaveBeenCalledTimes(1);
    setHidden(false);
    expect(notify).toHaveBeenCalledTimes(2);
    stop();
    expect(off).toHaveBeenCalledTimes(1);
  });
});
