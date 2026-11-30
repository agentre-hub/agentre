/**
 * 派发原因码与原生登录状态的全部取值。
 *
 * 本文件由 Go 测试生成,**不要手改**。真理源:
 *
 *   pkg/syncwire/dispatch/dispatch.go 的 ReasonCode 常量
 *   pkg/syncwire/devicefacts.go 的 NativeLogin* 与 NativeLoginMethod* 常量
 *
 * 重新生成:
 *
 *   (cd pkg/syncwire && DISPATCH_TS_WRITE=1 go test ./dispatch -run TestWriteDispatchVocabularyTS)
 */

export const DISPATCH_REASON_CODES = [
  "offline",
  "app_not_running",
  "not_paired",
  "label_missing",
  "not_in_devices",
  "runtime_desktop_only",
  "runtime_missing",
  "runtime_too_old",
  "not_logged_in",
  "provider_not_found",
  "provider_disabled",
  "provider_unreachable",
  "no_credential",
  "no_project_path",
] as const;

export type DispatchReasonCode = (typeof DISPATCH_REASON_CODES)[number];

export const NATIVE_LOGIN_STATES = [
  "loggedIn",
  "loggedOut",
  "unknown",
] as const;

export type NativeLoginState = (typeof NATIVE_LOGIN_STATES)[number];

export const NATIVE_LOGIN_METHODS = [
  "claudeAccount",
  "chatgpt",
  "apiKey",
] as const;

export type NativeLoginMethod = (typeof NATIVE_LOGIN_METHODS)[number];
