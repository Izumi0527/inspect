/**
 * 厂商筛选器组件
 * 用于筛选不同厂商的巡检模板
 */

import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'

interface VendorFilterProps {
  value: string
  onChange: (vendor: string) => void
  className?: string
}

const ALL_VENDOR_VALUE = 'all'

const VENDORS = [
  { value: ALL_VENDOR_VALUE, label: '厂商' },
  { value: 'Huawei', label: 'Huawei' },
  { value: 'FutureMatrix', label: 'FutureMatrix' },
  { value: 'H3C', label: 'H3C' },
  { value: 'Qianxin', label: '奇安信' },
]

export function VendorFilter({ value, onChange, className = '' }: VendorFilterProps) {
  return (
    <div className={className}>
      <Select
        value={value || ALL_VENDOR_VALUE}
        onValueChange={(selectedValue) =>
          onChange(selectedValue === ALL_VENDOR_VALUE ? '' : selectedValue)
        }
      >
        <SelectTrigger
          id="vendor-filter"
          className="h-9 w-auto gap-2 text-sm"
          aria-label="厂商筛选"
        >
          <SelectValue placeholder="厂商" />
        </SelectTrigger>
        <SelectContent>
          {VENDORS.map((vendor) => (
            <SelectItem key={vendor.value} value={vendor.value}>
              {vendor.label}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
    </div>
  )
}
