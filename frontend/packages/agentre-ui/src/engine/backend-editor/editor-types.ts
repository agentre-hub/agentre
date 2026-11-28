// BackendEditor 自身的开合状态。放在这里是为了让编辑器的各个 hook 与字段组能共享
// 它而不必回头 import 装配根（那会成环）。
import type { Backend } from "../agent-backends-shared";

export type EditorState =
  | { kind: "closed" }
  | { kind: "create" }
  | { kind: "edit"; backend: Backend; openBinding?: boolean };
