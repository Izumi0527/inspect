import { api, ApiClientError } from "@/lib/api-client";
import {
  Device,
  DeviceListQuery,
  BulkActionType,
  BulkActionParams,
  BulkOperationResult,
  DeviceImportData,
  ImportResult,
  BulkUpdateParams,
  DeviceProbeResult,
  DeviceBatchProbeResponse,
  DeviceSNMPExtensions,
  DeviceGroupItem,
  CreateDeviceGroupPayload,
  UpdateDeviceGroupPayload,
  DeleteDeviceGroupOnNonEmpty,
} from "../types";

export const DEVICE_GROUPS_QUERY_KEY = ["device-groups"] as const;
import { ApiResponse } from "@/lib/types/api-response.types";
import { normalizeTopologyRole } from "@/utils/topologyRoles";
import type {
  CreateDevicePayload,
  DevicePayload,
} from "../utils/deviceFormMapper";

interface DeviceDto {
  id: number;
  name: string;
  ip_address: string;
  device_type: string;
  topology_role?: string;
  topology_role_manual?: boolean;
  vendor?: string;
  model?: string;
  serial_number?: string;
  firmware_version?: string;
  group_id?: number | null;
  status?: string;
  is_active?: boolean;
  location?: string;
  last_seen?: string;
  uptime?: number | string;
  cpu_usage?: number;
  memory_usage?: number;
  network_traffic?: number;
  alert_count?: number;
  description?: string;
  snmp_community?: string;
  snmp_version?: string;
  snmp_port?: number | null;
  cli_protocol?: string;
  ssh_username?: string;
  ssh_password?: string;
  ssh_port?: number | null;
  telnet_username?: string;
  telnet_port?: number | null;
  enable_password?: string;
  icmp_status?: string | null;
  snmp_status?: string | null;
  response_time?: number | null;
  last_probe_time?: string | null;
  temperature?: number | null;
  tags?: Record<string, unknown> | string | null;
  created_at?: string;
  updated_at?: string;
}

interface DeviceListDto {
  devices?: DeviceDto[];
  total?: number;
  page?: number;
  page_size?: number;
}

interface BulkActionResponseDto {
  success?: boolean;
  processed_count?: number;
  failed_count?: number;
  errors?: Array<{
    device_id?: number;
    device_name?: string;
    error?: string;
  }>;
  message?: string;
}

interface ImportResponseDto {
  success?: boolean;
  imported_count?: number;
  skipped_count?: number;
  errors?: Array<{
    row?: number;
    data?: DeviceDto;
    error?: string;
  }>;
  message?: string;
}

interface DeviceCreateRequestDto {
  name: string;
  ip_address: string;
  device_type: string;
  topology_role?: string;
  vendor: string;
  model?: string;
  location?: string;
  group_id?: number;
  snmp_community?: string;
  snmp_version?: string;
  snmp_port?: number;
  cli_protocol?: string;
  ssh_username?: string;
  ssh_password?: string;
  ssh_port?: number;
  telnet_username?: string;
  telnet_password?: string;
  telnet_port?: number;
  enable_password?: string;
  description?: string;
  tags?: Record<string, unknown> | string | null;
}

interface DeviceBatchImportResponseDto {
  message?: string;
  imported_count?: number;
  skipped_count?: number;
  imported_devices?: DeviceDto[];
  skipped_devices?: Array<{
    ip_address?: string;
    reason?: string;
  }>;
}

const isObject = (value: unknown): value is Record<string, unknown> =>
  typeof value === "object" && value !== null;

const unwrapPayload = <T>(payload: unknown): T | undefined => {
  if (isObject(payload)) {
    if ("success" in payload) {
      // 仅在 success=true 时解包 data，避免把失败响应当成业务数据继续解析
      if (payload.success === true && "data" in payload) {
        return unwrapPayload<T>(payload.data);
      }
      return payload as T;
    }
    if ("data" in payload) {
      return unwrapPayload<T>(payload.data);
    }
  }
  return payload as T;
};

// 兼容：部分接口未来可能统一为 ApiResponse 包装；此处优先取 data，避免联调因响应外层变化而中断。
const unwrapMaybeApiResponseData = (payload: unknown): unknown => {
  if (isApiResponse<unknown>(payload)) {
    return (payload as ApiResponse<unknown>).data;
  }
  return unwrapPayload<unknown>(payload) ?? payload;
};

const isDeviceDto = (candidate: unknown): candidate is DeviceDto =>
  isObject(candidate) &&
  typeof candidate.id === "number" &&
  typeof candidate.name === "string" &&
  typeof candidate.ip_address === "string";

const isDeviceProbeResult = (candidate: unknown): candidate is DeviceProbeResult =>
  isObject(candidate) &&
  typeof candidate.device_id === "number" &&
  typeof candidate.ip_address === "string" &&
  typeof candidate.icmp_reachable === "boolean" &&
  typeof candidate.snmp_reachable === "boolean" &&
  typeof candidate.probed_at === "string";

const isDeviceBatchProbeResponse = (
  candidate: unknown,
): candidate is DeviceBatchProbeResponse =>
  isObject(candidate) &&
  typeof candidate.total === "number" &&
  typeof candidate.probed === "number" &&
  Array.isArray(candidate.results);

const isApiResponse = <T>(candidate: unknown): candidate is ApiResponse<T> =>
  typeof candidate === "object" &&
  candidate !== null &&
  "success" in (candidate as Record<string, unknown>) &&
  "data" in (candidate as Record<string, unknown>);

const isDeviceBatchImportResponse = (
  candidate: unknown,
): candidate is DeviceBatchImportResponseDto =>
  isObject(candidate) &&
  typeof (candidate as Record<string, unknown>).imported_count === "number" &&
  typeof (candidate as Record<string, unknown>).skipped_count === "number";

interface FastApiValidationErrorItem {
  loc?: unknown;
  msg?: unknown;
  type?: unknown;
}

const parseFastApiValidationErrors = (
  detail: unknown,
  devices: DeviceImportData[],
): { message: string; errors: ImportResult["errors"] } => {
  if (!Array.isArray(detail)) {
    return {
      message: "设备导入失败：数据校验未通过",
      errors: devices
        .slice(0, 1)
        .map((data) => ({ row: 0, data, error: "数据校验未通过" })),
    };
  }

  const fieldLabels: Record<string, string> = {
    name: "设备名称",
    ip_address: "IP 地址",
    device_type: "设备类型",
    vendor: "厂商",
    snmp_community: "SNMP 团体字符串",
    ssh_username: "SSH 用户名",
    ssh_password: "SSH 密码",
  };

  const indexedMessages = new Map<number, string[]>();
  const generalMessages: string[] = [];

  for (const item of detail) {
    const candidate = item as FastApiValidationErrorItem;
    const loc = candidate?.loc;
    const msg =
      typeof candidate?.msg === "string" ? candidate.msg : "数据校验失败";

    if (Array.isArray(loc)) {
      const devicesPos = loc.findIndex((part) => part === "devices");
      const maybeIndex = devicesPos >= 0 ? loc[devicesPos + 1] : undefined;
      const maybeField = devicesPos >= 0 ? loc[devicesPos + 2] : undefined;

      if (typeof maybeIndex === "number") {
        const fieldKey = typeof maybeField === "string" ? maybeField : "";
        const label = fieldLabels[fieldKey] ?? fieldKey ?? "";
        const finalMsg = label ? `${label}：${msg}` : msg;
        const existing = indexedMessages.get(maybeIndex) ?? [];
        existing.push(finalMsg);
        indexedMessages.set(maybeIndex, existing);
        continue;
      }
    }

    generalMessages.push(msg);
  }

  const errors: ImportResult["errors"] = [];

  for (const [index, messages] of indexedMessages.entries()) {
    const data =
      devices[index] ??
      devices[0] ??
      ({ name: "", ip: "", device_type: "switch" } as DeviceImportData);

    errors.push({
      row: index + 2,
      data,
      error: Array.from(new Set(messages)).join("；"),
    });
  }

  if (errors.length === 0) {
    errors.push(
      ...devices.slice(0, 1).map((data) => ({
        row: 0,
        data,
        error: generalMessages[0] ?? "数据校验未通过",
      })),
    );
  }

  return {
    message: "设备导入失败：数据校验未通过",
    errors,
  };
};

const mapImportDeviceTypeToBackend = (
  value: DeviceImportData["device_type"],
): string => {
  // 后端模型/枚举使用 ap；前端使用 wireless_ap
  if (value === "wireless_ap") return "ap";
  return value;
};

const mapImportDeviceToBackendCreate = (
  device: DeviceImportData,
): DeviceCreateRequestDto => {
  const vendor = typeof device.vendor === "string" ? device.vendor.trim() : "";
  const cliProtocol = device.cli_protocol ?? "none";
  const snmpVersion = device.snmp_version ?? "v2c";
  const snmpPort = device.snmp_port ?? 161;
  const sshPort = device.ssh_port ?? 22;
  const telnetPort = device.telnet_port ?? 23;

  // 与单台新增（deviceFormMapper.buildCommonPayload）保持同一份结构：顶层列供探测/采集
  // 读取，tags 供编辑表单回填协议/端口/版本。旧实现只发顶层凭据不发协议与 tags，
  // 导入的设备在编辑页显示为"无 CLI"，保存一次即把 SSH 用户名抹掉。
  const request: DeviceCreateRequestDto = {
    name: device.name,
    ip_address: device.ip.trim(),
    device_type: mapImportDeviceTypeToBackend(device.device_type),
    vendor: vendor || "other",
    location: device.location?.trim() || undefined,
    description: device.description?.trim() || undefined,
    snmp_version: snmpVersion === "v3" ? "3" : "2c",
    snmp_port: snmpPort,
    snmp_community:
      snmpVersion === "v3" ? undefined : device.snmp_community?.trim() || undefined,
    cli_protocol: cliProtocol,
    tags: {
      cli_config: {
        cli_protocol: cliProtocol,
        ssh_config:
          cliProtocol === "ssh"
            ? {
                username: device.ssh_username?.trim() || undefined,
                port: sshPort,
                use_key_auth: false,
                password: device.ssh_password || undefined,
              }
            : undefined,
        telnet_config:
          cliProtocol === "telnet"
            ? {
                username: device.telnet_username?.trim() || undefined,
                port: telnetPort,
                password: device.telnet_password || undefined,
                enable_password: device.enable_password || undefined,
              }
            : undefined,
      },
      snmp_config: {
        version: snmpVersion,
        port: snmpPort,
        v2c_config:
          snmpVersion === "v3"
            ? undefined
            : { community: device.snmp_community?.trim() || undefined },
      },
    },
  };

  if (cliProtocol === "ssh") {
    request.ssh_username = device.ssh_username?.trim() || undefined;
    request.ssh_password = device.ssh_password || undefined;
    request.ssh_port = sshPort;
  } else if (cliProtocol === "telnet") {
    request.telnet_username = device.telnet_username?.trim() || undefined;
    request.telnet_password = device.telnet_password || undefined;
    request.telnet_port = telnetPort;
    request.enable_password = device.enable_password || undefined;
  }

  const topologyRole = device.topology_role?.trim();
  if (topologyRole) {
    request.topology_role = topologyRole;
  }

  return request;
};

const cloneJsonValue = <T>(value: T): T => {
  if (value === null || value === undefined) {
    return value;
  }
  return JSON.parse(JSON.stringify(value)) as T;
};

const toBoolean = (value: unknown): boolean => value === true;

const sanitizeParsedTags = (
  tags: Record<string, unknown> | null,
): Record<string, unknown> | null => {
  if (!tags) return null;

  const cloned = cloneJsonValue(tags);
  const cliConfig = cloned.cli_config as Record<string, unknown> | undefined;
  const sshConfig = cliConfig?.ssh_config as
    | Record<string, unknown>
    | undefined;
  const telnetConfig = cliConfig?.telnet_config as
    | Record<string, unknown>
    | undefined;
  const snmpConfig = cloned.snmp_config as Record<string, unknown> | undefined;
  const v2cConfig = snmpConfig?.v2c_config as
    | Record<string, unknown>
    | undefined;
  const v3Config = snmpConfig?.v3_config as Record<string, unknown> | undefined;

  if (sshConfig) {
    delete sshConfig.password;
    delete sshConfig.private_key;
    delete sshConfig.key_passphrase;
  }
  if (telnetConfig) {
    delete telnetConfig.password;
    delete telnetConfig.enable_password;
  }
  if (v2cConfig) {
    delete v2cConfig.community;
    delete v2cConfig.write_community;
  }
  if (v3Config) {
    delete v3Config.auth_password;
    delete v3Config.priv_password;
  }

  return cloned;
};

const mapDevice = (dto: DeviceDto): Device => {
  const normalizedDeviceType = String(dto.device_type ?? "")
    .trim()
    .toLowerCase();
  const mappedDeviceType =
    normalizedDeviceType === "ap" ? "wireless_ap" : normalizedDeviceType;

  const parsedTags = (() => {
    if (!dto.tags) return null;
    if (typeof dto.tags === "string") {
      try {
        return JSON.parse(dto.tags) as Record<string, unknown>;
      } catch {
        return null;
      }
    }
    return dto.tags as Record<string, unknown>;
  })();

  const sanitizedTags = sanitizeParsedTags(parsedTags);
  const cliConfig = sanitizedTags?.cli_config as
    | Record<string, unknown>
    | undefined;
  const snmpConfigFromTags =
    sanitizedTags?.snmp_config as Device["snmp_config"];

  // cli_protocol: 优先使用后端顶层字段，其次从 tags 中读取
  const cliProtocol = (dto.cli_protocol ||
    (cliConfig?.cli_protocol as string) ||
    "none") as Device["cli_protocol"];

  const sshConfigFromTags = cliConfig?.ssh_config as
    | Device["ssh_config"]
    | undefined;
  const sshConfig: Device["ssh_config"] = {
    username: dto.ssh_username || sshConfigFromTags?.username || "",
    password: "",
    port: dto.ssh_port || sshConfigFromTags?.port || 22,
    use_key_auth: sshConfigFromTags?.use_key_auth,
    private_key: "",
    key_passphrase: "",
    password_configured: toBoolean(sshConfigFromTags?.password_configured),
    private_key_configured: toBoolean(
      sshConfigFromTags?.private_key_configured,
    ),
    key_passphrase_configured: toBoolean(
      sshConfigFromTags?.key_passphrase_configured,
    ),
  };

  // telnet_config: 优先从后端顶层字段构建，其次从 tags 中读取
  const telnetConfigFromTags =
    cliConfig?.telnet_config as Device["telnet_config"];
  const telnetConfig: Device["telnet_config"] =
    dto.telnet_username || telnetConfigFromTags?.username
      ? {
          username: dto.telnet_username || telnetConfigFromTags?.username || "",
          password: "",
          port: dto.telnet_port || telnetConfigFromTags?.port || 23,
          enable_password: "",
          password_configured: toBoolean(
            telnetConfigFromTags?.password_configured,
          ),
          enable_password_configured: toBoolean(
            telnetConfigFromTags?.enable_password_configured,
          ),
        }
      : telnetConfigFromTags;

  const snmpConfig: Device["snmp_config"] | undefined = snmpConfigFromTags
    ? {
        ...snmpConfigFromTags,
        port: dto.snmp_port ?? snmpConfigFromTags.port,
        v2c_config: snmpConfigFromTags.v2c_config
          ? {
              community: "",
              write_community: "",
              community_configured: toBoolean(
                snmpConfigFromTags.v2c_config.community_configured,
              ),
              write_community_configured: toBoolean(
                snmpConfigFromTags.v2c_config.write_community_configured,
              ),
            }
          : undefined,
        v3_config: snmpConfigFromTags.v3_config
          ? {
              ...snmpConfigFromTags.v3_config,
              auth_password: "",
              priv_password: "",
              auth_password_configured: toBoolean(
                snmpConfigFromTags.v3_config.auth_password_configured,
              ),
              priv_password_configured: toBoolean(
                snmpConfigFromTags.v3_config.priv_password_configured,
              ),
            }
          : undefined,
      }
    : dto.snmp_port || dto.snmp_version
      ? {
          version: dto.snmp_version === "3" ? "v3" : "v2c",
          port: dto.snmp_port ?? 161,
          v2c_config:
            dto.snmp_version === "3"
              ? undefined
              : {
                  community: "",
                  write_community: "",
                  community_configured: false,
                  write_community_configured: false,
                },
          v3_config:
            dto.snmp_version === "3"
              ? {
                  username: "",
                  security_level: "noAuthNoPriv",
                  auth_password: "",
                  priv_password: "",
                  auth_password_configured: false,
                  priv_password_configured: false,
                }
              : undefined,
        }
      : undefined;

  const normalizedTopologyRole =
    dto.topology_role_manual === true
      ? normalizeTopologyRole(dto.topology_role)
      : undefined;

  return {
    id: dto.id,
    name: dto.name,
    ip: dto.ip_address,
    device_type: mappedDeviceType as Device["device_type"],
    topology_role: normalizedTopologyRole ?? "",
    topology_role_manual: normalizedTopologyRole !== undefined,
    status: (dto.status as Device["status"]) ?? "unknown",
    location: dto.location ?? "",
    last_seen: dto.last_seen ?? "",
    uptime: dto.uptime != null ? String(dto.uptime) : "",
    cpu_usage: dto.cpu_usage,
    memory_usage: dto.memory_usage,
    network_traffic: dto.network_traffic ?? 0,
    alert_count: dto.alert_count ?? 0,
    description: dto.description ?? "",
    vendor: dto.vendor ?? "",
    model: dto.model ?? "",
    serial_number: dto.serial_number ?? "",
    firmware_version: dto.firmware_version ?? "",
    snmp_community: "",
    snmp_version: dto.snmp_version ?? snmpConfig?.version,
    ssh_username: dto.ssh_username ?? "",
    ssh_password: "",
    ssh_port: dto.ssh_port,
    icmp_status: (dto.icmp_status as Device["icmp_status"]) ?? null,
    snmp_status: (dto.snmp_status as Device["snmp_status"]) ?? null,
    response_time: dto.response_time ?? null,
    last_probe_time: dto.last_probe_time ?? null,
    snmp_config: snmpConfig,
    ssh_config: sshConfig,
    telnet_config: telnetConfig,
    cli_protocol: cliProtocol,
    tags: sanitizedTags,
    created_at: dto.created_at,
    updated_at: dto.updated_at,
  };
};

const extractDevices = (payload: unknown): DeviceDto[] => {
  const unwrapped = unwrapPayload<DeviceDto[] | DeviceListDto>(payload);

  if (Array.isArray(unwrapped)) {
    return unwrapped.filter(isDeviceDto);
  }

  if (isObject(unwrapped) && Array.isArray(unwrapped.devices)) {
    return unwrapped.devices.filter(isDeviceDto);
  }

  if (Array.isArray((payload as DeviceListDto | undefined)?.devices)) {
    return ((payload as DeviceListDto).devices ?? []).filter(isDeviceDto);
  }

  return [];
};

const buildQueryString = (filters?: DeviceListQuery) => {
  if (!filters) return "";
  const params = new URLSearchParams();

  if (filters.status) params.append("status", filters.status);
  if (filters.device_type) {
    const normalized = String(filters.device_type).trim().toLowerCase();
    params.append(
      "device_type",
      normalized === "wireless_ap" ? "ap" : normalized,
    );
  }
  if (filters.location) params.append("location", filters.location);
  if (filters.search) params.append("search", filters.search);
  if (filters.page) params.append("page", String(filters.page));
  if (filters.page_size) params.append("page_size", String(filters.page_size));

  const query = params.toString();
  return query ? `?${query}` : "";
};

export interface FetchDevicesResult {
  devices: Device[];
  total: number;
  page: number;
  pageSize: number;
}

export async function fetchDevices(
  filters?: DeviceListQuery,
): Promise<FetchDevicesResult> {
  try {
    const payload = await api.get<unknown>(
      `/devices${buildQueryString(filters)}`,
    );
    const unwrapped = unwrapPayload<unknown>(payload) ?? payload;

    // 格式1: 分页响应 {devices: [...], total: N, page: N, page_size: N}
    if (isObject(unwrapped) && "total" in unwrapped) {
      const obj = unwrapped as Record<string, unknown>;
      const dtos = Array.isArray(obj.devices)
        ? (obj.devices as unknown[]).filter(isDeviceDto)
        : [];
      return {
        devices: dtos.map(mapDevice),
        total: typeof obj.total === "number" ? obj.total : dtos.length,
        page: typeof obj.page === "number" ? obj.page : 1,
        pageSize:
          typeof obj.page_size === "number" ? obj.page_size : dtos.length,
      };
    }

    // 格式2: 兼容旧格式（纯数组）
    const dtos = extractDevices(unwrapped);
    return {
      devices: dtos.map(mapDevice),
      total: dtos.length,
      page: 1,
      pageSize: dtos.length,
    };
  } catch (error) {
    console.error("获取设备列表失败:", error);
    throw error;
  }
}

export async function fetchAllFilteredDevices(
  filters: DeviceListQuery = {},
  max = 1000,
): Promise<{ devices: Device[]; total: number }> {
  const firstRes = await fetchDevices({ ...filters, page: 1, page_size: 200 });
  if (firstRes.total > max) {
    throw new Error("筛选结果超过 1000 台，请缩小筛选范围后再操作");
  }

  const allDevices: Device[] = [...firstRes.devices];
  const total = firstRes.total;

  if (allDevices.length >= total || total === 0) {
    return { devices: allDevices, total };
  }

  const totalPages = Math.ceil(total / 200);
  for (let page = 2; page <= totalPages; page++) {
    const res = await fetchDevices({ ...filters, page, page_size: 200 });
    allDevices.push(...res.devices);
    if (res.devices.length === 0) {
      break;
    }
  }

  return { devices: allDevices, total };
}

export async function fetchDevice(id: number): Promise<Device | null> {
  try {
    const payload = await api.get<unknown>(`/devices/${id}`);

    // 兼容两种响应格式
    if (isObject(payload)) {
      // 格式1: 标准 ApiResponse<DeviceDto>
      if (isApiResponse<DeviceDto>(payload)) {
        if (payload.success && payload.data) {
          return mapDevice(payload.data);
        }
        return null;
      }

      // 格式2: 直接返回设备对象 (后端当前格式)
      if (isDeviceDto(payload)) {
        return mapDevice(payload);
      }
    }

    return null;
  } catch (error) {
    console.error("获取设备详情失败:", error);
    return null;
  }
}

export async function createDevice(
  device: CreateDevicePayload,
): Promise<Device> {
  const payload = await api.post<unknown>("/devices", device);

  // 兼容两种响应格式
  if (isObject(payload)) {
    // 格式1: 标准 ApiResponse<DeviceDto>
    if ("success" in payload && "data" in payload) {
      const apiResponse = payload as unknown as ApiResponse<DeviceDto>;
      if (apiResponse.success && apiResponse.data) {
        return mapDevice(apiResponse.data);
      }
      throw new Error(apiResponse.message || "创建设备失败");
    }

    // 格式2: 直接返回设备对象 (后端当前格式)
    if (isDeviceDto(payload)) {
      return mapDevice(payload);
    }
  }

  throw new Error("创建设备失败：响应格式不正确");
}

export async function updateDevice(
  id: number,
  updates: DevicePayload,
): Promise<Device> {
  const payload = await api.put<unknown>(`/devices/${id}`, updates);

  // 兼容两种响应格式
  if (isObject(payload)) {
    // 格式1: 标准 ApiResponse<DeviceDto>
    if ("success" in payload && "data" in payload) {
      const apiResponse = payload as unknown as ApiResponse<DeviceDto>;
      if (apiResponse.success && apiResponse.data) {
        return mapDevice(apiResponse.data);
      }
      throw new Error(apiResponse.message || "更新设备失败");
    }

    // 格式2: 直接返回设备对象 (后端当前格式)
    if (isDeviceDto(payload)) {
      return mapDevice(payload);
    }
  }

  throw new Error("更新设备失败：响应格式不正确");
}

export async function deleteDevice(id: number): Promise<boolean> {
  const payload = await api.delete<unknown>(`/devices/${id}`);

  // 兼容两种响应格式
  if (isObject(payload)) {
    // 格式1: 标准 ApiResponse
    if (isApiResponse<unknown>(payload)) {
      return payload.success;
    }

    // 格式2: 直接返回 {success: boolean} 或其他对象
    // DELETE 成功通常返回 204 No Content 或 200 OK，没有响应体
    // 如果能执行到这里说明请求成功了
    return true;
  }

  // 如果 payload 为空（204 No Content），也视为成功
  if (payload === null || payload === undefined || payload === "") {
    return true;
  }

  return false;
}

export async function batchDeleteDevices(deviceIds: number[]): Promise<{
  success: boolean;
  message: string;
  deleted_count: number;
  failed_count: number;
  failed_items?: Array<{
    device_id: number;
    error: string;
  }>;
}> {
  const payload = await api.post<unknown>("/devices/batch-delete", deviceIds);
  const unwrapped = unwrapMaybeApiResponseData(payload);
  const envelopeMessage =
    isApiResponse<unknown>(payload) && typeof payload.message === "string"
      ? payload.message
      : "";
  const envelopeSuccess =
    isApiResponse<unknown>(payload) && typeof payload.success === "boolean"
      ? payload.success
      : undefined;

  if (isObject(unwrapped)) {
    const failedItemsRaw = (unwrapped as Record<string, unknown>).failed_items;
    const failedItems = Array.isArray(failedItemsRaw)
      ? failedItemsRaw
          .map((item) => {
            if (!isObject(item)) return null;
            return {
              device_id: Number((item as Record<string, unknown>).device_id ?? 0),
              error: String((item as Record<string, unknown>).error ?? ""),
            };
          })
          .filter(
            (item): item is { device_id: number; error: string } => item !== null,
          )
      : undefined;

    const rawSuccess =
      typeof (unwrapped as Record<string, unknown>).success === "boolean"
        ? ((unwrapped as Record<string, unknown>).success as boolean)
        : envelopeSuccess ?? false;

    return {
      success: rawSuccess,
      message: String(
        (unwrapped as Record<string, unknown>).message ??
          envelopeMessage ??
          "批量删除完成",
      ),
      deleted_count: Number(
        (unwrapped as Record<string, unknown>).deleted_count ?? 0,
      ),
      failed_count: Number(
        (unwrapped as Record<string, unknown>).failed_count ?? 0,
      ),
      failed_items: failedItems,
    };
  }

  return {
    success: false,
    message: "批量删除失败",
    deleted_count: 0,
    failed_count: deviceIds.length,
    failed_items: undefined,
  };
}

const performBulkAction = async (
  endpoint: string,
  body: Record<string, unknown>,
): Promise<BulkOperationResult> => {
  const payload = await api.post<ApiResponse<BulkActionResponseDto>>(
    endpoint,
    body,
  );
  if (payload.success && payload.data?.success !== false) {
    return {
      success: true,
      processed_count: payload.data?.processed_count ?? 0,
      failed_count: payload.data?.failed_count ?? 0,
      errors:
        payload.data?.errors?.map((error) => ({
          device_id: error.device_id,
          device_name: error.device_name,
          error: error.error ?? "未知错误",
        })) ?? [],
      message: payload.message ?? "操作成功",
    };
  }

  const message = payload.message ?? payload.data?.message ?? "操作失败";
  return {
    success: false,
    processed_count: payload.data?.processed_count ?? 0,
    failed_count: payload.data?.failed_count ?? 0,
    errors:
      payload.data?.errors?.map((error) => ({
        device_id: error.device_id,
        device_name: error.device_name,
        error: error.error ?? message,
      })) ?? [],
    message,
  };
};

export async function bulkDeviceAction(
  action: BulkActionType,
  params?: BulkActionParams,
): Promise<BulkOperationResult> {
  return performBulkAction("/devices/bulk-action", {
    action,
    ...(params ?? {}),
  });
}

export async function bulkUpdateDevices(
  params: BulkUpdateParams,
): Promise<BulkOperationResult> {
  return performBulkAction("/devices/batch-update", { ...params });
}

export async function bulkImportDevices(
  devices: DeviceImportData[],
): Promise<ImportResult> {
  try {
    const requestDevices = devices.map(mapImportDeviceToBackendCreate);

    const payload = await api.post<unknown>("/devices/batch-import", {
      devices: requestDevices,
      auto_detect: true,
      skip_duplicates: true,
    });

    const unwrapped = unwrapPayload<unknown>(payload) ?? payload;

    // 优先匹配后端当前实现：直出 DeviceBatchImportResponse（无 ApiResponse 包装）
    if (isDeviceBatchImportResponse(unwrapped)) {
      const skipped = unwrapped.skipped_devices ?? [];
      const errors = skipped.map((item, index) => {
        const ipAddress = item.ip_address?.trim() ?? "";
        const matched = devices.find((d) => d.ip.trim() === ipAddress);
        const fallback =
          devices[0] ??
          ({
            name: "",
            ip: ipAddress,
            device_type: "switch",
          } as DeviceImportData);

        return {
          row: index + 1,
          data: matched ?? fallback,
          error: item.reason ?? "已跳过",
        };
      });

      return {
        success: true,
        imported_count: unwrapped.imported_count ?? 0,
        skipped_count: unwrapped.skipped_count ?? 0,
        errors,
        message: unwrapped.message ?? "设备导入完成",
      };
    }

    // 兼容：后端若返回 ImportResponseDto 或使用 ApiResponse 包装
    if (
      isObject(unwrapped) &&
      ("imported_count" in unwrapped || "skipped_count" in unwrapped)
    ) {
      const response = unwrapped as ImportResponseDto;
      const errors =
        response.errors?.map((error, index) => ({
          row: error.row ?? index + 1,
          data:
            devices[error.row ?? 0] ??
            devices[0] ??
            ({ name: "", ip: "", device_type: "switch" } as DeviceImportData),
          error: error.error ?? "导入失败",
        })) ?? [];

      return {
        success: response.success ?? true,
        imported_count: response.imported_count ?? 0,
        skipped_count: response.skipped_count ?? 0,
        errors,
        message: response.message ?? "设备导入完成",
      };
    }

    return {
      success: false,
      imported_count: 0,
      skipped_count: 0,
      errors: devices.slice(0, 1).map((data) => ({
        row: 0,
        data,
        error: "设备导入失败：响应格式不正确",
      })),
      message: "设备导入失败",
    };
  } catch (error) {
    console.error("设备导入失败:", error);

    if (error instanceof ApiClientError) {
      if (error.status === 422) {
        const parsed = parseFastApiValidationErrors(error.detail, devices);
        return {
          success: false,
          imported_count: 0,
          skipped_count: 0,
          errors: parsed.errors,
          message: parsed.message,
        };
      }

      return {
        success: false,
        imported_count: 0,
        skipped_count: 0,
        errors: devices.slice(0, 1).map((data) => ({
          row: 0,
          data,
          error: error.message,
        })),
        message: error.message,
      };
    }

    return {
      success: false,
      imported_count: 0,
      skipped_count: 0,
      errors: devices.slice(0, 1).map((data) => ({
        row: 0,
        data,
        error: error instanceof Error ? error.message : "导入失败",
      })),
      message: "设备导入失败",
    };
  }
}

export async function fetchDeviceStats(): Promise<Record<string, unknown>> {
  // 注意: 后端实际路由是 /devices/statistics 而不是 /devices/stats
  const payload = await api.get<unknown>("/devices/statistics");

  // 兼容两种响应格式
  if (isObject(payload)) {
    // 格式1: 标准 ApiResponse
    if ("success" in payload && "data" in payload) {
      const apiResponse = payload as unknown as ApiResponse<
        Record<string, unknown>
      >;
      if (apiResponse.success && apiResponse.data) {
        return apiResponse.data;
      }
      throw new Error(apiResponse.message || "获取设备统计失败");
    }

    // 格式2: 直接返回统计对象 (后端当前格式)
    return payload as Record<string, unknown>;
  }

  throw new Error("获取设备统计失败：响应格式不正确");
}

/** 所选设备的巡检记录总数，供删除确认框提示删除影响。后端返回裸对象 { count }。 */
export async function fetchDeviceInspectionCount(deviceIds: number[]): Promise<number> {
  const payload = await api.get<unknown>(
    `/devices/inspection-count?ids=${deviceIds.join(",")}`
  );
  return isObject(payload) && typeof payload.count === "number" ? payload.count : 0;
}

export async function healthCheckDevice(
  id: number,
  options?: { updateStatus?: boolean },
): Promise<Record<string, unknown>> {
  const endpoint = appendQuery(`/devices/${id}/health-check`, {
    update_status: options?.updateStatus ?? true,
  });
  const payload = await api.post<unknown>(endpoint);

  // 兼容两种响应格式
  if (isObject(payload)) {
    // 格式1: 标准 ApiResponse
    if ("success" in payload && "data" in payload) {
      const apiResponse = payload as unknown as ApiResponse<
        Record<string, unknown>
      >;
      if (apiResponse.success) {
        return apiResponse.data ?? {};
      }
      throw new Error(apiResponse.message || "设备健康检查失败");
    }

    // 格式2: 直接返回健康检查结果对象 (后端当前格式)
    return payload as Record<string, unknown>;
  }

  return {};
}

export interface CliTestResult {
  success: boolean;
  message: string;
  latency_ms: number;
}

// testCliConnection 测试设备 CLI（SSH/Telnet）连接连通性。
// 使用弹窗当前填写的参数，支持新增/未保存设备；编辑已有设备时密码/私钥留空可传 device_id 回退取库内凭据。
export async function testCliConnection(req: {
  device_id?: number;
  protocol: "ssh" | "telnet";
  host: string;
  port?: number;
  username: string;
  password?: string;
  enable_password?: string;
  private_key?: string;
  key_passphrase?: string;
}): Promise<CliTestResult> {
  // cli-test 后端最长约 8s（telnet 登录探测含超时）；前端给更长超时确保后端先返回结果，
  // 避免前端默认 10s 超时先触发、把“后端仍在测”误判为连接失败。
  const payload = await api.post<unknown>("/devices/cli-test", req, { timeout: 15000 });
  if (isObject(payload)) {
    if ("success" in payload && "data" in payload) {
      const apiResponse = payload as unknown as ApiResponse<CliTestResult>;
      if (apiResponse.success) {
        return apiResponse.data as CliTestResult;
      }
      throw new Error(apiResponse.message || "连接测试失败");
    }
    return payload as unknown as CliTestResult;
  }
  throw new Error("连接测试响应格式不正确");
}

export async function fetchDevicePerformance(
  id: number,
  timeRange?: string,
): Promise<Record<string, unknown>> {
  const endpoint = appendQuery(
    `/devices/${id}/performance`,
    timeRange ? { time_range: timeRange } : undefined,
  );
  const payload = await api.get<unknown>(endpoint);

  // 兼容两种响应格式
  if (isObject(payload)) {
    // 格式1: 标准 ApiResponse
    if ("success" in payload && "data" in payload) {
      const apiResponse = payload as unknown as ApiResponse<
        Record<string, unknown>
      >;
      if (apiResponse.success && apiResponse.data) {
        return apiResponse.data;
      }
      throw new Error(apiResponse.message || "获取设备性能数据失败");
    }

    // 格式2: 直接返回性能数据对象 (后端当前格式)
    return payload as Record<string, unknown>;
  }

  throw new Error("获取设备性能数据失败：响应格式不正确");
}

// SSH 主机密钥指纹（TOFU 首次信任）：各 SSH 连接点首次连接某算法的主机密钥时
// 记录，按算法各一条（同一设备可有多把不同算法的密钥）。指纹变化会拒绝连接；
// 确认设备密钥合法变更（设备重置/更换）后可重置，重置后下一次连接重新记录。
export interface DeviceSSHHostKeyRecord {
  fingerprint: string;
  algorithm: string;
  created_at: string | null;
  updated_at: string | null;
}

export interface DeviceSSHHostKeyInfo {
  device_id: number;
  records: DeviceSSHHostKeyRecord[];
}

const normalizeDeviceSSHHostKeyRecord = (
  candidate: unknown,
): DeviceSSHHostKeyRecord | null => {
  if (!isObject(candidate)) {
    return null;
  }
  if (typeof candidate.fingerprint !== "string" || typeof candidate.algorithm !== "string") {
    return null;
  }
  return {
    fingerprint: candidate.fingerprint,
    algorithm: candidate.algorithm,
    created_at:
      typeof candidate.created_at === "string" ? candidate.created_at : null,
    updated_at:
      typeof candidate.updated_at === "string" ? candidate.updated_at : null,
  };
};

const normalizeDeviceSSHHostKey = (
  deviceId: number,
  payload: unknown,
): DeviceSSHHostKeyInfo => {
  if (!isObject(payload)) {
    return { device_id: deviceId, records: [] };
  }
  const records = Array.isArray(payload.records)
    ? payload.records
        .map(normalizeDeviceSSHHostKeyRecord)
        .filter((record): record is DeviceSSHHostKeyRecord => record !== null)
    : [];
  return {
    device_id:
      typeof payload.device_id === "number" ? payload.device_id : deviceId,
    records,
  };
};

export async function fetchDeviceSSHHostKey(
  id: number,
): Promise<DeviceSSHHostKeyInfo> {
  const payload = await api.get<unknown>(`/devices/${id}/ssh-host-key`);
  return normalizeDeviceSSHHostKey(id, unwrapMaybeApiResponseData(payload));
}

export async function resetDeviceSSHHostKey(
  id: number,
): Promise<{ device_id: number; deleted: boolean }> {
  const payload = await api.delete<unknown>(`/devices/${id}/ssh-host-key`);
  const unwrapped = unwrapMaybeApiResponseData(payload);
  if (isObject(unwrapped) && typeof unwrapped.deleted === "boolean") {
    return {
      device_id:
        typeof unwrapped.device_id === "number" ? unwrapped.device_id : id,
      deleted: unwrapped.deleted,
    };
  }
  // 重置是幂等操作：请求成功即视为已重置（deleted 仅为信息性字段）。
  return { device_id: id, deleted: true };
}

const isSNMPBGPNeighbor = (
  candidate: unknown,
): candidate is DeviceSNMPExtensions["bgp_peers"][number] =>
  isObject(candidate) && typeof candidate.index === "string";

const isSNMPOpticalTransceiver = (
  candidate: unknown,
): candidate is DeviceSNMPExtensions["optical_transceivers"][number] =>
  isObject(candidate) && typeof candidate.index === "string";

const normalizeDeviceSNMPExtensions = (
  deviceId: number,
  payload: unknown,
): DeviceSNMPExtensions => {
  if (!isObject(payload)) {
    return {
      device_id: deviceId,
      timestamp: null,
      bgp_peers: [],
      optical_transceivers: [],
    };
  }

  const bgpPeers = Array.isArray(payload.bgp_peers)
    ? payload.bgp_peers.filter(isSNMPBGPNeighbor)
    : [];
  const opticalTransceivers = Array.isArray(payload.optical_transceivers)
    ? payload.optical_transceivers.filter(isSNMPOpticalTransceiver)
    : [];

  return {
    device_id:
      typeof payload.device_id === "number" ? payload.device_id : deviceId,
    timestamp:
      typeof payload.timestamp === "string" ? payload.timestamp : null,
    bgp_peers: bgpPeers,
    optical_transceivers: opticalTransceivers,
  };
};

export async function fetchDeviceSNMPExtensions(
  id: number,
): Promise<DeviceSNMPExtensions> {
  const payload = await api.get<unknown>(`/monitoring/devices/${id}/snmp-extensions`);
  return normalizeDeviceSNMPExtensions(id, unwrapMaybeApiResponseData(payload));
}

const appendQuery = (
  endpoint: string,
  params?: Record<string, string | number | boolean | undefined>,
) => {
  if (!params) return endpoint;
  const searchParams = new URLSearchParams();
  Object.entries(params).forEach(([key, value]) => {
    if (value !== undefined) {
      searchParams.append(key, String(value));
    }
  });
  const query = searchParams.toString();
  return query ? `${endpoint}?${query}` : endpoint;
};

// 探测请求超时须覆盖后端最坏耗时，否则 httpClient 默认 10s 会先 abort，把后端已算出
// 的 ICMP 结果与错误原因一起吞掉，用户只看到「探测失败」。后端 ProbeDevice 要等
// ICMP（ping -W 3）与 SNMP（probeSNMP Timeout 5s × (1+2 次重试)）都结束，单设备最坏约 15s。
const PROBE_WORST_CASE_MS = 15000;
const PROBE_TIMEOUT_MS = PROBE_WORST_CASE_MS * 2;
// 批量探测按并发轮次放大：每轮最坏 15s，外加 10s 处理余量；封顶 2 分钟避免大批量挂成永久等待。
const BATCH_PROBE_TIMEOUT_MAX_MS = 120000;
const BATCH_PROBE_TIMEOUT_SLACK_MS = 10000;

export const batchProbeTimeoutMs = (deviceCount: number, maxConcurrent: number): number => {
  const rounds = Math.max(1, Math.ceil(deviceCount / Math.max(1, maxConcurrent)));
  return Math.min(BATCH_PROBE_TIMEOUT_MAX_MS, rounds * PROBE_WORST_CASE_MS + BATCH_PROBE_TIMEOUT_SLACK_MS);
};

/**
 * 探测单个设备的连接状态
 */
export async function probeDevice(
  deviceId: number,
  options?: { updateStatus?: boolean },
): Promise<DeviceProbeResult> {
  try {
    const endpoint = appendQuery(`/devices/${deviceId}/probe`, {
      update_status: options?.updateStatus ?? true,
    });
    const payload = await api.post<unknown>(endpoint, undefined, { timeout: PROBE_TIMEOUT_MS });
    const unwrapped = unwrapMaybeApiResponseData(payload);
    if (isDeviceProbeResult(unwrapped)) {
      return unwrapped;
    }
    throw new Error("探测设备失败：响应格式不正确");
  } catch (error) {
    if (error instanceof ApiClientError) {
      throw new Error(error.message || "探测设备失败");
    }
    throw error;
  }
}

/**
 * 批量探测设备连接状态
 */
export async function batchProbeDevices(
  deviceIds: number[],
  options?: { maxConcurrent?: number; updateStatus?: boolean },
): Promise<DeviceBatchProbeResponse> {
  try {
    const maxConcurrent = options?.maxConcurrent ?? 20;
    const endpoint = appendQuery("/devices/batch-probe", {
      update_status: options?.updateStatus ?? true,
    });
    const payload = await api.post<unknown>(
      endpoint,
      {
        device_ids: deviceIds,
        max_concurrent: maxConcurrent,
      },
      { timeout: batchProbeTimeoutMs(deviceIds.length, maxConcurrent) },
    );
    const unwrapped = unwrapMaybeApiResponseData(payload);
    if (isDeviceBatchProbeResponse(unwrapped)) {
      return unwrapped;
    }
    throw new Error("批量探测设备失败：响应格式不正确");
  } catch (error) {
    if (error instanceof ApiClientError) {
      throw new Error(error.message || "批量探测设备失败");
    }
    throw error;
  }
}

const normalizeDeviceGroup = (candidate: unknown): DeviceGroupItem | null => {
  if (!isObject(candidate)) return null;
  if (typeof candidate.id !== "number" || typeof candidate.name !== "string") {
    return null;
  }
  return {
    id: candidate.id,
    name: candidate.name,
    description:
      typeof candidate.description === "string"
        ? candidate.description
        : candidate.description === null
          ? null
          : undefined,
    parent_id:
      typeof candidate.parent_id === "number" && Number.isFinite(candidate.parent_id)
        ? candidate.parent_id
        : null,
    is_active:
      typeof candidate.is_active === "boolean" ? candidate.is_active : undefined,
    device_count:
      typeof candidate.device_count === "number" && Number.isFinite(candidate.device_count)
        ? candidate.device_count
        : 0,
    online_count:
      typeof candidate.online_count === "number" && Number.isFinite(candidate.online_count)
        ? candidate.online_count
        : 0,
    alert_count:
      typeof candidate.alert_count === "number" && Number.isFinite(candidate.alert_count)
        ? candidate.alert_count
        : 0,
    alerts_limited_by_permission:
      candidate.alerts_limited_by_permission === true ||
      candidate.limitedByPermission === true,
    created_at:
      typeof candidate.created_at === "string" ? candidate.created_at : undefined,
    updated_at:
      typeof candidate.updated_at === "string" ? candidate.updated_at : undefined,
  };
};

const extractDeviceGroup = (payload: unknown): DeviceGroupItem | null => {
  const unwrapped = unwrapMaybeApiResponseData(payload);
  const direct = normalizeDeviceGroup(unwrapped);
  if (direct) return direct;
  if (isObject(unwrapped) && "group" in unwrapped) {
    return normalizeDeviceGroup(unwrapped.group);
  }
  return null;
};

export async function getDeviceGroups(): Promise<DeviceGroupItem[]> {
  const payload = await api.get<unknown>("/devices/groups");
  const unwrapped = unwrapMaybeApiResponseData(payload);
  const rawList = Array.isArray(unwrapped)
    ? unwrapped
    : isObject(unwrapped) && Array.isArray(unwrapped.groups)
      ? unwrapped.groups
      : isObject(unwrapped) && Array.isArray(unwrapped.items)
        ? unwrapped.items
        : [];
  return rawList
    .map(normalizeDeviceGroup)
    .filter((item): item is DeviceGroupItem => item !== null);
}

export async function createDeviceGroup(
  data: CreateDeviceGroupPayload,
): Promise<DeviceGroupItem> {
  const payload = await api.post<unknown>("/devices/groups", data);
  const group = extractDeviceGroup(payload);
  if (!group) {
    throw new Error("创建设备分组失败：响应格式不正确");
  }
  return group;
}

export async function updateDeviceGroup(
  id: number,
  data: UpdateDeviceGroupPayload,
): Promise<DeviceGroupItem> {
  const payload = await api.put<unknown>(`/devices/groups/${id}`, data);
  const group = extractDeviceGroup(payload);
  if (!group) {
    throw new Error("更新设备分组失败：响应格式不正确");
  }
  return group;
}

export async function deleteDeviceGroup(
  id: number,
  onNonEmpty: DeleteDeviceGroupOnNonEmpty = "reject",
): Promise<boolean> {
  await api.delete<unknown>(
    appendQuery(`/devices/groups/${id}`, { on_non_empty: onNonEmpty }),
  );
  return true;
}
