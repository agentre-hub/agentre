// 凭据相关操作（Hermes 登录/登出/列提供方、OpenClaw 存/清 token、测试连接）
// 在发出请求前先问一句「这个宿主能不能接」。引擎配置不属于某台设备，凭据却只存在
// 各设备本机上：只有自己就是一台设备的宿主（桌面端）能替本机操作凭据。三处调用点
// （Hermes 区块、OpenClaw 区块、测试按钮）读的是同一个结论。

export type CredentialDeviceGate = "" | "localOnly";

export function credentialDeviceGate(args: {
  hasLocalDevice: boolean;
}): CredentialDeviceGate {
  return args.hasLocalDevice ? "" : "localOnly";
}

/**
 * 提示是共享编辑器自己的一份（`engineProfiles.credential.*`）：两个宿主都渲染这个
 * 编辑器，文案得跟着组件走。
 */
export function credentialGateMessage(
  gate: CredentialDeviceGate,
  t: (key: string) => string,
): string {
  return gate === "localOnly" ? t("engineProfiles.credential.localOnly") : "";
}
