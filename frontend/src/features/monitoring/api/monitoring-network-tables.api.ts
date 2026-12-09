import { api } from '@/lib/api-client'
import type {
  SwitchAddressTableResponse,
  SwitchTableDeviceSummary,
  WlanControllerAPsResponse,
  WlanControllerSummary,
} from '../types/network-tables.types'

export const SWITCH_TABLE_DEVICES_QUERY_KEY = 'monitoring-switch-table-devices'
export const SWITCH_TABLES_QUERY_KEY = 'monitoring-switch-tables'
export const WLAN_CONTROLLERS_QUERY_KEY = 'monitoring-wlan-controllers'
export const WLAN_APS_QUERY_KEY = 'monitoring-wlan-aps'

const LIVE_SNMP_TABLE_TIMEOUT_MS = 30_000

function unwrapData<T>(payload: unknown): T {
  if (
    typeof payload === 'object' &&
    payload !== null &&
    'success' in payload &&
    (payload as { success?: unknown }).success === true &&
    'data' in payload
  ) {
    return (payload as { data: T }).data
  }
  return payload as T
}

export async function listSwitchTableDevices(params: {
  groupId?: number | null
  includeAll?: boolean
} = {}): Promise<SwitchTableDeviceSummary[]> {
  const query: Record<string, string | number | boolean | undefined> = {
    group_id: params.groupId && params.groupId > 0 ? params.groupId : undefined,
    include_all: params.includeAll ? true : undefined,
  }
  const payload = await api.get<unknown>('/monitoring/switch-tables/devices', { params: query })
  return unwrapData<SwitchTableDeviceSummary[]>(payload)
}

export async function getDeviceSwitchTables(
  deviceId: number,
  refresh = false
): Promise<SwitchAddressTableResponse> {
  const query: Record<string, boolean | undefined> = {
    refresh: refresh ? true : undefined,
  }
  const payload = await api.get<unknown>(`/monitoring/devices/${deviceId}/switch-tables`, {
    params: query,
    timeout: LIVE_SNMP_TABLE_TIMEOUT_MS,
  })
  return unwrapData<SwitchAddressTableResponse>(payload)
}

export async function listWlanControllers(params: {
  groupId?: number | null
  includeAll?: boolean
} = {}): Promise<WlanControllerSummary[]> {
  const query: Record<string, string | number | boolean | undefined> = {
    group_id: params.groupId && params.groupId > 0 ? params.groupId : undefined,
    include_all: params.includeAll ? true : undefined,
  }
  const payload = await api.get<unknown>('/monitoring/wlan/controllers', { params: query })
  return unwrapData<WlanControllerSummary[]>(payload)
}

export async function getDeviceWlanAPs(
  deviceId: number,
  refresh = false
): Promise<WlanControllerAPsResponse> {
  const query: Record<string, boolean | undefined> = {
    refresh: refresh ? true : undefined,
  }
  const payload = await api.get<unknown>(`/monitoring/devices/${deviceId}/wlan-aps`, {
    params: query,
    timeout: LIVE_SNMP_TABLE_TIMEOUT_MS,
  })
  return unwrapData<WlanControllerAPsResponse>(payload)
}
