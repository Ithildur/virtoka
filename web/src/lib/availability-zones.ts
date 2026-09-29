import type { AvailabilityZone } from "../api/types";
import type { Translate } from "../i18n";

export function sortedZones(zones: AvailabilityZone[]) {
	return [...zones].sort((left, right) => Number(right.default) - Number(left.default) || left.name.localeCompare(right.name));
}

export function zoneLabel(zone: AvailabilityZone, t: Translate) {
	return zone.default ? t("默认可用区") : zone.name;
}
