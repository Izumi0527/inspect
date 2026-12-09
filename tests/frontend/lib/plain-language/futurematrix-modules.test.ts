import { describeVRPModule } from '@/lib/plain-language/dictionary'

describe('FutureMatrix 新增 VRP 日志模块中文词典', () => {
  it('覆盖 CLOUDMNG / IFMCOMM / SYSMNG / WEBM', () => {
    expect(describeVRPModule('CLOUDMNG')).toBe('云管理')
    expect(describeVRPModule('ifmcomm')).toBe('接口公共管理')
    expect(describeVRPModule('SYSMNG')).toBe('系统管理')
    expect(describeVRPModule('webm')).toBe('Web 网管')
  })

  it('覆盖 AC/FIT AP 与 S1720 新增 VRP 模块词典', () => {
    expect(describeVRPModule('WSRV')).toBe('无线业务管理')
    expect(describeVRPModule('wcwp')).toBe('无线 CAPWAP 隧道')
    expect(describeVRPModule('IPS')).toBe('入侵防御')
    expect(describeVRPModule('AV')).toBe('反病毒检测')
    expect(describeVRPModule('ENVMON')).toBe('环境监控')
    expect(describeVRPModule('adp_mstp')).toBe('MSTP 适配')
    expect(describeVRPModule('ISIS-STD')).toBe('IS-IS 标准路由')
  })
})
