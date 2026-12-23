import type { Translate } from "../engine-profiles-shared";
import type { CLIScanDeviceView } from "../ports";

/** 「这台电脑、build-01」：本机不显示主机名。 */
export function deviceNames(
  devices: CLIScanDeviceView[],
  t: Translate,
): string {
  return devices
    .map((device) =>
      device.isLocal ? t("engineProfiles.scan.thisComputer") : device.name,
    )
    .join(t("engineProfiles.scan.nameSeparator"));
}
