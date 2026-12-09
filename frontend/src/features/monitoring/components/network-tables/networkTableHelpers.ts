/**
 * 监控中心：ARP/MAC 地址表与无线 AP 监控公共格式化与导出工具
 */

const CSV_FORMULA_PREFIX_RE = /^[=+\-@\t\r]/

export function normalizeMacSearch(value: string): string {
  return value.trim().toLowerCase().replace(/[:\-.\s]/g, '')
}

export function formatSecondsDuration(seconds?: number | null): string {
  if (seconds === undefined || seconds === null || !Number.isFinite(seconds) || seconds < 0) {
    return '—'
  }
  const total = Math.floor(seconds)
  const days = Math.floor(total / 86400)
  const hours = Math.floor((total % 86400) / 3600)
  const mins = Math.floor((total % 3600) / 60)
  if (days > 0) return `${days}天 ${hours}小时`
  if (hours > 0) return `${hours}小时 ${mins}分`
  if (mins > 0) return `${mins}分`
  return `${total}秒`
}

export function escapeSafeCsvCell(raw: string | number | boolean | null | undefined): string {
  const str = raw === null || raw === undefined ? '' : String(raw)
  const neutralized = CSV_FORMULA_PREFIX_RE.test(str) ? `'${str}` : str
  if (/[",\n\r]/.test(neutralized)) {
    return `"${neutralized.replace(/"/g, '""')}"`
  }
  return neutralized
}

export function buildSafeCsv(
  headers: ReadonlyArray<string>,
  rows: ReadonlyArray<ReadonlyArray<string | number | boolean | null | undefined>>
): string {
  const lines = [headers.map((h) => escapeSafeCsvCell(h)).join(',')]
  for (const row of rows) {
    lines.push(row.map((cell) => escapeSafeCsvCell(cell)).join(','))
  }
  return `\uFEFF${lines.join('\r\n')}`
}

export function downloadCsvFile(filename: string, csvContent: string): void {
  if (typeof window === 'undefined' || typeof document === 'undefined') return
  const blob = new Blob([csvContent], { type: 'text/csv;charset=utf-8;' })
  const url = URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = url
  link.download = filename
  link.style.display = 'none'
  document.body.appendChild(link)
  link.click()
  document.body.removeChild(link)
  URL.revokeObjectURL(url)
}

export function getApStatusBadgeClass(category: string): string {
  switch (category) {
    case 'online':
      return 'bg-success-soft text-success-soft-foreground'
    case 'fault':
      return 'bg-danger-soft text-danger-soft-foreground'
    case 'standby':
      return 'bg-info-soft text-info-soft-foreground'
    default:
      return 'bg-warning-soft text-warning-soft-foreground'
  }
}

export function getArpEntryTypeLabel(entryType: string): string {
  switch (entryType) {
    case 'dynamic':
      return '动态'
    case 'static':
      return '静态'
    case 'local':
      return '本机'
    default:
      return '其他'
  }
}

export function getMacStatusLabel(status: string): string {
  switch (status) {
    case 'learned':
      return '动态学习'
    case 'mgmt':
      return '静态/管理'
    case 'self':
      return '本机 MAC'
    default:
      return '其他'
  }
}
