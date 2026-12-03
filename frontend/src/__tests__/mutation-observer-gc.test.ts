import v8 from "node:v8";
import vm from "node:vm";

import { expect, it, vi } from "vitest";

// happy-dom 20.11.2 之前只用 WeakRef 存观察回调：垃圾回收之后 DOM 怎么变都不再通知，
// ProseMirror 收不到输入，composer 的用例因此偶发失败，等多久都没用。
it("Given a garbage collection, When an observed node changes, Then the MutationObserver still reports it", async () => {
  v8.setFlagsFromString("--expose_gc");
  const gc = vm.runInNewContext("gc") as () => void;
  const node = document.createElement("div");
  const onChange = vi.fn();
  const observer = new MutationObserver(onChange);
  observer.observe(node, { childList: true });
  // WeakRef 的目标在创建它的那个任务里不会被回收，所以先让出一拍。
  await new Promise((resolve) => setTimeout(resolve, 0));
  gc();

  node.append("typed");
  await new Promise((resolve) => setTimeout(resolve, 0));

  expect(onChange).toHaveBeenCalledTimes(1);
  observer.disconnect();
});
