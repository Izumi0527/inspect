import nextConfig from '../../../frontend/next.config.js'

describe('next.config.js 安全响应头', () => {
  it('应关闭 poweredByHeader 以避免返回 X-Powered-By 版本信息', () => {
    expect(nextConfig.poweredByHeader).toBe(false)
  })

  it('应在全局 /(.*) 规则中包含唯一且值为 none 的 X-Permitted-Cross-Domain-Policies', async () => {
    const rules = await nextConfig.headers()
    const globalRule = rules.find((rule: { source: string }) => rule.source === '/(.*)')
    expect(globalRule).toBeDefined()

    const matched = (globalRule?.headers ?? []).filter(
      (header: { key: string; value: string }) =>
        header.key.toLowerCase() === 'x-permitted-cross-domain-policies',
    )

    expect(matched).toHaveLength(1)
    expect(matched[0].value).toBe('none')
  })

  it('应在全局 /(.*) 规则中包含唯一且值为 SAMEORIGIN 的 X-Frame-Options', async () => {
    const rules = await nextConfig.headers()
    const globalRule = rules.find((rule: { source: string }) => rule.source === '/(.*)')
    expect(globalRule).toBeDefined()

    const matched = (globalRule?.headers ?? []).filter(
      (header: { key: string; value: string }) =>
        header.key.toLowerCase() === 'x-frame-options',
    )

    expect(matched).toHaveLength(1)
    expect(matched[0].value).toBe('SAMEORIGIN')
  })

  it('应在全局 /(.*) 规则中包含唯一且值为 noopen 的 X-Download-Options', async () => {
    const rules = await nextConfig.headers()
    const globalRule = rules.find((rule: { source: string }) => rule.source === '/(.*)')
    expect(globalRule).toBeDefined()

    const matched = (globalRule?.headers ?? []).filter(
      (header: { key: string; value: string }) =>
        header.key.toLowerCase() === 'x-download-options',
    )

    expect(matched).toHaveLength(1)
    expect(matched[0].value).toBe('noopen')
  })

  it('生产同源环境下应在全局 /(.*) 规则中包含唯一且严格收敛的 Content-Security-Policy', async () => {
    const prevNodeEnv = process.env.NODE_ENV
    const prevApiUrl = process.env.NEXT_PUBLIC_API_URL
    const prevWsUrl = process.env.NEXT_PUBLIC_WS_URL
    try {
      process.env.NODE_ENV = 'production'
      delete process.env.NEXT_PUBLIC_API_URL
      delete process.env.NEXT_PUBLIC_WS_URL
      jest.resetModules()
      const freshConfig = require('../../../frontend/next.config.js')
      const rules = await freshConfig.headers()
      const globalRule = rules.find((rule: { source: string }) => rule.source === '/(.*)')
      expect(globalRule).toBeDefined()

      const matched = (globalRule?.headers ?? []).filter(
        (header: { key: string; value: string }) =>
          header.key.toLowerCase() === 'content-security-policy',
      )

      expect(matched).toHaveLength(1)
      const csp = matched[0].value
      expect(csp).toContain("default-src 'self'")
      expect(csp).toContain("object-src 'none'")
      expect(csp).toContain("base-uri 'self'")
      expect(csp).toContain("frame-src 'self' blob:")
      expect(csp).toContain("frame-ancestors 'self'")
      expect(csp).toContain("connect-src 'self' wss:")
      expect(csp).not.toContain("'unsafe-eval'")
    } finally {
      if (prevNodeEnv === undefined) delete process.env.NODE_ENV
      else process.env.NODE_ENV = prevNodeEnv
      if (prevApiUrl === undefined) delete process.env.NEXT_PUBLIC_API_URL
      else process.env.NEXT_PUBLIC_API_URL = prevApiUrl
      if (prevWsUrl === undefined) delete process.env.NEXT_PUBLIC_WS_URL
      else process.env.NEXT_PUBLIC_WS_URL = prevWsUrl
    }
  })

  it('跨端口部署时应将合法 API 与 WS Origin 注入 connect-src/form-action/frame-src', async () => {
    const prevNodeEnv = process.env.NODE_ENV
    const prevApiUrl = process.env.NEXT_PUBLIC_API_URL
    const prevWsUrl = process.env.NEXT_PUBLIC_WS_URL
    try {
      process.env.NODE_ENV = 'production'
      process.env.NEXT_PUBLIC_API_URL = 'http://localhost:9165/api/v1'
      process.env.NEXT_PUBLIC_WS_URL = 'ws://localhost:9165'
      jest.resetModules()
      const freshConfig = require('../../../frontend/next.config.js')
      const rules = await freshConfig.headers()
      const globalRule = rules.find((rule: { source: string }) => rule.source === '/(.*)')
      const matched = (globalRule?.headers ?? []).filter(
        (header: { key: string; value: string }) =>
          header.key.toLowerCase() === 'content-security-policy',
      )

      expect(matched).toHaveLength(1)
      const directives = Object.fromEntries(
        matched[0].value.split('; ').map((part: string) => {
          const idx = part.indexOf(' ')
          return idx === -1 ? [part, ''] : [part.slice(0, idx), part.slice(idx + 1)]
        }),
      )
      expect(directives['connect-src']).toContain('http://localhost:9165')
      expect(directives['connect-src']).toContain('ws://localhost:9165')
      expect(directives['form-action']).toContain('http://localhost:9165')
      expect(directives['frame-src']).toContain('http://localhost:9165')
    } finally {
      if (prevNodeEnv === undefined) delete process.env.NODE_ENV
      else process.env.NODE_ENV = prevNodeEnv
      if (prevApiUrl === undefined) delete process.env.NEXT_PUBLIC_API_URL
      else process.env.NEXT_PUBLIC_API_URL = prevApiUrl
      if (prevWsUrl === undefined) delete process.env.NEXT_PUBLIC_WS_URL
      else process.env.NEXT_PUBLIC_WS_URL = prevWsUrl
    }
  })

  it('配置非法或注入环境变量时应安全忽略且不污染 CSP', async () => {
    const prevNodeEnv = process.env.NODE_ENV
    const prevApiUrl = process.env.NEXT_PUBLIC_API_URL
    const prevWsUrl = process.env.NEXT_PUBLIC_WS_URL
    try {
      process.env.NODE_ENV = 'production'
      process.env.NEXT_PUBLIC_API_URL = 'javascript:alert(1); script-src *'
      delete process.env.NEXT_PUBLIC_WS_URL
      jest.resetModules()
      const freshConfig = require('../../../frontend/next.config.js')
      const rules = await freshConfig.headers()
      const globalRule = rules.find((rule: { source: string }) => rule.source === '/(.*)')
      const matched = (globalRule?.headers ?? []).filter(
        (header: { key: string; value: string }) =>
          header.key.toLowerCase() === 'content-security-policy',
      )

      expect(matched).toHaveLength(1)
      const csp = matched[0].value
      expect(csp).not.toContain('javascript:')
      expect(csp).not.toContain('script-src *')
    } finally {
      if (prevNodeEnv === undefined) delete process.env.NODE_ENV
      else process.env.NODE_ENV = prevNodeEnv
      if (prevApiUrl === undefined) delete process.env.NEXT_PUBLIC_API_URL
      else process.env.NEXT_PUBLIC_API_URL = prevApiUrl
      if (prevWsUrl === undefined) delete process.env.NEXT_PUBLIC_WS_URL
      else process.env.NEXT_PUBLIC_WS_URL = prevWsUrl
    }
  })

  it('NEXT_PUBLIC_WS_URL 配置为 http/https 时应归一化为 ws/wss 注入 connect-src', async () => {
    const prevNodeEnv = process.env.NODE_ENV
    const prevApiUrl = process.env.NEXT_PUBLIC_API_URL
    const prevWsUrl = process.env.NEXT_PUBLIC_WS_URL
    try {
      process.env.NODE_ENV = 'production'
      delete process.env.NEXT_PUBLIC_API_URL

      for (const [input, expected] of [
        ['http://192.168.1.10:9165/api/v1', 'ws://192.168.1.10:9165'],
        ['https://ws.example.com/api/v1/ws', 'wss://ws.example.com'],
      ] as const) {
        process.env.NEXT_PUBLIC_WS_URL = input
        jest.resetModules()
        const freshConfig = require('../../../frontend/next.config.js')
        const rules = await freshConfig.headers()
        const globalRule = rules.find((rule: { source: string }) => rule.source === '/(.*)')
        const matched = (globalRule?.headers ?? []).filter(
          (header: { key: string; value: string }) =>
            header.key.toLowerCase() === 'content-security-policy',
        )

        expect(matched).toHaveLength(1)
        const directives = Object.fromEntries(
          matched[0].value.split('; ').map((part: string) => {
            const idx = part.indexOf(' ')
            return idx === -1 ? [part, ''] : [part.slice(0, idx), part.slice(idx + 1)]
          }),
        )
        expect(directives['connect-src']).toContain(expected)
      }
    } finally {
      if (prevNodeEnv === undefined) delete process.env.NODE_ENV
      else process.env.NODE_ENV = prevNodeEnv
      if (prevApiUrl === undefined) delete process.env.NEXT_PUBLIC_API_URL
      else process.env.NEXT_PUBLIC_API_URL = prevApiUrl
      if (prevWsUrl === undefined) delete process.env.NEXT_PUBLIC_WS_URL
      else process.env.NEXT_PUBLIC_WS_URL = prevWsUrl
    }
  })
})
