import React from 'react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { SwitchAddressTableTab } from '@/features/monitoring/components/network-tables'
import { buildSafeCsv, escapeSafeCsvCell } from '@/features/monitoring/components/network-tables/networkTableHelpers'
import {
  getDeviceSwitchTables,
  listSwitchTableDevices,
} from '@/features/monitoring/api/monitoring-network-tables.api'

jest.mock('@/components/ui/select', () =>
  require('./components/helpers/selectMock').createSelectMock()
)

jest.mock('@/features/monitoring/api/monitoring-network-tables.api', () => ({
  SWITCH_TABLE_DEVICES_QUERY_KEY: 'monitoring-switch-table-devices',
  SWITCH_TABLES_QUERY_KEY: 'monitoring-switch-tables',
  listSwitchTableDevices: jest.fn(),
  getDeviceSwitchTables: jest.fn(),
}))

function renderTab(onSelectHost = jest.fn()) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return render(
    <QueryClientProvider client={queryClient}>
      <SwitchAddressTableTab activeGroupId={null} onSelectHost={onSelectHost} />
    </QueryClientProvider>
  )
}

describe('SwitchAddressTableTab 交换机 ARP/MAC 地址表', () => {
  beforeEach(() => {
    jest.clearAllMocks()
    ;(listSwitchTableDevices as jest.Mock).mockResolvedValue([
      {
        id: 11,
        name: 'Core-SW-11',
        ip_address: '10.0.0.11',
        vendor: 'huawei',
        model: 'S6730-H48X6C',
        device_type: 'switch',
        status: 'online',
        is_switch: true,
      },
    ])
    ;(getDeviceSwitchTables as jest.Mock).mockResolvedValue({
      device: {
        id: 11,
        name: 'Core-SW-11',
        ip_address: '10.0.0.11',
        vendor: 'huawei',
        device_type: 'switch',
        status: 'online',
        is_switch: true,
      },
      collected_at: '2026-12-09T12:00:00Z',
      cached: false,
      duration_ms: 145,
      truncated: false,
      summary: {
        arp_total: 2,
        arp_dynamic: 1,
        arp_static: 1,
        mac_total: 2,
        mac_learned: 1,
        mac_static: 1,
        vlan_count: 2,
        matched_count: 1,
      },
      vlans: [10, 20],
      arp_entries: [
        {
          ip_address: '10.0.10.55',
          mac_address: '00:11:22:33:44:55',
          interface_name: 'Vlanif10',
          vlan_id: 10,
          physical_port: 'GigabitEthernet0/0/24',
          entry_type: 'dynamic',
        },
        {
          ip_address: '10.0.20.88',
          mac_address: 'AA:BB:CC:DD:EE:FF',
          interface_name: 'Vlanif20',
          vlan_id: 20,
          entry_type: 'static',
        },
      ],
      mac_entries: [
        {
          mac_address: '00:11:22:33:44:55',
          vlan_id: 10,
          port_name: 'GigabitEthernet0/0/24',
          bridge_port: 5,
          status: 'learned',
          ip_addresses: ['10.0.10.55'],
        },
        {
          mac_address: 'AA:BB:CC:DD:EE:FF',
          vlan_id: 20,
          port_name: '10GE1/0/1',
          bridge_port: 9,
          status: 'mgmt',
        },
      ],
    })
  })

  it('加载默认交换机并展示 IP-MAC-物理端口关联，支持 MAC 格式无关搜索与切换 MAC 视图', async () => {
    const user = userEvent.setup()
    renderTab()

    expect(await screen.findByText('10.0.10.55')).toBeInTheDocument()
    expect(screen.getByText('00:11:22:33:44:55')).toBeInTheDocument()
    expect(screen.getByText('GigabitEthernet0/0/24')).toBeInTheDocument()

    // SelectTrigger 保持标准 h-9 与 text-sm
    expect(screen.getByRole('combobox', { name: '选择交换机' })).toHaveClass('h-9', 'text-sm')

    // 华为连字符格式 MAC 搜索匹配冒号格式
    const searchInput = screen.getByLabelText('搜索 ARP 或 MAC 表项')
    await user.type(searchInput, '0011-2233-4455')
    expect(screen.getByText('10.0.10.55')).toBeInTheDocument()
    expect(screen.queryByText('10.0.20.88')).not.toBeInTheDocument()

    await user.clear(searchInput)
    await user.click(screen.getByRole('button', { name: 'MAC 转发表' }))
    expect(await screen.findByText('10GE1/0/1')).toBeInTheDocument()
    const table = screen.getByRole('table')
    expect(within(table).getByText('动态学习')).toBeInTheDocument()
    expect(within(table).getByText('静态/管理')).toBeInTheDocument()
  })

  it('点击「立即刷新」应传入 refresh=true 触发强制实时采集，且错误态优雅提示', async () => {
    const user = userEvent.setup()
    renderTab()

    expect(await screen.findByText('10.0.10.55')).toBeInTheDocument()
    expect(getDeviceSwitchTables).toHaveBeenCalledWith(11, false)

    ;(getDeviceSwitchTables as jest.Mock).mockResolvedValueOnce({
      device: {
        id: 11,
        name: 'Core-SW-11',
        ip_address: '10.0.0.11',
        vendor: 'huawei',
        device_type: 'switch',
        status: 'online',
        is_switch: true,
      },
      collected_at: '2026-12-09T12:01:00Z',
      cached: false,
      duration_ms: 80,
      truncated: false,
      error_code: 'auth_failed',
      error_message: 'SNMP 认证或团体字校验失败，请核对设备凭据与 SNMP 版本配置',
      summary: {
        arp_total: 0,
        arp_dynamic: 0,
        arp_static: 0,
        mac_total: 0,
        mac_learned: 0,
        mac_static: 0,
        vlan_count: 0,
        matched_count: 0,
      },
      vlans: [],
      arp_entries: [],
      mac_entries: [],
    })

    await user.click(screen.getByRole('button', { name: '立即刷新' }))
    await waitFor(() => {
      expect(getDeviceSwitchTables).toHaveBeenCalledWith(11, true)
    })
    expect(
      await screen.findByText('SNMP 认证或团体字校验失败，请核对设备凭据与 SNMP 版本配置')
    ).toBeInTheDocument()
  })

  it('CSV 导出工具对公式前缀执行注入中和', () => {
    expect(escapeSafeCsvCell('=CMD("calc")')).toBe(`"'=CMD(""calc"")"`)
    expect(escapeSafeCsvCell('+1+1')).toBe("'+1+1")
    expect(escapeSafeCsvCell('-2*3')).toBe("'-2*3")
    expect(escapeSafeCsvCell('@SUM(A1)')).toBe("'@SUM(A1)")
    expect(escapeSafeCsvCell('\tmalicious')).toBe("'\tmalicious")
    const csv = buildSafeCsv(['名称', '备注'], [['=evil', 'a,"b"']])
    expect(csv).toContain("'=evil")
    expect(csv).toContain('"a,""b"""')
  })
})
