import {
  fetchDevice,
  fetchDevices,
  fetchDeviceSNMPExtensions,
  fetchAllFilteredDevices,
  bulkImportDevices,
} from '@/features/devices/api/devices.api'

const mockGet = jest.fn()
const mockPost = jest.fn()

jest.mock('@/lib/api-client', () => ({
  api: {
    get: (...args: unknown[]) => mockGet(...args),
    post: (...args: unknown[]) => mockPost(...args),
  },
  ApiClientError: class ApiClientError extends Error {},
}))

describe('devices.api fetchDevices', () => {
  beforeEach(() => {
    jest.clearAllMocks()
  })

  it('后端返回 device_type=ap 时应映射为 wireless_ap', async () => {
    mockGet.mockResolvedValueOnce({
      devices: [
        {
          id: 1,
          name: 'ap-01',
          ip_address: '192.168.1.10',
          device_type: 'ap',
          status: 'online',
        },
      ],
      total: 1,
      page: 1,
      page_size: 10,
    })

    const result = await fetchDevices({ page: 1, page_size: 10 })

    expect(result.total).toBe(1)
    expect(result.devices[0]?.device_type).toBe('wireless_ap')
  })

  it('筛选 device_type=wireless_ap 时应请求后端 device_type=ap', async () => {
    mockGet.mockResolvedValueOnce({
      devices: [],
      total: 0,
      page: 1,
      page_size: 10,
    })

    await fetchDevices({ device_type: 'wireless_ap', page: 1, page_size: 10 })

    expect(mockGet).toHaveBeenCalledWith('/devices?device_type=ap&page=1&page_size=10')
  })

  it('设备列表未返回性能字段时，不应默认补成 0，避免伪造 0.0% 采样值', async () => {
    mockGet.mockResolvedValueOnce({
      devices: [
        {
          id: 3,
          name: 'edge-03',
          ip_address: '10.0.0.3',
          device_type: 'router',
          status: 'online',
        },
      ],
      total: 1,
      page: 1,
      page_size: 10,
    })

    const result = await fetchDevices({ page: 1, page_size: 10 })

    expect(result.devices[0]?.cpu_usage).toBeUndefined()
    expect(result.devices[0]?.memory_usage).toBeUndefined()
  })

  it('设备详情应保留 snmp_port 到 snmp_config.port，并移除响应中的敏感字段', async () => {
    mockGet.mockResolvedValueOnce({
      id: 7,
      name: 'edge-01',
      ip_address: '10.0.0.7',
      device_type: 'router',
      status: 'online',
      snmp_port: 1161,
      tags: {
        cli_config: {
          ssh_config: {
            username: 'netops',
            password: 'secret-password',
            private_key: 'PRIVATE-KEY-DATA',
            port: 2222,
            password_configured: true,
            private_key_configured: true,
          },
        },
        snmp_config: {
          version: 'v2c',
          port: 1161,
          v2c_config: {
            community: 'secret-community',
            write_community: 'write-secret',
            community_configured: true,
            write_community_configured: true,
          },
        },
      },
    })

    const result = await fetchDevice(7)

    expect(result?.snmp_config?.port).toBe(1161)
    expect(result?.ssh_config?.password).toBe('')
    expect((result?.tags as Record<string, any>)?.cli_config?.ssh_config?.password).toBeUndefined()
    expect((result?.tags as Record<string, any>)?.snmp_config?.v2c_config?.community).toBeUndefined()
  })

  it('应请求设备 SNMP 扩展摘要接口，并返回稳定的空数组结构', async () => {
    mockGet.mockResolvedValueOnce({
      success: true,
      data: {
        device_id: 7,
        timestamp: '2026-04-29T08:30:00Z',
        bgp_peers: [
          {
            index: '1',
            state_label: 'established',
          },
        ],
        optical_transceivers: [],
      },
    })

    const result = await fetchDeviceSNMPExtensions(7)

    expect(mockGet).toHaveBeenCalledWith('/monitoring/devices/7/snmp-extensions')
    expect(result.device_id).toBe(7)
    expect(result.bgp_peers).toHaveLength(1)
    expect(result.optical_transceivers).toEqual([])
  })

  describe('fetchAllFilteredDevices', () => {
    it('450 台设备跨页获取应发起 3 次分页请求', async () => {
      const createDeviceDtos = (start: number, count: number) =>
        Array.from({ length: count }, (_, i) => ({
          id: start + i,
          name: `dev-${start + i}`,
          ip_address: `10.0.0.${start + i}`,
          device_type: 'router',
          status: 'online',
        }))

      mockGet.mockResolvedValueOnce({
        devices: createDeviceDtos(1, 200),
        total: 450,
        page: 1,
        page_size: 200,
      })
      mockGet.mockResolvedValueOnce({
        devices: createDeviceDtos(201, 200),
        total: 450,
        page: 2,
        page_size: 200,
      })
      mockGet.mockResolvedValueOnce({
        devices: createDeviceDtos(401, 50),
        total: 450,
        page: 3,
        page_size: 200,
      })

      const result = await fetchAllFilteredDevices({ search: 'dev' })

      expect(mockGet).toHaveBeenCalledTimes(3)
      expect(mockGet).toHaveBeenNthCalledWith(1, '/devices?search=dev&page=1&page_size=200')
      expect(mockGet).toHaveBeenNthCalledWith(2, '/devices?search=dev&page=2&page_size=200')
      expect(mockGet).toHaveBeenNthCalledWith(3, '/devices?search=dev&page=3&page_size=200')
      expect(result.total).toBe(450)
      expect(result.devices).toHaveLength(450)
      expect(result.devices[0].id).toBe(1)
      expect(result.devices[449].id).toBe(450)
    })

    it('total 超过 1000 时应抛出异常阻止操作', async () => {
      mockGet.mockResolvedValueOnce({
        devices: [],
        total: 1001,
        page: 1,
        page_size: 200,
      })

      await expect(fetchAllFilteredDevices({})).rejects.toThrow(
        '筛选结果超过 1000 台，请缩小筛选范围后再操作'
      )
      expect(mockGet).toHaveBeenCalledTimes(1)
    })
  })

  describe('topology_role mapping', () => {
    it('仅在 topology_role_manual=true 且为有效角色时映射为规范角色，否则回退为空与 false', async () => {
      mockGet.mockResolvedValueOnce({
        devices: [
          {
            id: 11,
            name: 'core-11',
            ip_address: '10.0.0.11',
            device_type: 'switch',
            topology_role: 'core',
            topology_role_manual: true,
          },
          {
            id: 12,
            name: 'dist-12',
            ip_address: '10.0.0.12',
            device_type: 'switch',
            topology_role: 'distribution',
            topology_role_manual: true,
          },
          {
            id: 13,
            name: 'auto-13',
            ip_address: '10.0.0.13',
            device_type: 'switch',
            topology_role: 'core',
            topology_role_manual: false,
          },
          {
            id: 14,
            name: 'invalid-14',
            ip_address: '10.0.0.14',
            device_type: 'switch',
            topology_role: 'unknown-role',
            topology_role_manual: true,
          },
        ],
        total: 4,
        page: 1,
        page_size: 10,
      })

      const result = await fetchDevices({ page: 1, page_size: 10 })

      expect(result.devices[0]).toMatchObject({ topology_role: 'core', topology_role_manual: true })
      expect(result.devices[1]).toMatchObject({ topology_role: 'aggregation', topology_role_manual: true })
      expect(result.devices[2]).toMatchObject({ topology_role: '', topology_role_manual: false })
      expect(result.devices[3]).toMatchObject({ topology_role: '', topology_role_manual: false })
    })

    it('bulkImportDevices 应透传非空 topology_role，为空时省略该字段', async () => {
      mockPost.mockResolvedValueOnce({
        message: '导入完成',
        imported_count: 2,
        skipped_count: 0,
      })

      await bulkImportDevices([
        {
          name: 'sw-core',
          ip: '10.1.0.1',
          device_type: 'switch',
          vendor: 'huawei',
          topology_role: 'core',
        },
        {
          name: 'sw-auto',
          ip: '10.1.0.2',
          device_type: 'switch',
          vendor: 'huawei',
          topology_role: '',
        },
      ])

      expect(mockPost).toHaveBeenCalledTimes(1)
      const body = mockPost.mock.calls[0][1] as { devices: Array<Record<string, unknown>> }
      expect(body.devices[0].topology_role).toBe('core')
      expect(body.devices[1]).not.toHaveProperty('topology_role')
    })
  })
})

