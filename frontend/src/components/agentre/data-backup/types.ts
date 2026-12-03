export type Scope =
  | "llm-providers"
  | "organization"
  | "remote-devices"
  | "engine-profiles"
  | "device-prefs";

export type ItemAction = "create" | "overwrite" | "skip" | "duplicate";
