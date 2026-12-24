import {
  resolveSwitchPortProfile,
  type SwitchPortProfile,
} from '@/features/dashboard/utils/switchModelSpec'

interface SwitchModelCase {
  model: string
  expected: SwitchPortProfile | null
  vendor?: string
}

describe('resolveSwitchPortProfile', () => {
  const cases: SwitchModelCase[] = [
    // 8 电 2 光
    { model: 'S5735-L8T2S-A', expected: '8e-2f', vendor: 'Huawei' },
    { model: 'S5700-10P-LI-AC', expected: '8e-2f', vendor: 'Huawei' },
    { model: 'S1720-10GW-2P', expected: '8e-2f', vendor: 'Huawei' },
    { model: 'C1000-8T-2G-L', expected: '8e-2f', vendor: 'Cisco' },
    { model: 'WS-C2960C-8TC-L', expected: '8e-2f', vendor: 'Cisco' },
    { model: '8电2光', expected: '8e-2f' },

    // 8 电 4 光
    { model: 'S5735-L8T4S-A1', expected: '8e-4f', vendor: 'Huawei' },
    { model: 'S5720-12TP-LI-AC', expected: '8e-4f', vendor: 'Huawei' },
    { model: 'S5735-L8T4X-A1', expected: '8e-4f', vendor: 'Huawei' },
    { model: '8E-4F', expected: '8e-4f' },

    // 24 电 4 光
    { model: 'S5735-S24T4XE-V2', expected: '24e-4f', vendor: 'Huawei' },
    { model: 'S5736-S24T4XC', expected: '24e-4f', vendor: 'Huawei' },
    { model: 'S5736-S24U4XC', expected: '24e-4f', vendor: 'Huawei' },
    { model: 'S5736-S24UM4XC', expected: '24e-4f', vendor: 'Huawei' },
    { model: 'S5755-H24UN4Y2CZ', expected: '24e-4f', vendor: 'Huawei' },
    { model: 'S5700-28P-LI-AC', expected: '24e-4f', vendor: 'Huawei' },
    { model: 'S5130S-28S-EI', expected: '24e-4f', vendor: 'H3C' },
    { model: 'WS-C2960-24TT-L', expected: '24e-4f', vendor: 'Cisco' },
    { model: 'RG-S2910-24GT4XS-E', expected: '24e-4f', vendor: 'Ruijie' },
    { model: '24电4光', expected: '24e-4f' },

    // 48 电 4 光
    { model: 'S5735-S48T4X', expected: '48e-4f', vendor: 'Huawei' },
    { model: 'S5736-S48T4XC', expected: '48e-4f', vendor: 'Huawei' },
    { model: 'S5736-S48U4XC', expected: '48e-4f', vendor: 'Huawei' },
    { model: 'S5755-H48UN4Y2CZ', expected: '48e-4f', vendor: 'Huawei' },
    { model: 'S5720-52X-LI-AC', expected: '48e-4f', vendor: 'Huawei' },
    { model: 'S5130S-52S-EI', expected: '48e-4f', vendor: 'H3C' },
    { model: 'C9200L-48P-4X', expected: '48e-4f', vendor: 'Cisco' },
    { model: 'RG-S2910-48GT4XS-E', expected: '48e-4f', vendor: 'Ruijie' },
    { model: '48电4光', expected: '48e-4f' },

    // 24 光 4 光
    { model: 'S5736-S24S4XC', expected: '24f-4f', vendor: 'Huawei' },
    { model: 'S5735-S24S4J', expected: '24f-4f', vendor: 'Huawei' },
    { model: '24S4J', expected: '24f-4f' },
    { model: 'S5720-28X-SI-24S-AC', expected: '24f-4f', vendor: 'Huawei' },
    { model: 'S5130S-28F-EI', expected: '24f-4f', vendor: 'H3C' },
    { model: 'S6730-H24X6C', expected: '24f-4f', vendor: 'Huawei' },
    { model: 'C9300-24S', expected: '24f-4f', vendor: 'Cisco' },
    { model: '24光4光', expected: '24f-4f' },

    // 48 光 4 光
    { model: 'S5735-S48S4X', expected: '48f-4f', vendor: 'Huawei' },
    { model: 'S5736-S48S4XC', expected: '48f-4f', vendor: 'Huawei' },
    { model: '48S4J', expected: '48f-4f' },
    { model: 'S6730-H48X6C', expected: '48f-4f', vendor: 'Huawei' },
    { model: 'S6735-S48X6C', expected: '48f-4f', vendor: 'Huawei' },
    { model: 'S5130S-52F-EI', expected: '48f-4f', vendor: 'H3C' },
    { model: 'RG-S5750-H-48SFP4XS', expected: '48f-4f', vendor: 'Ruijie' },
    { model: '48光4光', expected: '48f-4f' },

    // 框式/模块化核心排除
    { model: 'Quidway S7706', expected: null, vendor: 'Huawei' },
    { model: 'S12700', expected: null, vendor: 'Huawei' },
    { model: 'S12700E-8', expected: null, vendor: 'Huawei' },
    { model: 'S16700', expected: null, vendor: 'Huawei' },
    { model: 'S10506', expected: null, vendor: 'H3C' },
    { model: 'WS-C6509-E', expected: null, vendor: 'Cisco' },
    { model: 'C9407R', expected: null, vendor: 'Cisco' },
    { model: 'C9606R', expected: null, vendor: 'Cisco' },

    // 空值与未知型号
    { model: '', expected: null },
    { model: '   ', expected: null },
    { model: 'S5700', expected: null, vendor: 'Huawei' },
    { model: 'Unknown-Model', expected: null },
  ]

  it.each(cases)('型号 $model 解析为 $expected', ({ model, expected, vendor }) => {
    expect(resolveSwitchPortProfile(model, vendor)).toBe(expected)
  })

  it('未传型号或超长输入安全返回 null', () => {
    expect(resolveSwitchPortProfile(undefined)).toBeNull()
    expect(resolveSwitchPortProfile('X'.repeat(5000))).toBeNull()
  })
})
