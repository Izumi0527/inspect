import React from 'react'

import { cn } from '@/utils/cn'
import type { TopologyNode, TopologyPoint } from '../../types'
import { NODE_H, NODE_W } from '../../utils/topologyLayout'
import { ROLE_LABELS, type NodeRole } from '../../utils/topologyRoles'
import {
  getDeviceTypeLabel,
  getTopologyNodeStatusMeta,
  getTopologyNodeVisualMeta,
  iconMap,
} from './deviceVisualMeta'

interface TopologyNodeViewProps {
  node: TopologyNode
  role: NodeRole | undefined
  position: TopologyPoint
  selected: boolean
  draggable: boolean
  minimal?: boolean
  onSelect: (id: number) => void
  onDragStart: (id: number, event: React.PointerEvent<SVGGElement>) => void
}

const ICON_SIZE = 32
const ICON_BACKDROP_W = 48
const ICON_BACKDROP_H = 38

// 节点展示类型：SNMP 识别优先，缺失退回台账
const displayTypeOf = (node: TopologyNode) => node.detectedType ?? node.deviceType

// 名称过长会盖到相邻节点，按节点宽度截断
const truncateLabel = (label: string, max = 12) =>
  label.length > max ? `${label.slice(0, max - 1)}…` : label

export const TopologyNodeView: React.FC<TopologyNodeViewProps> = ({
  node,
  role,
  position,
  selected,
  draggable,
  minimal = false,
  onSelect,
  onDragStart,
}) => {
  const displayType = displayTypeOf(node)
  const visualMeta = getTopologyNodeVisualMeta(displayType, role?.role, node.model, node.vendor)
  const statusMeta = getTopologyNodeStatusMeta(node.status)
  const Icon = iconMap[visualMeta.icon]
  const typeLabel = getDeviceTypeLabel(displayType)
  const roleLabel = role ? ROLE_LABELS[role.role] : ''
  const iconWidth = visualMeta.iconWidth ?? ICON_SIZE
  const iconHeight = visualMeta.iconHeight ?? ICON_SIZE
  // 自定义图标（自带 iconWidth）直接作为节点主体：不画卡片描边与底板
  const borderless = visualMeta.iconWidth !== undefined
  const backdropY = minimal ? 13 : 10
  const iconX = (NODE_W - iconWidth) / 2
  const iconY = borderless ? (minimal ? 20 : 14) : backdropY + (ICON_BACKDROP_H - iconHeight) / 2

  return (
    <g
      role="button"
      tabIndex={0}
      aria-label={`设备节点 ${node.name}`}
      aria-pressed={selected}
      data-role={role?.role ?? 'unknown'}
      data-icon={visualMeta.icon}
      transform={`translate(${position.x}, ${position.y})`}
      className={cn('group outline-none', draggable ? 'cursor-grab active:cursor-grabbing' : 'cursor-pointer')}
      onPointerDown={(event) => onDragStart(node.id, event)}
      onClick={() => onSelect(node.id)}
      onKeyDown={(event) => {
        if (event.key === 'Enter' || event.key === ' ') {
          event.preventDefault()
          onSelect(node.id)
        }
      }}
    >
      <rect
        width={NODE_W}
        height={NODE_H}
        rx={16}
        strokeWidth={borderless ? 0 : selected ? 3 : 1.5}
        className={cn(
          borderless
            ? selected ? 'fill-blue-500/10 stroke-none' : 'fill-transparent stroke-none'
            : cn('fill-card transition-all duration-300 group-hover:drop-shadow-lg', selected ? 'stroke-blue-500' : visualMeta.strokeClassName)
        )}
      />
      {!borderless && (
        <rect
          x={(NODE_W - ICON_BACKDROP_W) / 2}
          y={backdropY}
          width={ICON_BACKDROP_W}
          height={ICON_BACKDROP_H}
          rx={10}
          className={visualMeta.iconBackdropClassName}
        />
      )}
      <Icon
        x={iconX}
        y={iconY}
        width={iconWidth}
        height={iconHeight}
        strokeWidth={visualMeta.strokeWidth}
        className={cn('transition-transform duration-300 group-hover:scale-110', visualMeta.iconClassName)}
        aria-hidden
      />
      <circle cx={NODE_W - 12} cy={12} r={minimal ? 4.5 : 4} className={statusMeta.dotClassName} />
      <text
        x={NODE_W / 2}
        y={minimal ? 71 : 62}
        textAnchor="middle"
        className="fill-foreground text-[11px] font-semibold"
      >
        {truncateLabel(node.name)}
      </text>
      {!minimal && (
        <text
          x={NODE_W / 2}
          y={78}
          textAnchor="middle"
          className="fill-muted-foreground text-[10px]"
        >
          {visualMeta.subtitle}
        </text>
      )}
      <title>{`${node.name} (${node.ip}) · ${typeLabel}${roleLabel ? ` · ${roleLabel}` : ''} · ${statusMeta.label}`}</title>
    </g>
  )
}
