import { getApiBaseUrl, getApiOrigin, httpClient } from '@/lib/api-client'
import { getWebSocketOrigin, wsManager } from '@/lib/websocket'

type MockLocationShape = {
  origin: string
  protocol: string
  host: string
  href: string
}

class MockWebSocket {
  static CONNECTING = 0
  static OPEN = 1
  static CLOSING = 2
  static CLOSED = 3

  static instances: MockWebSocket[] = []

  url: string
  readyState = MockWebSocket.CONNECTING
  onopen: ((event?: unknown) => void) | null = null
  onmessage: ((event: unknown) => void) | null = null
  onerror: (() => void) | null = null
  onclose: ((event: { reason?: string }) => void) | null = null

  constructor(url: string) {
    this.url = url
    MockWebSocket.instances.push(this)
  }

  send(): void {}

  close(): void {
    this.readyState = MockWebSocket.CLOSED
    this.onclose?.({ reason: 'client_close' })
  }

  triggerOpen(): void {
    this.readyState = MockWebSocket.OPEN
    this.onopen?.({})
  }
}

const setNodeEnv = (value: string | undefined): void => {
  const env = process.env as Record<string, string | undefined>
  if (value === undefined) {
    delete env.NODE_ENV
  } else {
    env.NODE_ENV = value
  }
}

const setWindowLocation = (loc: MockLocationShape | undefined): void => {
  Object.defineProperty(window, 'location', {
    value: loc as unknown as Location,
    configurable: true,
    writable: true,
  })
}

describe('运行时同源推导与 standalone 配置', () => {
  const originalApiUrl = process.env.NEXT_PUBLIC_API_URL
  const originalWsUrl = process.env.NEXT_PUBLIC_WS_URL
  const originalNodeEnv = process.env.NODE_ENV
  const originalStandalone = process.env.NEXT_OUTPUT_STANDALONE
  const originalLocation = window.location
  const originalWebSocket = global.WebSocket
  const originalFetch = global.fetch

  beforeEach(() => {
    MockWebSocket.instances = []
    global.WebSocket = MockWebSocket as unknown as typeof WebSocket
  })

  afterEach(() => {
    wsManager.disconnect()
    if (originalApiUrl === undefined) {
      delete process.env.NEXT_PUBLIC_API_URL
    } else {
      process.env.NEXT_PUBLIC_API_URL = originalApiUrl
    }
    if (originalWsUrl === undefined) {
      delete process.env.NEXT_PUBLIC_WS_URL
    } else {
      process.env.NEXT_PUBLIC_WS_URL = originalWsUrl
    }
    if (originalStandalone === undefined) {
      delete process.env.NEXT_OUTPUT_STANDALONE
    } else {
      process.env.NEXT_OUTPUT_STANDALONE = originalStandalone
    }
    setNodeEnv(originalNodeEnv)
    Object.defineProperty(window, 'location', {
      value: originalLocation,
      configurable: true,
      writable: true,
    })
    global.WebSocket = originalWebSocket
    global.fetch = originalFetch
  })

  describe('api-client getApiOrigin / getApiBaseUrl', () => {
    it('显式配置 NEXT_PUBLIC_API_URL 时直接规范去除尾部斜杠并返回', () => {
      setNodeEnv('production')
      setWindowLocation({
        origin: 'https://panel.example.com',
        protocol: 'https:',
        host: 'panel.example.com',
        href: 'https://panel.example.com/',
      })
      process.env.NEXT_PUBLIC_API_URL = 'https://api.example.com///'

      expect(getApiOrigin()).toBe('https://api.example.com')
      expect(getApiBaseUrl()).toBe('https://api.example.com/api/v1')
    })

    it('配置为 same-origin 时，在浏览器环境自动返回 window.location.origin', () => {
      setNodeEnv('development')
      setWindowLocation({
        origin: 'https://inspect.internal:8443/',
        protocol: 'https:',
        host: 'inspect.internal:8443',
        href: 'https://inspect.internal:8443/dashboard',
      })
      process.env.NEXT_PUBLIC_API_URL = 'same-origin'

      expect(getApiOrigin()).toBe('https://inspect.internal:8443')
      expect(getApiBaseUrl()).toBe('https://inspect.internal:8443/api/v1')
    })

    it('生产环境未配置 NEXT_PUBLIC_API_URL 或为空字符串时自动同源推导', async () => {
      setNodeEnv('production')
      setWindowLocation({
        origin: 'http://192.168.10.20:8080',
        protocol: 'http:',
        host: '192.168.10.20:8080',
        href: 'http://192.168.10.20:8080/',
      })
      delete process.env.NEXT_PUBLIC_API_URL

      expect(getApiOrigin()).toBe('http://192.168.10.20:8080')

      process.env.NEXT_PUBLIC_API_URL = '   '
      expect(getApiOrigin()).toBe('http://192.168.10.20:8080')

      const fetchMock = jest.fn().mockResolvedValue(
        new Response(JSON.stringify({ ok: true }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        }),
      )
      global.fetch = fetchMock

      await httpClient.get('/health')
      expect(fetchMock).toHaveBeenCalledWith(
        'http://192.168.10.20:8080/api/v1/health',
        expect.objectContaining({ method: 'GET' }),
      )
    })

    it('开发环境未配置 NEXT_PUBLIC_API_URL 时回退默认地址 127.0.0.1:9000', () => {
      setNodeEnv('development')
      setWindowLocation({
        origin: 'http://localhost:13000',
        protocol: 'http:',
        host: 'localhost:13000',
        href: 'http://localhost:13000/',
      })
      delete process.env.NEXT_PUBLIC_API_URL

      expect(getApiOrigin()).toBe('http://127.0.0.1:9000')
      expect(getApiBaseUrl()).toBe('http://127.0.0.1:9000/api/v1')
    })

    it('无浏览器 location.origin 时即使处于 production 或 same-origin 也回退默认地址', () => {
      setNodeEnv('production')
      setWindowLocation(undefined)
      process.env.NEXT_PUBLIC_API_URL = 'same-origin'

      expect(getApiOrigin()).toBe('http://127.0.0.1:9000')
    })
  })

  describe('websocket getWebSocketOrigin / wsManager.connect', () => {
    it('显式配置 NEXT_PUBLIC_WS_URL 时保持归一化行为', async () => {
      setNodeEnv('production')
      setWindowLocation({
        origin: 'https://panel.example.com',
        protocol: 'https:',
        host: 'panel.example.com',
        href: 'https://panel.example.com/',
      })
      process.env.NEXT_PUBLIC_WS_URL = 'https://ws.example.com/'

      expect(getWebSocketOrigin()).toBe('wss://ws.example.com')

      const connectPromise = wsManager.connect('42')
      expect(MockWebSocket.instances[0]?.url).toBe('wss://ws.example.com/api/v1/ws/42')
      MockWebSocket.instances[0]?.triggerOpen()
      await connectPromise
    })

    it('配置为 same-origin 时按页面协议与 host 推导 ws/wss 地址', async () => {
      setNodeEnv('development')
      process.env.NEXT_PUBLIC_WS_URL = 'same-origin'

      setWindowLocation({
        origin: 'https://inspect.example.com:8443',
        protocol: 'https:',
        host: 'inspect.example.com:8443',
        href: 'https://inspect.example.com:8443/',
      })
      expect(getWebSocketOrigin()).toBe('wss://inspect.example.com:8443')

      const p1 = wsManager.connect('7')
      expect(MockWebSocket.instances[0]?.url).toBe('wss://inspect.example.com:8443/api/v1/ws/7')
      MockWebSocket.instances[0]?.triggerOpen()
      await p1
      wsManager.disconnect()

      setWindowLocation({
        origin: 'http://10.20.30.40:8080',
        protocol: 'http:',
        host: '10.20.30.40:8080',
        href: 'http://10.20.30.40:8080/',
      })
      expect(getWebSocketOrigin()).toBe('ws://10.20.30.40:8080')
    })

    it('生产环境未配置 NEXT_PUBLIC_WS_URL 或为空时自动同源推导', () => {
      setNodeEnv('production')
      setWindowLocation({
        origin: 'https://prod.example.com',
        protocol: 'https:',
        host: 'prod.example.com',
        href: 'https://prod.example.com/',
      })
      delete process.env.NEXT_PUBLIC_WS_URL

      expect(getWebSocketOrigin()).toBe('wss://prod.example.com')

      process.env.NEXT_PUBLIC_WS_URL = ''
      expect(getWebSocketOrigin()).toBe('wss://prod.example.com')
    })

    it('开发环境未配置 NEXT_PUBLIC_WS_URL 时回退默认地址 ws://127.0.0.1:9000', () => {
      setNodeEnv('development')
      setWindowLocation({
        origin: 'http://localhost:13000',
        protocol: 'http:',
        host: 'localhost:13000',
        href: 'http://localhost:13000/',
      })
      delete process.env.NEXT_PUBLIC_WS_URL

      expect(getWebSocketOrigin()).toBe('ws://127.0.0.1:9000')
    })

    it('无浏览器 location.host 时即使处于 production 或 same-origin 也回退默认地址', () => {
      setNodeEnv('production')
      setWindowLocation(undefined)
      process.env.NEXT_PUBLIC_WS_URL = 'same-origin'

      expect(getWebSocketOrigin()).toBe('ws://127.0.0.1:9000')
    })
  })

  describe('next.config.js standalone 条件输出', () => {
    it('未设置 NEXT_OUTPUT_STANDALONE 时不启用 standalone', () => {
      delete process.env.NEXT_OUTPUT_STANDALONE
      jest.isolateModules(() => {
        // eslint-disable-next-line @typescript-eslint/no-require-imports
        const config = require('../../../next.config.js') as { output?: string }
        expect(config.output).toBeUndefined()
      })
    })

    it('NEXT_OUTPUT_STANDALONE=1 时启用 output: standalone', () => {
      process.env.NEXT_OUTPUT_STANDALONE = '1'
      jest.isolateModules(() => {
        // eslint-disable-next-line @typescript-eslint/no-require-imports
        const config = require('../../../next.config.js') as { output?: string }
        expect(config.output).toBe('standalone')
      })
    })
  })
})
