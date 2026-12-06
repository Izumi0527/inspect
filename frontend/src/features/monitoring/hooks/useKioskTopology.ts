'use client'

import { useQuery } from '@tanstack/react-query'
import { usePermission } from '@/lib/contexts/auth-context'
import { Permission } from '@/lib/types/auth.types'
import { fetchNetworkTopology } from '@/features/dashboard/api/dashboard.api'
import type { NetworkTopology } from '@/features/dashboard/types'

export const KIOSK_TOPOLOGY_QUERY_KEY = ['monitoring', 'kiosk-topology'] as const

const EMPTY_TOPOLOGY: NetworkTopology = {
  nodes: [],
  links: [],
}

export interface UseKioskTopologyResult {
  topology: NetworkTopology
  isLoading: boolean
  canReadDevices: boolean
  refetchTopology: () => Promise<unknown>
}

export function useKioskTopology(): UseKioskTopologyResult {
  const canReadDevices = usePermission(Permission.DEVICES_READ)

  const { data, isLoading, refetch } = useQuery({
    queryKey: KIOSK_TOPOLOGY_QUERY_KEY,
    queryFn: fetchNetworkTopology,
    enabled: canReadDevices,
    refetchInterval: 30_000,
    staleTime: 15_000,
  })

  return {
    topology: data ?? EMPTY_TOPOLOGY,
    isLoading: canReadDevices ? isLoading : false,
    canReadDevices,
    refetchTopology: refetch,
  }
}
