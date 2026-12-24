/**
 * 设备拓扑角色枚举、中文文案与归一化规则——全前端唯一来源。
 *
 * 与后端 backend-go/internal/devices/topology_role.go 对齐：
 * - 6 个规范角色：firewall / router / core / aggregation / access / edge
 * - 兼容历史别名：distribution -> aggregation，endpoint -> edge
 * - Radix Select 禁止空字符串 value，因此表单用 'auto' 表示「自动识别」，提交时转为 ''
 */

export const TOPOLOGY_ROLES = [
  'firewall',
  'router',
  'core',
  'aggregation',
  'access',
  'edge',
] as const

export type TopologyRole = (typeof TOPOLOGY_ROLES)[number]

export const TOPOLOGY_ROLE_AUTO = 'auto' as const

export type TopologyRoleFormValue = TopologyRole | typeof TOPOLOGY_ROLE_AUTO

export const TOPOLOGY_ROLE_LABELS: Record<TopologyRole, string> = {
  firewall: '防火墙',
  router: '路由',
  core: '核心',
  aggregation: '汇聚',
  access: '接入',
  edge: '终端',
}

const TOPOLOGY_ROLE_ALIAS_MAP: Readonly<Record<string, TopologyRole>> = {
  firewall: 'firewall',
  router: 'router',
  core: 'core',
  aggregation: 'aggregation',
  distribution: 'aggregation',
  access: 'access',
  edge: 'edge',
  endpoint: 'edge',
}

export const TOPOLOGY_ROLE_OPTIONS: ReadonlyArray<{
  value: TopologyRoleFormValue
  label: string
}> = [
  { value: TOPOLOGY_ROLE_AUTO, label: '自动识别' },
  { value: 'core', label: TOPOLOGY_ROLE_LABELS.core },
  { value: 'aggregation', label: TOPOLOGY_ROLE_LABELS.aggregation },
  { value: 'access', label: TOPOLOGY_ROLE_LABELS.access },
  { value: 'router', label: TOPOLOGY_ROLE_LABELS.router },
  { value: 'firewall', label: TOPOLOGY_ROLE_LABELS.firewall },
  { value: 'edge', label: TOPOLOGY_ROLE_LABELS.edge },
]

/** 将角色值归一化为 6 个规范角色之一；非法或空值返回 undefined。 */
export const normalizeTopologyRole = (
  value: string | null | undefined,
): TopologyRole | undefined => {
  if (!value) return undefined
  return TOPOLOGY_ROLE_ALIAS_MAP[value.trim().toLowerCase()]
}

/** 拓扑角色中文名：未匹配或空值返回「自动识别」。 */
export const getTopologyRoleLabel = (value: string | null | undefined): string => {
  const normalized = normalizeTopologyRole(value)
  if (!normalized) return '自动识别'
  return TOPOLOGY_ROLE_LABELS[normalized]
}
