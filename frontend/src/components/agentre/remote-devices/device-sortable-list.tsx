// 设备页的拖动排序（账号设备顺序）：dnd-kit 的传感器与 useSortable 都在宿主，共享包的
// DeviceListRow 只收算好的 DeviceRowDragBinding。拖动与拖动柄上的方向键最终都落到同一个
// onMove（内部是共享包的 moveDeviceOrder）。
import type * as React from "react";
import {
  DndContext,
  KeyboardSensor,
  PointerSensor,
  useSensor,
  useSensors,
  type DragEndEvent,
} from "@dnd-kit/core";
import {
  SortableContext,
  sortableKeyboardCoordinates,
  useSortable,
  verticalListSortingStrategy,
} from "@dnd-kit/sortable";

import type { DeviceRowDragBinding } from "@agentre-hub/agentre-ui";

export function DeviceSortableList({
  ids,
  onMove,
  children,
}: {
  /** 可拖动的设备指纹，按显示顺序。 */
  ids: string[];
  /** 把 fromId 那台挪到 toId 那台的位置。 */
  onMove: (fromId: string, toId: string) => void;
  children: React.ReactNode;
}) {
  const sensors = useSensors(
    useSensor(PointerSensor, { activationConstraint: { distance: 4 } }),
    useSensor(KeyboardSensor, {
      coordinateGetter: sortableKeyboardCoordinates,
    }),
  );
  const handleDragEnd = (e: DragEndEvent) => {
    if (!e.over || e.active.id === e.over.id) return;
    onMove(String(e.active.id), String(e.over.id));
  };
  return (
    <DndContext sensors={sensors} onDragEnd={handleDragEnd}>
      <SortableContext items={ids} strategy={verticalListSortingStrategy}>
        {children}
      </SortableContext>
    </DndContext>
  );
}

export function SortableDevice({
  id,
  children,
}: {
  id: string;
  children: (drag: DeviceRowDragBinding) => React.ReactNode;
}) {
  const {
    attributes,
    listeners,
    setNodeRef,
    setActivatorNodeRef,
    transform,
    transition,
    isDragging,
  } = useSortable({ id });
  return children({
    setNodeRef,
    // 拖动柄是唯一的激活器，免得整行都成了拖动热区、把行里的按钮吞掉。
    handle: {
      ref: setActivatorNodeRef,
      attributes,
      listeners: listeners ?? {},
    },
    style: {
      transform: transform ? `translate3d(0, ${transform.y}px, 0)` : undefined,
      transition,
      opacity: isDragging ? 0.5 : undefined,
    },
    isDragging,
  });
}
