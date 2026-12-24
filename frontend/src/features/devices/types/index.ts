// 设备状态类型
export type DeviceStatus = 'online' | 'offline' | 'warning' | 'maintenance' | 'unknown'

// 设备类型枚举：取值、中文名与巡检模板匹配规则统一定义在 utils/deviceTypes
import type { DeviceType } from '@/utils/deviceTypes'
import type { TopologyRole } from '@/utils/topologyRoles'
export type { DeviceType, TopologyRole }

// 设备厂商枚举（支持 Huawei / FutureMatrix / H3C / Qianxin，other 作为兜底）
export type DeviceVendor =
  | 'huawei'
  | 'futurematrix'
  | 'h3c'
  | 'qianxin'
  | 'other'

// CLI连接协议类型
export type CLIProtocol = 'ssh' | 'telnet' | 'none'

// SNMP版本类型
export type SNMPVersion = 'v2c' | 'v3'

// SNMPv3安全级别
export type SNMPv3SecurityLevel = 'noAuthNoPriv' | 'authNoPriv' | 'authPriv'

// SNMPv3认证协议
export type SNMPv3AuthProtocol = 'MD5' | 'SHA' | 'SHA224' | 'SHA256' | 'SHA384' | 'SHA512'

// SNMPv3加密协议
export type SNMPv3PrivProtocol = 'DES' | '3DES' | 'AES128' | 'AES192' | 'AES256'

// SSH配置接口
export interface SSHConfig {
  username?: string
  password?: string
  port?: number
  use_key_auth?: boolean
  private_key?: string
  key_passphrase?: string
  password_configured?: boolean
  private_key_configured?: boolean
  key_passphrase_configured?: boolean
}

// Telnet配置接口
export interface TelnetConfig {
  username?: string
  password?: string
  port?: number
  enable_password?: string
  password_configured?: boolean
  enable_password_configured?: boolean
}

// SNMPv2c配置接口
export interface SNMPv2cConfig {
  community: string
  write_community?: string
  community_configured?: boolean
  write_community_configured?: boolean
}

// SNMPv3配置接口
export interface SNMPv3Config {
  username: string
  security_level: SNMPv3SecurityLevel
  auth_protocol?: SNMPv3AuthProtocol
  auth_password?: string
  priv_protocol?: SNMPv3PrivProtocol
  priv_password?: string
  context_name?: string
  auth_password_configured?: boolean
  priv_password_configured?: boolean
}

// SNMP配置接口
export interface SNMPConfig {
  version: SNMPVersion
  port?: number
  v2c_config?: SNMPv2cConfig
  v3_config?: SNMPv3Config
}

export interface SNMPBGPNeighbor {
  index: string
  state?: number
  state_label?: string
  established_time_seconds?: number
  last_error?: string
}

export interface SNMPOpticalTransceiver {
  index: string
  voltage?: number
  voltage_unit?: string
  bias_current?: number
  bias_current_unit?: string
  tx_power?: number
  tx_power_unit?: string
  rx_power?: number
  rx_power_unit?: string
}

export interface DeviceSNMPExtensions {
  device_id: number
  timestamp?: string | null
  bgp_peers: SNMPBGPNeighbor[]
  optical_transceivers: SNMPOpticalTransceiver[]
}

// 高级连接配置接口
export interface AdvancedConfig {
  timeout?: number
  retry?: number
}

// 设备数据接口
export interface Device {
  id: number
  name: string
  ip: string
  ip_address?: string
  device_type: DeviceType
  topology_role?: TopologyRole | ''
  topology_role_manual?: boolean
  status: DeviceStatus
  location: string
  last_seen: string
  uptime: string
  cpu_usage?: number
  memory_usage?: number
  network_traffic?: number
  alert_count?: number
  description?: string

  // 设备档案（由 SNMP 采集自动回填，用户也可手工填写型号）
  model?: string
  serial_number?: string
  firmware_version?: string

  // 探测状态字段
  icmp_status?: 'online' | 'offline' | null
  snmp_status?: 'success' | 'failed' | 'not_configured' | null
  response_time?: number | null  // 响应时间（毫秒）
  last_probe_time?: string | null  // 最后探测时间

  // 连接配置 - 新增字段
  cli_protocol?: CLIProtocol
  ssh_config?: SSHConfig
  telnet_config?: TelnetConfig
  snmp_config?: SNMPConfig
  advanced_config?: AdvancedConfig

  // 兼容性字段- 保持向后兼容
  snmp_community?: string
  snmp_version?: string | null
  ssh_username?: string | null
  ssh_password?: string | null
  vendor?: string
  ssh_port?: number | null
  tags?: Record<string, unknown> | null

  created_at?: string
  updated_at?: string
}

// 设备管理页筛选（仅用于前端 UI 状态）
export interface DeviceUIFilters {
  searchQuery: string
  statusFilter: string
  typeFilter: string
}

// 设备列表查询参数（用于后端 API）
export interface DeviceListQuery {
  status?: string
  device_type?: string
  location?: string
  search?: string
  page?: number
  page_size?: number
}

// 设备统计接口
export interface DeviceSummary {
  total: number
  online: number
  offline: number
  warning: number
  totalAlerts: number
}

// 设备操作类型
export type DeviceAction = 'view' | 'edit' | 'delete' | 'inspect' | 'clone' | 'export'

// 设备导入/导出相关类型（CSV 一行归一化后的结果，字段与后端 DeviceCreateRequest 平铺对齐）
export interface DeviceImportData {
  name: string
  ip: string
  device_type: DeviceType
  vendor?: string
  topology_role?: TopologyRole | ''
  location?: string
  description?: string

  snmp_version?: SNMPVersion
  snmp_port?: number
  snmp_community?: string

  cli_protocol?: CLIProtocol
  ssh_username?: string
  ssh_password?: string
  ssh_port?: number
  telnet_username?: string
  telnet_password?: string
  telnet_port?: number
  enable_password?: string
}

// CSV导入结果
export interface ImportResult {
  success: boolean
  imported_count: number
  skipped_count: number
  errors: Array<{
    row: number
    data: DeviceImportData
    error: string
  }>
  message: string
}

// 批量操作类型
export type BulkActionType =
  | 'start_inspection'
  | 'batch_config'
  | 'batch_delete'
  | 'batch_update'
  | 'batch_add_group'
  | 'batch_remove_group'

// 批量删除参数
export interface BulkDeleteParams {
  device_ids: number[]
  confirm_message?: string
}

// 批量更新参数
export interface BulkUpdateParams {
  device_ids: number[]
  updates: Partial<Device>
}

// 批量分组操作参数
export interface BulkGroupParams {
  device_ids: number[]
  group_id: number
  group_name?: string
}

// 批量添加设备参数
export interface BulkAddDevicesParams {
  devices: Omit<Device, 'id' | 'status' | 'last_seen' | 'uptime' | 'cpu_usage' | 'memory_usage' | 'network_traffic' | 'alert_count'>[]
  auto_detect?: boolean
  default_group_id?: number
}

export type BulkActionParams =
  | BulkDeleteParams
  | BulkUpdateParams
  | BulkGroupParams
  | BulkAddDevicesParams
  | Record<string, unknown>

// 批量操作接口
export interface BulkAction {
  type: BulkActionType
  params?: BulkActionParams
}

// 批量操作结果
export interface BulkOperationResult {
  success: boolean
  processed_count: number
  failed_count: number
  errors: Array<{
    device_id?: number
    device_name?: string
    error: string
  }>
  message: string
}


// 设备探测相关类型
export interface DeviceProbeResult {
  device_id: number
  ip_address: string
  // ICMP 探测结果
  icmp_reachable: boolean
  icmp_response_time?: number
  icmp_error?: string
  // SNMP 探测结果
  snmp_reachable: boolean
  snmp_response_time?: number
  snmp_error?: string
  snmp_system_info?: string
  // 探测时间
  probed_at: string
  // 后端可能附带：本次是否成功写回设备状态（update_status=true 且具备 devices:update 权限）
  status_updated?: boolean
}

export interface DeviceBatchProbeRequest {
  device_ids: number[]
  max_concurrent?: number
}

export interface DeviceBatchProbeResponse {
  total: number
  probed: number
  results: DeviceProbeResult[]
  // 后端可能附带：批量探测写回信息（update_status=true 且具备 devices:update 权限）
  status_updated?: boolean
  status_updated_count?: number
}

// 设备分组树节点
export interface DeviceGroupItem {
  id: number
  name: string
  description?: string | null
  parent_id: number | null
  is_active?: boolean
  device_count: number
  online_count: number
  alert_count: number
  alerts_limited_by_permission: boolean
  created_at?: string
  updated_at?: string
}

export interface CreateDeviceGroupPayload {
  name: string
  description?: string
  parent_id?: number | null
  device_ids?: number[]
}

export interface UpdateDeviceGroupPayload {
  name?: string
  description?: string | null
  parent_id?: number | null
}

export type DeleteDeviceGroupOnNonEmpty = 'reject' | 'unassign'
