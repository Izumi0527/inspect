/**
 * 监控中心：交换机 ARP/MAC 地址表与无线控制器 AP 监控强类型契约
 */

export interface SwitchTableDeviceSummary {
  id: number
  name: string
  ip_address: string
  vendor: string
  model?: string
  device_type: string
  detected_device_type?: string
  status: string
  group_id?: number | null
  is_switch: boolean
}

export interface SwitchARPEntry {
  ip_address: string
  mac_address: string
  interface_name: string
  vlan_id: number
  physical_port?: string
  entry_type: 'dynamic' | 'static' | 'local' | 'other' | string
  state?: string
}

export interface SwitchMACEntry {
  mac_address: string
  vlan_id: number
  port_name: string
  bridge_port: number
  status: 'learned' | 'self' | 'mgmt' | 'other' | string
  ip_addresses?: string[]
}

export interface SwitchTableSummary {
  arp_total: number
  arp_dynamic: number
  arp_static: number
  mac_total: number
  mac_learned: number
  mac_static: number
  vlan_count: number
  matched_count: number
}

export interface SwitchAddressTableResponse {
  device: SwitchTableDeviceSummary
  collected_at: string
  cached: boolean
  duration_ms: number
  truncated: boolean
  error_code?: string
  error_message?: string
  summary: SwitchTableSummary
  vlans: number[]
  arp_entries: SwitchARPEntry[]
  mac_entries: SwitchMACEntry[]
}

export interface WlanControllerSummary {
  id: number
  name: string
  ip_address: string
  vendor: string
  model?: string
  device_type: string
  detected_device_type?: string
  status: string
  group_id?: number | null
  is_recommended_ac: boolean
}

export interface WlanAPRadioDetail {
  radio_id: number
  freq_band: string
  run_state: 'up' | 'down' | 'unknown' | string
  channel?: number
  bandwidth?: string
  work_mode?: string
  online_sta_count: number
  channel_utilization?: number
  channel_free_rate?: number
  noise_dbm?: number
  avg_signal_dbm?: number
}

export interface WlanAPDetail {
  ap_id?: number
  mac_address: string
  name: string
  ip_address?: string
  model?: string
  serial_number?: string
  ap_group?: string
  software_version?: string
  run_state_code: number
  run_state: string
  run_state_label: string
  status_category: 'online' | 'fault' | 'standby' | 'transitioning' | string
  online_users: number
  cpu_usage?: number
  memory_usage?: number
  temperature?: number
  online_time_sec?: number
  run_time_sec?: number
  radios: WlanAPRadioDetail[]
}

export interface WlanAPSummary {
  total_aps: number
  online_aps: number
  fault_aps: number
  standby_aps: number
  other_aps: number
  total_clients: number
  total_radios: number
  active_radios: number
}

export interface WlanControllerAPsResponse {
  controller: WlanControllerSummary
  collected_at: string
  cached: boolean
  duration_ms: number
  truncated: boolean
  error_code?: string
  error_message?: string
  summary: WlanAPSummary
  ap_groups: string[]
  aps: WlanAPDetail[]
}
