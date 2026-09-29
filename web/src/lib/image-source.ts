import type { CatalogImage } from "../api/types";
import type { Translate } from "../i18n";

export function imageSource(image: CatalogImage, t: Translate) {
  if (image.subscription_id === "official") return t("Virtoka 系统订阅");
  return image.subscription_name ?? t("手动导入");
}
