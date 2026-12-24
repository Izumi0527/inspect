/**
 * 交换机端口规格图标档案，与 `public/icons/topology/switch-*.png` 一一对应。
 */
export type SwitchPortProfile =
  | '8e-2f'
  | '8e-4f'
  | '24e-4f'
  | '48e-4f'
  | '24f-4f'
  | '48f-4f'

const MAX_MODEL_LENGTH = 128

// 框式/模块化核心交换机排除规则：保持框式/核心图标，不归入固定盒式端口规格
const MODULAR_CORE_PATTERN =
  /\b(?:S77\d{2}|S87\d{2}|S127\d{2}|S167\d{2}|S75\d{2}|S105\d{2}|S125\d{2}|WS-C65\d{2}|C94\d{2}|C96\d{2}|N18\d{3})\b/i

interface ProfileRule {
  pattern: RegExp
  profile: SwitchPortProfile
}

// Rule 1: 显式中文或简写规格说明
const EXPLICIT_RULES: readonly ProfileRule[] = [
  { pattern: /(?:^|[^0-9])8(?:电|E)[-\s/+]*2(?:光|F)/i, profile: '8e-2f' },
  { pattern: /(?:^|[^0-9])8(?:电|E)[-\s/+]*4(?:光|F)/i, profile: '8e-4f' },
  { pattern: /(?:^|[^0-9])24(?:电|E)[-\s/+]*4(?:光|F)/i, profile: '24e-4f' },
  { pattern: /(?:^|[^0-9])48(?:电|E)[-\s/+]*4(?:光|F)/i, profile: '48e-4f' },
  { pattern: /(?:^|[^0-9])24(?:光|F)[-\s/+]*4(?:光|F)/i, profile: '24f-4f' },
  { pattern: /(?:^|[^0-9])48(?:光|F)[-\s/+]*4(?:光|F)/i, profile: '48f-4f' },
]

// Rule 2: 显式下行口数 + 介质 + 上行口数（适用华为 S573x/S673x/S310/S530、锐捷 GT/SFP、思科 Catalyst/C9xxx）
// 注：仅匹配 8/24/48，避免将 H3C 的 -28S / -52S（电口下行 + 万兆光上行）误判为全光口。
const DOWNLINK_RULES: readonly ProfileRule[] = [
  {
    pattern: /(?<![0-9])8(?:GT|GE|TE|T|P|LP|TC|PC|UX|UM|UN|M)[-\s]?(?:2X2G|4(?:SFP|XS|XE|XC|S|X|G|Q|C|F))/i,
    profile: '8e-4f',
  },
  {
    pattern: /(?<![0-9])8(?:GT|GE|TE|T|P|LP|TC|PC|UX|UM|UN|M)[-\s]?2(?:SFP|XS|XE|XC|S|X|G|Q|C|F)/i,
    profile: '8e-2f',
  },
  {
    pattern: /(?<![0-9])8(?:TC|PC)(?:[-_\s]|$)/i,
    profile: '8e-2f',
  },
  {
    pattern: /(?<![0-9])48(?:SFP|XS|VS|FS|F|S|X|Y)(?:\d+(?:XS|XE|XC|SFP|S|X|Q|C|CQ|Y|G|F|J)|[-_/]|$)/i,
    profile: '48f-4f',
  },
  {
    pattern: /(?<![0-9])24(?:SFP|XS|VS|FS|F|S|X|Y)(?:\d+(?:XS|XE|XC|SFP|S|X|Q|C|CQ|Y|G|F|J)|[-_/]|$)/i,
    profile: '24f-4f',
  },
  {
    pattern: /(?<![0-9])48(?:GT|GE|TE|TS|TT|TP|T|P|LP|UX|UM|UN|M|U|G)(?:\d|[-_/]|$)/i,
    profile: '48e-4f',
  },
  {
    pattern: /(?<![0-9])24(?:GT|GE|TE|TS|TT|TP|T|P|LP|UX|UM|UN|M|U|G)(?:\d|[-_/]|$)/i,
    profile: '24e-4f',
  },
]

// Rule 3: 总端口数命名（适用华为老款 S5700/S5720/S2700/S1720、H3C S5130/S5560、部分锐捷）
const TOTAL_PORT_RULES: readonly ProfileRule[] = [
  { pattern: /(?:[-_\s])(?:52|54|56)F(?:[-_\s]|$)/i, profile: '48f-4f' },
  { pattern: /(?:[-_\s])(?:52|54|56)(?:TP|GT|P|T|S|X|C|G)/i, profile: '48e-4f' },
  { pattern: /(?:[-_\s])(?:26|28|30)F(?:[-_\s]|$)/i, profile: '24f-4f' },
  { pattern: /(?:[-_\s])(?:26|28|30)(?:TP|GT|P|T|S|X|C|G)/i, profile: '24e-4f' },
  { pattern: /(?:[-_\s])12(?:TP|GT|P|T|S|X|G)/i, profile: '8e-4f' },
  { pattern: /(?:[-_\s])(?:9|10)(?:TP|GW|GT|P|T|S|X|G)/i, profile: '8e-2f' },
]

/**
 * 根据交换机具体型号推断对应的拓扑端口图标规格；框式核心或未知型号返回 null。
 */
export function resolveSwitchPortProfile(
  model?: string,
  vendor?: string,
): SwitchPortProfile | null {
  if (!model) return null
  const normalized = model.trim().slice(0, MAX_MODEL_LENGTH)
  if (!normalized) return null

  if (MODULAR_CORE_PATTERN.test(normalized)) {
    return null
  }

  // 预留 vendor 参数以兼容未来按厂商细化冲突型号
  void vendor

  for (const rule of EXPLICIT_RULES) {
    if (rule.pattern.test(normalized)) return rule.profile
  }
  for (const rule of DOWNLINK_RULES) {
    if (rule.pattern.test(normalized)) return rule.profile
  }
  for (const rule of TOTAL_PORT_RULES) {
    if (rule.pattern.test(normalized)) return rule.profile
  }
  return null
}
