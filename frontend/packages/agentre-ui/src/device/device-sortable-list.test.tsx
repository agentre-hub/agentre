import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { DeviceSortableList, SortableDevice } from "./device-sortable-list";

// 设备页的拖动排序（账号设备顺序）：传感器与 useSortable 在这里，DeviceListRow 只收算好的
// DeviceRowDragBinding。拖动柄是唯一的激活器，免得整行都成了拖动热区、把行里的按钮吞掉。
describe("DeviceSortableList", () => {
  it("Given a sortable device, When it renders, Then only the handle carries the drag attributes and not the row", () => {
    render(
      <DeviceSortableList ids={["fp-a", "fp-b"]} onMove={vi.fn()}>
        {["fp-a", "fp-b"].map((id) => (
          <SortableDevice key={id} id={id}>
            {(drag) => (
              <div ref={drag.setNodeRef} data-testid={`row-${id}`}>
                <button
                  type="button"
                  ref={drag.handle?.ref}
                  data-testid={`handle-${id}`}
                  {...drag.handle?.attributes}
                  {...drag.handle?.listeners}
                />
              </div>
            )}
          </SortableDevice>
        ))}
      </DeviceSortableList>,
    );

    expect(screen.getByTestId("handle-fp-a")).toHaveAttribute(
      "aria-roledescription",
      "sortable",
    );
    expect(screen.getByTestId("row-fp-a")).not.toHaveAttribute(
      "aria-roledescription",
    );
  });
});
