import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import * as pkg from "../index";
import { DeviceSortableList, SortableDevice } from "./device-sortable-list";

// 设备页的拖动排序（账号设备顺序）：传感器与 useSortable 在这里，DeviceListRow 只收算好的
// DeviceRowDragBinding。拖动柄是唯一的激活器，免得整行都成了拖动热区、把行里的按钮吞掉。
describe("DeviceSortableList", () => {
  it("Given a sortable device, When it renders idle, Then only the handle carries the drag attributes and the row is neither moved nor faded", () => {
    render(
      <DeviceSortableList ids={["fp-a", "fp-b"]} onMove={vi.fn()}>
        {["fp-a", "fp-b"].map((id) => (
          <SortableDevice key={id} id={id}>
            {(drag) => (
              <div
                ref={drag.setNodeRef}
                data-testid={`row-${id}`}
                style={drag.style}
                data-dragging={String(drag.isDragging)}
              >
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
    const handle = screen.getByTestId("handle-fp-a");
    expect(handle).toHaveAttribute("aria-roledescription", "sortable");
    const row = screen.getByTestId("row-fp-a");
    expect(row).not.toHaveAttribute("aria-roledescription");
    expect(row.style.transform).toBe("");
    expect(row.style.opacity).toBe("");
    expect(row.dataset.dragging).toBe("false");
  });

  it("exports the sortable pair from the barrel", () => {
    expect(
      ["DeviceSortableList", "SortableDevice"].filter((n) => !(n in pkg)),
    ).toEqual([]);
  });
});
