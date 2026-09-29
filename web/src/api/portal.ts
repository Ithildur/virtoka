import type { RouteArea } from "../routes";
import type { Items, Read } from "./types";

// Select the two OpenAPI alternatives by a management-only field.
// This keeps nested resources intact even when the customer shape is a subset.
type Projections<Response, AdminFields> = {
  admin: Extract<Response, AdminFields>;
  user: Exclude<Response, AdminFields>;
};

export type ServerSummary = Projections<Items<Read<"/api/v1/servers">>, { plan_revision_id: string }>;
export type ServerDetail = Projections<Read<"/api/v1/servers/{serverID}">, { plan_revision_id: string }>;
export type HardwareChange = Projections<Items<Read<"/api/v1/servers/{serverID}/hardware-changes">>, { configuration?: unknown }>;
export type ServerAddresses = Projections<Read<"/api/v1/servers/{serverID}/addresses">, { interfaces: unknown }>;
export type ServerVolume = Projections<Items<Read<"/api/v1/servers/{serverID}/volumes">>, { storage: unknown }>;
export type ServerNICDetail = Projections<Items<Read<"/api/v1/servers/{serverID}/network-interfaces">>, { nic: { mac: string } }>;
export type ServerMediaAssignment = Projections<Items<Read<"/api/v1/servers/{serverID}/media">>, { image: unknown }>;
export type ServerMediaOption = Projections<Items<Read<"/api/v1/servers/{serverID}/media-options">>, { image_id: string }>;
export type ServerReverseDNSRecord = Projections<Items<Read<"/api/v1/servers/{serverID}/reverse-dns">>, { requested_by: string }>;
export type BackupSummary = Projections<Items<Read<"/api/v1/servers/{serverID}/backups">>, { repository_id: string }>;
export type ServerBackupSchedule = Projections<Read<"/api/v1/servers/{serverID}/backup-schedule">, { backup_plan_revision_id: string }>;
export type Operation = Projections<Read<"/api/v1/operations/{operationID}">, { resources: unknown }>;
export type OperationStep = Projections<Items<Read<"/api/v1/operations/{operationID}/steps">>, { detail: unknown }>;
export type UsageCycleDetail = Projections<Read<"/api/v1/usage/cycles/{cycleID}">, { line_items: unknown }>;
export type UsageCycle = Projections<Items<Read<"/api/v1/usage/cycles">>, { plan_revision_id: string }>;

export type OperationStatus = Pick<Operation[RouteArea], "id" | "state" | "phase" | "error_code">;
export type OperationSubmission = { operation: OperationStatus };
