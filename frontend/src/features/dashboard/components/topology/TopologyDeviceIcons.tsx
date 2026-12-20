import React from 'react'

import type { SwitchPortProfile } from '../../utils/switchModelSpec'

type DeviceSvgProps = React.SVGProps<SVGSVGElement>

export interface SwitchIconMeta {
  src: string
  viewBoxWidth: number
  viewBoxHeight: number
  iconWidth: number
  iconHeight: number
  label: string
}

export const SWITCH_ICON_SPECS: Record<SwitchPortProfile, SwitchIconMeta> = {
  '8e-2f': {
    src: '/icons/topology/switch-8e-2f.png',
    viewBoxWidth: 512,
    viewBoxHeight: 234,
    iconWidth: 80,
    iconHeight: 37,
    label: '8电2光',
  },
  '8e-4f': {
    src: '/icons/topology/switch-8e-4f.png',
    viewBoxWidth: 512,
    viewBoxHeight: 234,
    iconWidth: 80,
    iconHeight: 37,
    label: '8电4光',
  },
  '24e-4f': {
    src: '/icons/topology/switch-24e-4f.png',
    viewBoxWidth: 512,
    viewBoxHeight: 208,
    iconWidth: 88,
    iconHeight: 36,
    label: '24电4光',
  },
  '48e-4f': {
    src: '/icons/topology/switch-48e-4f.png',
    viewBoxWidth: 512,
    viewBoxHeight: 208,
    iconWidth: 88,
    iconHeight: 36,
    label: '48电4光',
  },
  '24f-4f': {
    src: '/icons/topology/switch-24f-4f.png',
    viewBoxWidth: 512,
    viewBoxHeight: 234,
    iconWidth: 88,
    iconHeight: 40,
    label: '24光4光',
  },
  '48f-4f': {
    src: '/icons/topology/switch-48f-4f.png',
    viewBoxWidth: 512,
    viewBoxHeight: 234,
    iconWidth: 88,
    iconHeight: 40,
    label: '48光4光',
  },
}

export const FIREWALL_ICON_SPEC: SwitchIconMeta = {
  src: '/icons/topology/firewall-2d.png',
  viewBoxWidth: 512,
  viewBoxHeight: 234,
  iconWidth: 88,
  iconHeight: 40,
  label: '防火墙',
}

export const WIRELESS_CONTROLLER_ICON_SPEC: SwitchIconMeta = {
  src: '/icons/topology/wireless-controller-2d.png',
  viewBoxWidth: 512,
  viewBoxHeight: 234,
  iconWidth: 88,
  iconHeight: 40,
  label: '无线控制器',
}

const createTopologyImageIcon = (spec: SwitchIconMeta, name: string): React.FC<DeviceSvgProps> => {
  const TopologyImageIcon: React.FC<DeviceSvgProps> = (props) => (
    <svg viewBox={`0 0 ${spec.viewBoxWidth} ${spec.viewBoxHeight}`} fill="none" {...props}>
      <image
        href={spec.src}
        x="0"
        y="0"
        width={spec.viewBoxWidth}
        height={spec.viewBoxHeight}
        preserveAspectRatio="xMidYMid meet"
      />
    </svg>
  )
  TopologyImageIcon.displayName = name
  return TopologyImageIcon
}

const createSwitchImageIcon = (profile: SwitchPortProfile): React.FC<DeviceSvgProps> =>
  createTopologyImageIcon(SWITCH_ICON_SPECS[profile], `SwitchIcon(${profile})`)

/** 核心交换机：机箱底座 + 四向高速骨干交换核心矩阵 */
export const CoreSwitchIcon: React.FC<DeviceSvgProps> = ({ strokeWidth = 2, ...props }) => (
  <svg
    viewBox="0 0 36 36"
    fill="none"
    stroke="currentColor"
    strokeWidth={strokeWidth}
    strokeLinecap="round"
    strokeLinejoin="round"
    {...props}
  >
    <rect x="4" y="4" width="28" height="28" rx="5" fill="currentColor" fillOpacity="0.06" />
    <rect x="12" y="12" width="12" height="12" rx="2.5" fill="currentColor" fillOpacity="0.14" />
    <circle cx="18" cy="18" r="2" fill="currentColor" stroke="none" />
    <path d="M18 7v5M16 9l2-2 2 2" />
    <path d="M18 29v-5M16 27l2 2 2-2" />
    <path d="M7 18h5M9 16l-2 2 2 2" />
    <path d="M29 18h-5M27 16l2 2-2 2" />
  </svg>
)

/** 汇聚交换机：上行收敛 + 叠层机身 + 下行三路分布分支 */
export const AggregationSwitchIcon: React.FC<DeviceSvgProps> = ({ strokeWidth = 1.75, ...props }) => (
  <svg
    viewBox="0 0 36 36"
    fill="none"
    stroke="currentColor"
    strokeWidth={strokeWidth}
    strokeLinecap="round"
    strokeLinejoin="round"
    {...props}
  >
    <path d="M18 4v6M15.5 6.5L18 4l2.5 2.5" />
    <rect x="6" y="10.5" width="24" height="6.5" rx="2" fill="currentColor" fillOpacity="0.1" />
    <rect x="6" y="19" width="24" height="6.5" rx="2" fill="currentColor" fillOpacity="0.06" />
    <circle cx="10.5" cy="13.75" r="1" fill="currentColor" stroke="none" />
    <circle cx="14.5" cy="13.75" r="1" fill="currentColor" stroke="none" />
    <circle cx="10.5" cy="22.25" r="1" fill="currentColor" stroke="none" />
    <circle cx="14.5" cy="22.25" r="1" fill="currentColor" stroke="none" />
    <path d="M18 25.5v3.5M10 29h16M10 29v3M18 29v3M26 29v3" />
  </svg>
)

/** 2D 卡通交换机图标（按端口规格划分） */
export const Switch8E2FIcon = createSwitchImageIcon('8e-2f')
export const Switch8E4FIcon = createSwitchImageIcon('8e-4f')
export const Switch24E4FIcon = createSwitchImageIcon('24e-4f')
export const Switch48E4FIcon = createSwitchImageIcon('48e-4f')
export const Switch24F4FIcon = createSwitchImageIcon('24f-4f')
export const Switch48F4FIcon = createSwitchImageIcon('48f-4f')

// 向后兼容默认接入交换机别名
export const ACCESS_SWITCH_ICON_SRC = SWITCH_ICON_SPECS['24e-4f'].src
export const AccessSwitchIcon = Switch24E4FIcon

/** 通用防火墙与无线控制器 2D 卡通图标 */
export const Firewall2DIcon = createTopologyImageIcon(FIREWALL_ICON_SPEC, 'Firewall2DIcon')
export const WirelessController2DIcon = createTopologyImageIcon(
  WIRELESS_CONTROLLER_ICON_SPEC,
  'WirelessController2DIcon',
)

/** 路由器：经典圆盘四向交叉箭头 */
export const RouterDeviceIcon: React.FC<DeviceSvgProps> = ({ strokeWidth = 1.75, ...props }) => (
  <svg
    viewBox="0 0 36 36"
    fill="none"
    stroke="currentColor"
    strokeWidth={strokeWidth}
    strokeLinecap="round"
    strokeLinejoin="round"
    {...props}
  >
    <circle cx="18" cy="18" r="13" fill="currentColor" fillOpacity="0.08" />
    <path d="M18 9v6M16 13l2 2 2-2" />
    <path d="M18 27v-6M16 23l2-2 2 2" />
    <path d="M9 18h6M11 16l-2 2 2 2" />
    <path d="M27 18h-6M25 16l2 2-2 2" />
  </svg>
)

/** 防火墙：带城墙纹理的防护盾牌 */
export const FirewallDeviceIcon: React.FC<DeviceSvgProps> = ({ strokeWidth = 1.75, ...props }) => (
  <svg
    viewBox="0 0 36 36"
    fill="none"
    stroke="currentColor"
    strokeWidth={strokeWidth}
    strokeLinecap="round"
    strokeLinejoin="round"
    {...props}
  >
    <path
      d="M18 4.5L7.5 8.8v7.8c0 6.8 4.5 12.6 10.5 14.9 6-2.3 10.5-8.1 10.5-14.9V8.8L18 4.5z"
      fill="currentColor"
      fillOpacity="0.08"
    />
    <path d="M10.5 15h15M11.5 20.5h13M18 10v5M14.5 15v5.5M21.5 15v5.5M18 20.5v5.5" />
  </svg>
)
