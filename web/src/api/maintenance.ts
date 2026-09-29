export interface MaintenanceSpec {
	 kind?: "maintenance" | "general" | "abuse";
	 read_policy?: "remember" | "always";
  title: string;
  content: string;
  impact: string;
  starts_at?: string;
  ends_at?: string;
  host_ids?: number[];
  server_ids?: string[];
}

export interface Maintenance extends MaintenanceSpec {
  kind: NonNullable<MaintenanceSpec["kind"]>;
  read_policy: NonNullable<MaintenanceSpec["read_policy"]>;
  id: string;
  revision: number;
  state: "draft" | "published" | "in_progress" | "completed" | "cancelled";
  created_at: string;
  updated_at: string;
  started_at?: string;
  finished_at?: string;
}

export type Notice = Omit<Maintenance, "host_ids" | "server_ids">;

export interface MaintenancePreview {
  servers: Array<{ server_id: string; name: string; owner_id: string; owner_name: string }>;
  server_count: number;
  user_count: number;
}

export interface MaintenanceRevision extends Maintenance {
  action: string;
  actor: { kind: string; id: string; role: string };
}

export interface MaintenanceDelivery {
  id: string;
  revision: number;
  user_id: string;
  user_name: string;
  kind: string;
  state: string;
  error_code?: string;
  created_at: string;
}

export function maintenanceStateLabel(state: Maintenance["state"], kind: Maintenance["kind"] = "maintenance") {
  if (kind !== "maintenance") return { draft: "草稿", published: "已发布", in_progress: "进行中", completed: "已结束", cancelled: "已撤回" }[state];
  return { draft: "草稿", published: "已发布", in_progress: "维护进行中", completed: "维护已完成", cancelled: "维护已取消" }[state];
}

export function maintenanceOverdue(notice: Notice) {
  return notice.kind === "maintenance" && (notice.state === "published" || notice.state === "in_progress") && Boolean(notice.ends_at && Date.parse(notice.ends_at) < Date.now());
}

export function noticeKindLabel(kind: Maintenance["kind"]) {
  return { maintenance: "计划维护", general: "一般通知", abuse: "Abuse 消息" }[kind];
}

export function composeNoticePath(ids: Iterable<string>) {
  const params = new URLSearchParams([...ids].map((id) => ["server_id", id]));
  return "/admin/notices/new?" + params;
}
