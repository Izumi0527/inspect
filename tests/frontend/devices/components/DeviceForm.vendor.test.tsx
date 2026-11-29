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
  it('包含 FutureMatrix 独立厂商选项并支持以 futurematrix 提交', async () => {
    const onSubmit = jest.fn().mockResolvedValue(undefined)
    render(<DeviceForm onSubmit={onSubmit} onCancel={jest.fn()} />)

    const vendorSelect = screen.getByLabelText('选择设备厂商') as HTMLSelectElement
    const optionValues = Array.from(vendorSelect.options).map((o) => o.value)
    expect(optionValues).toEqual(['huawei', 'futurematrix', 'h3c', 'other'])
    expect(screen.getByText('FutureMatrix')).toBeInTheDocument()
    expect(screen.getByText('FutureMatrix S 系列 (PEN 56813)')).toBeInTheDocument()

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
})
