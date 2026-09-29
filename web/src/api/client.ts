import { impersonatedUserID, leaveImpersonation } from "../lib/session";
import { storedLocale } from "../locale";
import { loginPath, type RouteArea } from "../routes";
import { isHTTPErrorCode, type HTTPErrorCode } from "./wire.generated";

export class ApiError extends Error {
  constructor(
    public readonly status: number,
    public readonly code: string,
    message: string,
    public readonly requestID = "",
  ) {
    super(message);
    this.name = "ApiError";
  }
}

export type ApiInit = Omit<RequestInit, "body"> & {
  body?: unknown;
  idempotencyKey?: string;
  timeoutMilliseconds?: number;
  unauthorized?: "redirect" | "reject";
};

const defaultTimeoutMilliseconds = 30_000;
const requestTimeoutCode = "request_timeout";
let redirectingToLogin = false;

function client<Path extends string = string>(area: RouteArea | "account") {
  return async function api<T>(path: Path, init: ApiInit = {}): Promise<T> {
    return request(area, path, init, async (response) => {
      if (response.status === 204) return undefined as T;
      return response.json();
    });
  };
}

export const accountAPI = client<`/api/v1/auth/${string}`>("account");
export const adminAPI = client("admin");
export const customerAPI = client("user");

export function adminBlob(path: string, init: ApiInit = {}): Promise<Blob> {
  return request("admin", path, init, (response) => response.blob());
}

async function request<T>(area: RouteArea | "account", path: string, init: ApiInit, decode: (response: Response) => Promise<T>): Promise<T> {
  const {
    body: inputBody,
    idempotencyKey,
    signal,
    timeoutMilliseconds = defaultTimeoutMilliseconds,
    unauthorized = "redirect",
    ...requestInit
  } = init;
  if (!Number.isFinite(timeoutMilliseconds) || timeoutMilliseconds <= 0) {
    throw new TypeError("API timeout must be a positive finite number");
  }
  const headers = new Headers(requestInit.headers);
  if (impersonatedUserID) headers.set("X-Virtoka-Impersonate-User", impersonatedUserID);
  else headers.delete("X-Virtoka-Impersonate-User");
  if (area === "user") headers.set("X-Virtoka-Portal", "user");
  else headers.delete("X-Virtoka-Portal");
  const method = (requestInit.method ?? "GET").toUpperCase();
  let body: string | undefined;
  if (inputBody !== undefined) {
    headers.set("Content-Type", "application/json");
    body = JSON.stringify(inputBody);
  }
  if (isWrite(method)) {
    const csrf = readCookie("__Host-virtoka_csrf");
    if (csrf) headers.set("X-CSRF-Token", csrf);
  }
  if (idempotencyKey) {
    headers.set("Idempotency-Key", idempotencyKey);
  }
  const controller = new AbortController();
  let timedOut = false;
  const cancelFromCaller = () => controller.abort(signal?.reason);
  if (signal?.aborted) cancelFromCaller();
  else signal?.addEventListener("abort", cancelFromCaller, { once: true });
  const timeout = window.setTimeout(() => {
    timedOut = true;
    controller.abort(new DOMException("Request timed out", "TimeoutError"));
  }, timeoutMilliseconds);
  try {
    const response = await fetch(path, {
      ...requestInit,
      method,
      headers,
      body,
      credentials: "same-origin",
      signal: controller.signal,
    });
    if (!response.ok) {
      const error = await responseError(response);
      if (isWrite(method) && error.code === "recent_authentication_required") {
        requestRecentAuthentication();
      }
      if (response.status === 401 && unauthorized === "redirect") {
        if (impersonatedUserID) leaveImpersonation();
        else redirectToLogin();
      }
      throw error;
    }
    return await decode(response);
  } catch (cause) {
    if (timedOut && !signal?.aborted) {
      throw new ApiError(0, requestTimeoutCode, "Request timed out");
    }
    throw cause;
  } finally {
    window.clearTimeout(timeout);
    signal?.removeEventListener("abort", cancelFromCaller);
  }
}

export function requestRecentAuthentication() {
  window.dispatchEvent(new Event("virtoka:recent-authentication-required"));
}

function redirectToLogin() {
  if (redirectingToLogin || window.location.pathname === "/login") return;
  redirectingToLogin = true;
  window.location.replace(loginPath());
}

export function apiMessage(error: unknown) {
  const english = storedLocale() === "en";
  if (error instanceof ApiError) {
    if (error.code === "conflict" && error.message === "Host still has instances") {
      return english ? "Migrate or delete the instances on this host first." : "请先迁移或删除宿主机上的实例。";
    }
    if (error.code === requestTimeoutCode) {
      return english ? "The request timed out. Check the task status before submitting again" : "请求超时，请先核对任务状态再提交";
    }
    const messages = english ? errorMessagesEN : errorMessagesZH;
    return isHTTPErrorCode(error.code) ? messages[error.code] : (english ? "Request failed" : "请求失败");
  }
  if (error instanceof Error) return error.message;
  return english ? "Request failed" : "请求失败";
}

const errorMessagesZH: Record<HTTPErrorCode, string> = {
	unauthorized: "登录状态无效，请重新登录",
	incorrect_current_password: "当前密码不正确",
	invalid_request: "无效请求",
	mfa_choice_required: "请选择多因素认证设置",
	forbidden: "没有执行此操作的权限",
	recent_authentication_required: "请重新验证身份",
	validation_failed: "提交内容无效",
	not_found: "资源不存在",
	conflict: "资源状态已变化，请刷新后重试",
	host_interface_in_use: "接口仍被实例网卡或业务网络使用",
	pve_migration_network: "目标网络的网桥、VLAN 或地址池不符合迁移要求",
	pve_migration_nic_unsupported: "PVE 不支持当前网卡配置。上下行限速须相同且为整数 kbps，请移除峰值和突发设置。",
	native_migration_ip_change: "请确认从目标地址池分配新 IP",
	pve_migration_ip_change: "请确认从目标地址池分配新 IP",
	pve_migration_ip_change_offline: "更换 IP 需要关机迁移",
	pve_migration_ip_change_unsupported: "此实例不支持自动更换 IP",
	virtfusion_version_unknown: "无法确认 VirtFusion 版本，接管要求 8.x",
	virtfusion_version_too_old: "请将 VirtFusion 升级至 8.x 后接管",
	virtfusion_version_unsupported: "接管仅支持 VirtFusion 8.x",
	virtfusion_native_filters: "此操作无法保留实例的 VirtFusion 网络策略。",
	virtfusion_rules_unavailable: "无法确认实例的 VirtFusion 网络策略已生效。",
	tenant_firewall_requires_native: "清空租户防火墙规则并等待源节点确认后，再迁往 PVE",
	serial_console_busy: "串口控制台已被另一个会话占用",
	serial_console_unavailable: "无法打开串口控制台",
	capacity_exceeded: "已达到容量上限",
	capability_missing: "当前宿主机不支持此操作",
	node_reenrollment_required: "发布签名不匹配。请卸载旧节点代理，重新安装后执行 init。",
	node_start_failed: "virtoka-node.service 启动失败。请检查目标机的服务日志。",
	node_state_incompatible: "节点状态与当前版本不兼容。\n在目标机执行 sudo virtoka-node-cli reset 后重新接入。",
	node_release_incompatible: "当前节点安装包不支持目标机。请更新平台后重试。",
	host_offline_confirmation_required: "节点已离线，仍要移除吗？",
	node_initialization_failed: "宿主机初始化失败。请在目标机运行 sudo virtoka-node-cli init。",
	ssh_authentication_failed: "SSH 认证失败，请检查 root 密码或 Ed25519 私钥后重试",
	ssh_endpoint_unreachable: "SSH 端口不可达，请检查地址、端口和防火墙",
	ssh_protocol_invalid: "目标端口未提供 SSH 服务",
	config_changed: "配置已变化，请重新确认",
	provider_unavailable: "宿主机后端暂不可用",
	host_unreachable: "宿主机控制通道不可用",
	operation_uncertain: "执行结果待确认",
	secret_expired: "凭据已过期",
	maintenance_mode: "平台处于维护状态",
	not_ready: "平台尚未就绪",
	update_running: "已有软件更新正在执行",
	already_current: "当前已是所选版本",
	update_unavailable: "软件更新服务暂不可用，请检查更新执行器",
	rate_limited: "请求过于频繁，请稍后重试",
	internal_error: "服务暂不可用",
};

const errorMessagesEN: Record<HTTPErrorCode, string> = {
	unauthorized: "Your sign-in session is no longer valid. Sign in again",
	incorrect_current_password: "The current password is incorrect",
	invalid_request: "Invalid request",
	mfa_choice_required: "Choose an MFA setup option",
	forbidden: "You do not have permission to perform this action",
	recent_authentication_required: "Verify your identity again",
	validation_failed: "The submitted data is invalid",
	not_found: "The resource was not found",
	conflict: "The resource changed. Refresh and try again",
	host_interface_in_use: "This interface is still used by a server NIC or network",
	pve_migration_network: "No destination network meets the bridge, VLAN, and address pool requirements",
	pve_migration_nic_unsupported: "PVE cannot apply the NIC configuration. Use the same whole number of kbps in both directions without peak or burst settings.",
	native_migration_ip_change: "Confirm allocation of replacement IP addresses on the target host",
	pve_migration_ip_change: "Confirm allocation of replacement IP addresses on the target host",
	pve_migration_ip_change_offline: "Changing IPs requires an offline migration",
	pve_migration_ip_change_unsupported: "This instance does not support automatic IP changes",
	virtfusion_version_unknown: "Unable to verify the VirtFusion version. Adoption requires 8.x.",
	virtfusion_version_too_old: "Upgrade VirtFusion to 8.x before adoption.",
	virtfusion_version_unsupported: "Adoption supports VirtFusion 8.x only.",
	virtfusion_native_filters: "The operation cannot preserve this instance's VirtFusion network policy.",
	virtfusion_rules_unavailable: "The effective VirtFusion network policy could not be verified.",
	tenant_firewall_requires_native: "Clear tenant firewall rules and wait for source node confirmation before migrating to PVE.",
	serial_console_busy: "Another session is using the serial console",
	serial_console_unavailable: "The serial console could not be opened",
	capacity_exceeded: "The capacity limit has been reached",
	capability_missing: "The current host does not support this action",
	node_reenrollment_required: "Release signer mismatch. Uninstall the old agent, reinstall it, then run init.",
	node_start_failed: "virtoka-node.service failed to start. Check the service log on the target host.",
	node_state_incompatible: "Node state is incompatible with this release.\nRun sudo virtoka-node-cli reset on the target, then reenroll.",
	node_release_incompatible: "This node release does not support the target. Update the platform and try again.",
	host_offline_confirmation_required: "The node is offline. Remove it anyway?",
	node_initialization_failed: "Host initialization failed. Run sudo virtoka-node-cli init on the target.",
	ssh_authentication_failed: "SSH authentication failed. Check the root password or Ed25519 private key and try again",
	ssh_endpoint_unreachable: "SSH port unreachable. Check the address, port, and firewall.",
	ssh_protocol_invalid: "No SSH service on the target port",
	config_changed: "The configuration changed. Review it again",
	provider_unavailable: "The host backend is unavailable",
	host_unreachable: "The host control channel is unavailable",
	operation_uncertain: "The operation outcome requires review",
	secret_expired: "The credential has expired",
	maintenance_mode: "The platform is under maintenance",
	not_ready: "The platform is not ready",
	update_running: "A software update is already running",
	already_current: "The selected version is already installed",
	update_unavailable: "The software update service is unavailable. Check the update executor",
	rate_limited: "Too many requests. Try again later",
	internal_error: "The service is unavailable",
};

function isWrite(method: string) {
  return method === "POST" || method === "PUT" || method === "PATCH" || method === "DELETE";
}

function readCookie(name: string) {
  const prefix = name + "=";
  for (const part of document.cookie.split(";")) {
    const value = part.trim();
    if (value.startsWith(prefix)) {
      try {
        return decodeURIComponent(value.slice(prefix.length));
      } catch {
        return "";
      }
    }
  }
  return "";
}

async function responseError(response: Response) {
  const fallback = response.statusText || "HTTP " + response.status;
  try {
    const payload = (await response.json()) as {
      error?: { code?: unknown; message?: unknown; request_id?: unknown };
    };
    const value = payload.error ?? {};
    return new ApiError(
      response.status,
      typeof value.code === "string" ? value.code : "internal_error",
      typeof value.message === "string" ? value.message : fallback,
      typeof value.request_id === "string" ? value.request_id : "",
    );
  } catch {
    return new ApiError(response.status, "internal_error", fallback);
  }
}
