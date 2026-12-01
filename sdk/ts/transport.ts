import readline from 'node:readline'

export type RpcCaller = <T = unknown>(method: string, params?: Record<string, unknown>) => Promise<T>
export type IncomingRpcHandler = (method: string, params: Record<string, unknown>) => Promise<unknown> | unknown

interface RpcPending {
  resolve: (value: unknown) => void
  reject: (err: Error) => void
}

/**
 * Bidirectional NDJSON JSON-RPC 2.0 transport over stdio between Go Core and TypeScript plugins.
 */
export class JsonRpcTransport {
  private nextId = 1
  private readonly pending = new Map<number | string, RpcPending>()
  private handler: IncomingRpcHandler | null = null
  private started = false
  private readonly input: NodeJS.ReadableStream
  private readonly output: NodeJS.WritableStream

  constructor(
    input: NodeJS.ReadableStream = process.stdin,
    output: NodeJS.WritableStream = process.stdout,
  ) {
    this.input = input
    this.output = output
  }

  static redirectConsoleToStderr(): void {
    console.log = (...args: unknown[]) => console.error(...args)
  }

  onRequest(handler: IncomingRpcHandler): void {
    this.handler = handler
  }

  sendEnvelope(obj: Record<string, unknown>): void {
    this.output.write(`${JSON.stringify(obj)}\n`)
  }

  readonly call: RpcCaller = <T = unknown>(method: string, params: Record<string, unknown> = {}): Promise<T> => {
    const id = this.nextId++
    return new Promise<T>((resolve, reject) => {
      this.pending.set(id, {
        resolve: v => resolve(v as T),
        reject,
      })
      this.sendEnvelope({ jsonrpc: '2.0', id, method, params })
    })
  }

  start(): void {
    if (this.started) return
    this.started = true
    JsonRpcTransport.redirectConsoleToStderr()

    const rl = readline.createInterface({ input: this.input, crlfDelay: Infinity })
    rl.on('line', line => {
      void this.handleLine(line)
    })
    rl.on('close', () => {
      process.exit(0)
    })
  }

  async handleLine(line: string): Promise<void> {
    const trimmed = line.trim()
    if (!trimmed) return

    let msg: {
      id?: number | string
      method?: string
      params?: Record<string, unknown>
      result?: unknown
      error?: { code?: number; message?: string }
    }
    try {
      msg = JSON.parse(trimmed)
    } catch {
      return
    }

    if (!msg.method && msg.id !== undefined) {
      const p = this.pending.get(msg.id)
      if (!p) return
      this.pending.delete(msg.id)
      if (msg.error) p.reject(new Error(msg.error.message || 'core rpc error'))
      else p.resolve(msg.result)
      return
    }

    if (msg.method && msg.id !== undefined) {
      try {
        if (!this.handler) throw new Error('No RPC request handler registered')
        const result = await this.handler(msg.method, msg.params || {})
        this.sendEnvelope({ jsonrpc: '2.0', id: msg.id, result: result ?? {} })
      } catch (err) {
        this.sendEnvelope({
          jsonrpc: '2.0',
          id: msg.id,
          error: { code: -32000, message: err instanceof Error ? err.message : String(err) },
        })
      }
    }
  }
}
