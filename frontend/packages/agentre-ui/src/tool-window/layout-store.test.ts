import { beforeEach, describe, expect, it } from "vitest";

import {
  createToolWindowLayoutStore,
  selectIsToolWindowShown,
  selectRegionState,
  type ToolWindowLayoutStoreOptions,
} from "./index";

const KEY = "layout";

const OPTIONS: ToolWindowLayoutStoreOptions = {
  storage: localStorage,
  layoutKey: KEY,
  defaults: {
    windows: [
      { id: "files", slot: "rightTop" },
      { id: "info", slot: "rightTop" },
      { id: "terminal", slot: "bottomLeft" },
    ],
    shown: { rightTop: "files" },
  },
};

const open = () => createToolWindowLayoutStore(OPTIONS);

describe("createToolWindowLayoutStore", () => {
  beforeEach(() => localStorage.clear());

  it("Given nothing saved, Then the layout is the host's defaults", () => {
    const s = open().getState();
    expect(s.slotOf).toEqual({
      files: "rightTop",
      info: "rightTop",
      terminal: "bottomLeft",
    });
    expect(s.shown).toEqual({
      rightTop: "files",
      rightBottom: null,
      bottomLeft: null,
      bottomRight: null,
    });
  });

  it("Given a change, When the store is created again, Then it reads the change back from the same storage and key", () => {
    open().getState().toggle("info");
    expect(open().getState().shown.rightTop).toBe("info");
  });

  it.each([
    ["no storage", null],
    [
      "a storage that throws",
      {
        getItem: () => {
          throw new Error("denied");
        },
        setItem: () => {
          throw new Error("quota");
        },
      },
    ],
  ])(
    "Given %s, When a window is toggled, Then the layout still works in memory",
    (_, storage) => {
      const store = createToolWindowLayoutStore({ ...OPTIONS, storage });
      store.getState().toggle("info");
      expect(store.getState().shown.rightTop).toBe("info");
    },
  );

  it("Given a subscriber, When the layout changes and nothing-to-do actions run, Then it is notified once until it unsubscribes", () => {
    const store = open();
    let calls = 0;
    const off = store.subscribe(() => calls++);
    store.getState().show("info");
    store.getState().show("info");
    expect(calls).toBe(1);
    off();
    store.getState().hide("info");
    expect(calls).toBe(1);
  });

  it("Given host fields saved next to the layout, When the host changes them, Then they round-trip and restoring defaults leaves them alone", () => {
    const openWithHost = () =>
      createToolWindowLayoutStore({
        ...OPTIONS,
        host: {
          restore: (saved) => ({ collapsed: saved.collapsed === true }),
          actions: (setState) => ({
            collapse: () => setState({ collapsed: true }),
          }),
        },
      });
    const store = openWithHost();
    expect(store.getState().collapsed).toBe(false);
    store.getState().collapse();
    store.getState().restoreDefaults();
    expect(openWithHost().getState().collapsed).toBe(true);
  });

  it("Given a layout with an app recorded and every kind of change, When the initial state is put back, Then nothing of it remains", () => {
    const store = open();
    const s = store.getState();
    s.moveTo("app:vnc", "bottomRight");
    s.setMode("app:vnc", "float");
    s.setFloatRect("app:vnc", { x: 5, y: 6, width: 300, height: 300 });
    s.toggleMaximize("app:vnc");
    s.setRatio("bottom", 0.5);
    s.setRightWidth(420);
    s.toggleRegion("right");
    s.setScope("free");
    s.toggleFocusMode();

    store.setState(store.getInitialState());
    expect(store.getState()).toEqual(store.getInitialState());
    expect(open().getState()).toEqual(
      expect.objectContaining({
        slotOf: store.getInitialState().slotOf,
        shown: store.getInitialState().shown,
        mode: store.getInitialState().mode,
        floatRect: {},
      }),
    );
  });

  describe("windows the host does not list right now", () => {
    const APP = "app:vnc";

    /** Another run had the app: moved to the bottom right, floating, resized, shown. */
    function saveWithApp() {
      const store = open();
      const s = store.getState();
      const unmount = s.mountStrip(["files", "info", "terminal", APP]);
      s.moveTo(APP, "bottomRight");
      s.setMode(APP, "float");
      s.setFloatRect(APP, { x: 5, y: 6, width: 300, height: 300 });
      unmount();
    }

    it("Given an app shown at the bottom right, When a run without the app changes other windows, Then its slot, mode, position and shown state are all still saved", () => {
      saveWithApp();
      const without = open();
      without.getState().mountStrip(["files", "info", "terminal"]);
      without.getState().toggle("info");
      without.getState().setRightWidth(420);

      const s = open().getState();
      expect(s.shown.rightTop).toBe("info");
      expect(s.shown.bottomRight).toBe(APP);
      expect(s.slotOf[APP]).toBe("bottomRight");
      expect(s.mode[APP]).toBe("float");
      expect(s.floatRect[APP]).toEqual({ x: 5, y: 6, width: 300, height: 300 });
    });

    it("Given an app with no saved slot, When it is shown, Then it lands at the right top and is recognised after a restart", () => {
      open().getState().show(APP);
      const s = open().getState();
      expect(s.shown.rightTop).toBe(APP);
      expect(s.slotOf[APP]).toBe("rightTop");
    });

    it("Given only the missing app is recorded as shown at the bottom, Then the region reads as hidden, and becomes shown once the app is listed again", () => {
      saveWithApp();
      const store = open();
      const bottom = () => selectRegionState("bottom")(store.getState());
      expect(bottom()).toEqual({ shown: false, available: true });
      const unmount = store.getState().mountStrip([APP]);
      expect(bottom()).toEqual({ shown: true, available: true });
      unmount();
      expect(bottom()).toEqual({ shown: false, available: true });
    });

    it("Given the bottom right holds a missing app, When the bottom region is toggled on, off and on again, Then a visible window opens each time and the app keeps its place", () => {
      saveWithApp();
      const store = open();
      const { toggleRegion } = store.getState();
      toggleRegion("bottom");
      expect(store.getState().shown.bottomLeft).toBe("terminal");
      expect(store.getState().focusRequest).toBe("terminal");
      expect(store.getState().shown.bottomRight).toBe(APP);
      toggleRegion("bottom");
      expect(store.getState().shown.bottomLeft).toBeNull();
      toggleRegion("bottom");
      expect(store.getState().focusRequest).toBe("terminal");
      expect(store.getState().shown).toMatchObject({
        bottomLeft: "terminal",
        bottomRight: APP,
      });
    });

    it("Given nothing visible but a missing app, When focus mode is toggled, Then nothing changes", () => {
      saveWithApp();
      const store = open();
      store.getState().hide("files");
      const before = store.getState();
      before.toggleFocusMode();
      expect(store.getState()).toBe(before);
    });

    it("Given an app moved away from its default slot, When defaults are restored while it is listed, Then it is back at the right top and still available", () => {
      const store = open();
      store.getState().mountStrip([APP]);
      store.getState().moveTo(APP, "bottomRight");
      store.getState().restoreDefaults();
      store.getState().toggle(APP);
      expect(store.getState().shown.rightTop).toBe(APP);
    });
  });

  describe("windows whose place the host keeps", () => {
    const APP = "app:vnc";
    const place = (
      store: ReturnType<typeof open>,
      slot: "rightTop" | "rightBottom" | "bottomLeft" | null,
    ) => store.getState().setPlacements(slot === null ? {} : { [APP]: slot });
    const shows = (store: ReturnType<typeof open>) =>
      selectIsToolWindowShown(APP)(store.getState());

    it("Given a place from the host, When the window is first opened, Then it opens there instead of the right top", () => {
      const store = open();
      store.getState().mountStrip([APP]);
      place(store, "bottomLeft");
      store.getState().toggle(APP);
      expect(store.getState().shown).toMatchObject({
        rightTop: "files",
        bottomLeft: APP,
      });
      expect(open().getState().shown.bottomLeft).toBe(APP);
    });

    it("Given it is open at the right top, When the host's place changes and changes back, Then it is not shown at the other place, nothing there is closed, and it comes back", () => {
      const store = open();
      store.getState().mountStrip(["files", "info", "terminal", APP]);
      place(store, "rightTop");
      store.getState().show(APP);
      store.getState().show("terminal");

      place(store, "bottomLeft");
      expect(shows(store)).toBe(false);
      expect(store.getState().shown.bottomLeft).toBe("terminal");
      expect(selectRegionState("right")(store.getState()).shown).toBe(false);
      store.getState().toggleRegion("bottom");
      store.getState().toggleRegion("bottom");

      place(store, "rightTop");
      expect(shows(store)).toBe(true);
    });

    it("Given the user moves it, Then it is there right away, before the host answers", () => {
      const store = open();
      place(store, "rightTop");
      store.getState().show(APP);
      store.getState().moveTo(APP, "bottomLeft");
      expect(shows(store)).toBe(true);
      expect(store.getState().shown.rightTop).toBeNull();
    });
  });
});
