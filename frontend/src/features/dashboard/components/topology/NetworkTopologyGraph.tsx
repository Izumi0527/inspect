import React, { useMemo, useState } from 'react'
import { Check, LayoutGrid, Save } from 'lucide-react'
import toast from 'react-hot-toast'

import { Button } from '@/components/atoms'
import { cn } from '@/utils/cn'
import type { NetworkTopology } from '../../types'
import { useTopologyLayoutState } from '../../hooks/useTopologyLayoutState'
import { inferNodeRoles } from '../../utils/topologyRoles'
import { EmptyLinksHint } from './EmptyLinksHint'
import { TopologyCanvas } from './TopologyCanvas'
import { TopologyNodeDetail } from './TopologyNodeDetail'

interface NetworkTopologyGraphProps {
  topology: NetworkTopology
  // 有 devices:update 的用户可拖动节点并保存共享布局；其他人只能平移缩放
  canEditLayout?: boolean
  focusDeviceId?: number | null
  minimal?: boolean
  onSelectNode?: (nodeId: number) => void
}

export const NetworkTopologyGraph: React.FC<NetworkTopologyGraphProps> = ({
  topology,
  canEditLayout = false,
  focusDeviceId = null,
  minimal = false,
  onSelectNode,
}) => {
  const layoutState = useTopologyLayoutState(topology)
  const roles = useMemo(() => inferNodeRoles(topology), [topology])
  const [selectedId, setSelectedId] = useState<number | null>(null)
  const [savedVisible, setSavedVisible] = useState(false)
  const appliedFocusIdRef = React.useRef<number | null>(null)

  const nodeById = useMemo(
    () => new Map(topology.nodes.map((node) => [node.id, node])),
    [topology.nodes]
  )

  React.useEffect(() => {
    if (focusDeviceId == null) {
      appliedFocusIdRef.current = null
      return
    }
    if (appliedFocusIdRef.current === focusDeviceId) {
      return
    }
    if (nodeById.has(focusDeviceId)) {
      appliedFocusIdRef.current = focusDeviceId
      setSelectedId(focusDeviceId)
    }
  }, [focusDeviceId, nodeById])

  React.useEffect(() => {
    if (layoutState.dirty) {
      setSavedVisible(false)
    }
  }, [layoutState.dirty])

  const selectedNode = selectedId !== null ? nodeById.get(selectedId) ?? null : null
  const selectedLinks = selectedNode
    ? topology.links.filter((link) => link.source === selectedNode.id || link.target === selectedNode.id)
    : []

  if (topology.nodes.length === 0) {
    return null
  }

  const toggleSelect = (id: number) => {
    setSelectedId((current) => (current === id ? null : id))
    onSelectNode?.(id)
  }

  const handleSave = async () => {
    try {
      await layoutState.save()
      setSavedVisible(true)
      toast.success('拓扑布局已保存')
    } catch (error) {
      setSavedVisible(false)
      toast.error(error instanceof Error && error.message ? `保存拓扑布局失败：${error.message}` : '保存拓扑布局失败')
    }
  }

  return (
    <div className={cn('flex min-h-0 flex-1 flex-col', minimal ? 'gap-0' : 'gap-3')}>
      {!minimal && topology.links.length === 0 && <EmptyLinksHint nodes={topology.nodes} />}

      {!minimal && (
        <div className="flex flex-wrap items-center justify-end gap-2 text-xs text-muted-foreground">
          <div className="flex items-center gap-2">
            {savedVisible && !layoutState.dirty && (
              <span
                role="status"
                data-testid="topology-saved-indicator"
                className="inline-flex items-center gap-1 font-medium text-emerald-600 dark:text-emerald-400"
              >
                <Check className="h-3.5 w-3.5" aria-hidden />
                已保存
              </span>
            )}
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => {
                layoutState.resetLayout()
                layoutState.setViewport(null)
              }}
            >
              <LayoutGrid className="mr-1 h-3.5 w-3.5" />
              自动布局
            </Button>
            {canEditLayout && (
              <Button
                type="button"
                size="sm"
                disabled={!layoutState.dirty || layoutState.saving}
                onClick={handleSave}
              >
                <Save className="mr-1 h-3.5 w-3.5" />
                {layoutState.saving ? '保存中…' : '保存布局'}
              </Button>
            )}
          </div>
        </div>
      )}

      <TopologyCanvas
        topology={topology}
        autoLayout={layoutState.autoLayout}
        positions={layoutState.positions}
        roles={roles}
        selectedId={selectedId}
        onSelect={toggleSelect}
        viewport={layoutState.viewport}
        onViewportChange={layoutState.setViewport}
        canEdit={canEditLayout}
        minimal={minimal}
        onNodeMove={layoutState.moveNode}
      />

      {!minimal && selectedNode && (
        <TopologyNodeDetail
          node={selectedNode}
          role={roles.get(selectedNode.id)}
          links={selectedLinks}
          nodeById={nodeById}
        />
      )}
    </div>
  )
}
