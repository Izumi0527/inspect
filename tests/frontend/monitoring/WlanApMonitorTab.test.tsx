import React from 'react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { WlanApMonitorTab } from '@/features/monitoring/components/network-tables'
import {
  getDeviceWlanAPs,
  listWlanControllers,
} from '@/features/monitoring/api/monitoring-network-tables.api'

jest.mock('@/components/ui/select', () =>
  require('./components/helpers/selectMock').createSelectMock()
)

jest.mock('@/features/monitoring/api/monitoring-network-tables.api', () => ({
  WLAN_CONTROLLERS_QUERY_KEY: 'monitoring-wlan-controllers',
  WLAN_APS_QUERY_KEY: 'monitoring-wlan-aps',
  listWlanControllers: jest.fn(),
  getDeviceWlanAPs: jest.fn(),
}))

function renderTab(onSelectHost = jest.fn()) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return render(
    <QueryClientProvider client={queryClient}>
      <WlanApMonitorTab activeGroupId={null} onSelectHost={onSelectHost} />
    </QueryClientProvider>
  )
}

describe('WlanApMonitorTab 无线控制器 AP 监控', () => {
  beforeEach(() => {
    jest.clearAllMocks()
    ;(listWlanControllers as jest.Mock).mockResolvedValue([
      {
        id: 21,
        name: 'Campus-AC6805',
        ip_address: '10.1.0.21',
        vendor: 'huawei',
        model: 'AC6805',
        device_type: 'ap',
        status: 'online',
        is_recommended_ac: true,
      },
    ])
    ;(getDeviceWlanAPs as jest.Mock).mockResolvedValue({
      controller: {
        id: 21,
        name: 'Campus-AC6805',
        ip_address: '10.1.0.21',
        vendor: 'huawei',
        model: 'AC6805',
        device_type: 'ap',
        status: 'online',
        is_recommended_ac: true,
      },
      collected_at: '2026-12-09T12:00:00Z',
      cached: false,
      duration_ms: 210,
      truncated: false,
      summary: {
        total_aps: 2,
        online_aps: 1,
        fault_aps: 1,
        standby_aps: 0,
        other_aps: 0,
        total_clients: 27,
        total_radios: 2,
        active_radios: 2,
      },
      ap_groups: ['office-group', 'lobby-group'],
      aps: [
        {
          ap_id: 2,
          mac_address: '00:E0:FC:04:05:06',
          name: 'Lobby-1F-AP02',
          ip_address: '172.16.10.22',
          model: 'AirEngine5761-11',
          ap_group: 'lobby-group',
          run_state_code: 4,
          run_state: 'fault',
          run_state_label: '故障离线',
          status_category: 'fault',
          online_users: 0,
          radios: [],
        },
        {
          ap_id: 1,
          mac_address: '00:E0:FC:01:02:03',
          name: 'Office-3F-AP01',
          ip_address: '172.16.10.21',
          model: 'AirEngine6760-X1',
          serial_number: '2102353XYZ10N100001',
          ap_group: 'office-group',
          software_version: 'V200R022C00SPC100',
          run_state_code: 8,
          run_state: 'normal',
          run_state_label: '正常在线',
          status_category: 'online',
          online_users: 27,
          cpu_usage: 18,
          memory_usage: 42,
          temperature: 46,
          online_time_sec: 86400,
          radios: [
            {
              radio_id: 0,
              freq_band: '2.4G',
              run_state: 'up',
              channel: 6,
              bandwidth: '20MHz',
              work_mode: '普通模式',
              online_sta_count: 8,
            },
            {
              radio_id: 1,
              freq_band: '5G',
              run_state: 'up',
              channel: 149,
              bandwidth: '80MHz',
              work_mode: '普通模式',
              online_sta_count: 19,
              channel_utilization: 35,
              channel_free_rate: 65,
              noise_dbm: -94,
              avg_signal_dbm: -56,
            },
          ],
        },
      ],
    })
  })

  it('展示 AP 汇总与明细，支持按行展开查看 2.4G/5G 射频参数与强制刷新', async () => {
    const user = userEvent.setup()
    renderTab()

    expect(await screen.findByText('Office-3F-AP01')).toBeInTheDocument()
    expect(screen.getByText('Lobby-1F-AP02')).toBeInTheDocument()
    expect(screen.getByText('在线 1 (50%)')).toBeInTheDocument()

    // SelectTrigger 保持标准 h-9 与 text-sm
    expect(screen.getByRole('combobox', { name: '选择无线控制器' })).toHaveClass('h-9', 'text-sm')

    // 展开 Office-3F-AP01 射频详情
    await user.click(screen.getByRole('button', { name: '展开 Office-3F-AP01 射频详情' }))
    expect(await screen.findByText('CH 149 / 80MHz')).toBeInTheDocument()
    expect(screen.getByText('-94 dBm')).toBeInTheDocument()
    expect(screen.getByText('-56 dBm')).toBeInTheDocument()
    expect(screen.getByText('2102353XYZ10N100001')).toBeInTheDocument()

    // 强制刷新
    await user.click(screen.getByRole('button', { name: '立即刷新' }))
    await waitFor(() => {
      expect(getDeviceWlanAPs).toHaveBeenCalledWith(21, true)
    })
  })

  it('无推荐 AC 时提示勾选「显示全部设备」以兼容随板 AC 交换机', async () => {
    const user = userEvent.setup()
    ;(listWlanControllers as jest.Mock).mockResolvedValueOnce([])
    renderTab()

    expect(
      await screen.findByText(/暂未识别到独立无线控制器（AC）设备/)
    ).toBeInTheDocument()

    ;(listWlanControllers as jest.Mock).mockResolvedValueOnce([
      {
        id: 31,
        name: 'Core-S5736-AC',
        ip_address: '10.1.0.31',
        vendor: 'huawei',
        device_type: 'switch',
        status: 'online',
        is_recommended_ac: false,
      },
    ])
    await user.click(screen.getByLabelText('显示全部设备'))
    await waitFor(() => {
      expect(listWlanControllers).toHaveBeenLastCalledWith({
        groupId: null,
        includeAll: true,
      })
    })
  })
})
