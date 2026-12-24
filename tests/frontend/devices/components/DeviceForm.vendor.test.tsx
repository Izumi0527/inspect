import React from 'react'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { DeviceForm } from '@/features/devices/components/forms/DeviceForm'

jest.mock('@/components/ui/select', () => {
  const React = require('react') as typeof import('react')
  return {
    SimpleSelect: ({
      value,
      onChange,
      placeholder,
      children,
    }: {
      value?: string
      onChange?: (val: string) => void
      placeholder?: string
      children: React.ReactNode
    }) => (
      <div data-testid={`select-${placeholder ?? 'default'}`} data-value={value}>
        <select
          aria-label={placeholder ?? 'select'}
          value={value ?? ''}
          onChange={(e) => onChange?.(e.target.value)}
        >
          {children}
        </select>
      </div>
    ),
    SelectItem: ({ value, children }: { value: string; children: React.ReactNode }) => (
      <option value={value}>{children}</option>
    ),
  }
})

describe('DeviceForm vendor options', () => {
  it('包含 FutureMatrix 与 奇安信 独立厂商选项并支持以 futurematrix 提交', async () => {
    const onSubmit = jest.fn().mockResolvedValue(undefined)
    render(<DeviceForm onSubmit={onSubmit} onCancel={jest.fn()} />)

    const vendorSelect = screen.getByLabelText('选择设备厂商') as HTMLSelectElement
    const optionValues = Array.from(vendorSelect.options).map((o) => o.value)
    expect(optionValues).toEqual(['huawei', 'futurematrix', 'h3c', 'qianxin', 'other'])
    expect(screen.getByText('Huawei')).toBeInTheDocument()
    expect(screen.getByText('FutureMatrix')).toBeInTheDocument()
    expect(screen.getByText('H3C')).toBeInTheDocument()
    expect(screen.getByText('奇安信')).toBeInTheDocument()
    expect(screen.getByText('其他/未知')).toBeInTheDocument()
    expect(screen.queryByText('华为 VRP / CloudEngine')).not.toBeInTheDocument()
    expect(screen.queryByText('FutureMatrix S 系列 (PEN 56813)')).not.toBeInTheDocument()
    expect(screen.queryByText('奇安信网神 NSG 防火墙 (PEN 32328)')).not.toBeInTheDocument()

    fireEvent.change(screen.getByPlaceholderText('请输入设备名称'), {
      target: { value: 'FM-Core-01' },
    })
    fireEvent.change(screen.getByPlaceholderText('192.168.1.100'), {
      target: { value: '10.10.20.1' },
    })
    fireEvent.change(vendorSelect, { target: { value: 'futurematrix' } })

    const submitBtn = screen.getByRole('button', { name: '添加设备' })
    await waitFor(() => {
      expect(submitBtn).toBeEnabled()
    })
    fireEvent.click(submitBtn)

    await waitFor(() => {
      expect(onSubmit).toHaveBeenCalledTimes(1)
    })
    expect(onSubmit.mock.calls[0][0].vendor).toBe('futurematrix')
  })

  it('新建设备选择设备类型为 firewall 时自动联动默认厂商为 qianxin 并正确提交', async () => {
    const onSubmit = jest.fn().mockResolvedValue(undefined)
    render(<DeviceForm onSubmit={onSubmit} onCancel={jest.fn()} />)

    const typeSelect = screen.getByLabelText('选择设备类型') as HTMLSelectElement
    const vendorSelect = screen.getByLabelText('选择设备厂商') as HTMLSelectElement

    expect(typeSelect.value).toBe('switch')
    expect(vendorSelect.value).toBe('huawei')

    fireEvent.change(typeSelect, { target: { value: 'firewall' } })
    await waitFor(() => {
      expect(vendorSelect.value).toBe('qianxin')
    })

    // 切回交换机时仍未手动修改厂商，应联动回 huawei
    fireEvent.change(typeSelect, { target: { value: 'switch' } })
    await waitFor(() => {
      expect(vendorSelect.value).toBe('huawei')
    })

    // 再次切为防火墙并提交
    fireEvent.change(typeSelect, { target: { value: 'firewall' } })
    await waitFor(() => {
      expect(vendorSelect.value).toBe('qianxin')
    })

    fireEvent.change(screen.getByPlaceholderText('请输入设备名称'), {
      target: { value: 'NSG-FW-01' },
    })
    fireEvent.change(screen.getByPlaceholderText('192.168.1.100'), {
      target: { value: '10.20.30.1' },
    })

    const submitBtn = screen.getByRole('button', { name: '添加设备' })
    await waitFor(() => {
      expect(submitBtn).toBeEnabled()
    })
    fireEvent.click(submitBtn)

    await waitFor(() => {
      expect(onSubmit).toHaveBeenCalledTimes(1)
    })
    expect(onSubmit.mock.calls[0][0]).toMatchObject({
      device_type: 'firewall',
      vendor: 'qianxin',
    })
  })

  it('用户手动修改厂商后再切换设备类型为 firewall 时，不会覆盖用户已选的厂商', async () => {
    const onSubmit = jest.fn().mockResolvedValue(undefined)
    render(<DeviceForm onSubmit={onSubmit} onCancel={jest.fn()} />)

    const typeSelect = screen.getByLabelText('选择设备类型') as HTMLSelectElement
    const vendorSelect = screen.getByLabelText('选择设备厂商') as HTMLSelectElement

    fireEvent.change(vendorSelect, { target: { value: 'h3c' } })
    await waitFor(() => {
      expect(vendorSelect.value).toBe('h3c')
    })

    fireEvent.change(typeSelect, { target: { value: 'firewall' } })

    await waitFor(() => {
      expect(typeSelect.value).toBe('firewall')
      expect(vendorSelect.value).toBe('h3c')
    })

    fireEvent.change(screen.getByPlaceholderText('请输入设备名称'), {
      target: { value: 'H3C-FW-01' },
    })
    fireEvent.change(screen.getByPlaceholderText('192.168.1.100'), {
      target: { value: '10.20.30.2' },
    })

    const submitBtn = screen.getByRole('button', { name: '添加设备' })
    await waitFor(() => {
      expect(submitBtn).toBeEnabled()
    })
    fireEvent.click(submitBtn)

    await waitFor(() => {
      expect(onSubmit).toHaveBeenCalledTimes(1)
    })
    expect(onSubmit.mock.calls[0][0]).toMatchObject({
      device_type: 'firewall',
      vendor: 'h3c',
    })
  })

  it('拓扑角色下拉不包含空字符串 value，默认自动识别，支持手动选择并提交', async () => {
    const onSubmit = jest.fn().mockResolvedValue(undefined)
    render(<DeviceForm onSubmit={onSubmit} onCancel={jest.fn()} />)

    const roleSelect = screen.getByLabelText('选择拓扑角色') as HTMLSelectElement
    const optionValues = Array.from(roleSelect.options).map((o) => o.value)
    expect(optionValues).toEqual(['auto', 'core', 'aggregation', 'access', 'router', 'firewall', 'edge'])
    expect(optionValues).not.toContain('')
    expect(roleSelect.value).toBe('auto')

    fireEvent.change(screen.getByPlaceholderText('请输入设备名称'), {
      target: { value: 'Core-SW-01' },
    })
    fireEvent.change(screen.getByPlaceholderText('192.168.1.100'), {
      target: { value: '10.10.10.1' },
    })
    fireEvent.change(roleSelect, { target: { value: 'core' } })

    const submitBtn = screen.getByRole('button', { name: '添加设备' })
    await waitFor(() => {
      expect(submitBtn).toBeEnabled()
    })
    fireEvent.click(submitBtn)

    await waitFor(() => {
      expect(onSubmit).toHaveBeenCalledTimes(1)
    })
    expect(onSubmit.mock.calls[0][0].topology_role).toBe('core')
  })

  it('编辑模式应根据 initialData.topology_role 回显拓扑角色', () => {
    render(
      <DeviceForm
        initialData={{
          id: 5,
          name: 'Agg-01',
          ip: '10.10.10.2',
          device_type: 'switch',
          vendor: 'huawei',
          topology_role: 'aggregation',
        }}
        onSubmit={jest.fn().mockResolvedValue(undefined)}
        onCancel={jest.fn()}
      />,
    )

    const roleSelect = screen.getByLabelText('选择拓扑角色') as HTMLSelectElement
    expect(roleSelect.value).toBe('aggregation')
  })
})
