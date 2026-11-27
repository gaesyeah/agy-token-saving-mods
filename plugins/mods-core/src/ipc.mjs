import fs from 'node:fs/promises'
import net from 'node:net'

/** Sends one JSON request over a Unix Domain Socket and awaits one JSON line reply. */
export function sendIpc(sockPath, payload, timeoutMs = 45_000) {
  return new Promise((resolve, reject) => {
    if (!sockPath) return reject(new Error('No AGY_MODS_SOCK'))
    const socket = net.createConnection(sockPath)
    let settled = false
    let buf = ''
    const timer = setTimeout(() => {
      if (settled) return
      settled = true
      socket.destroy()
      reject(new Error(`IPC timeout after ${timeoutMs}ms`))
    }, timeoutMs)

    const finish = (fn, val) => {
      if (settled) return
      settled = true
      clearTimeout(timer)
      socket.end()
      fn(val)
    }

    socket.on('connect', () => {
      socket.write(`${JSON.stringify(payload)}\n`)
    })
    socket.on('data', chunk => {
      buf += chunk.toString('utf8')
      const nl = buf.indexOf('\n')
      if (nl < 0) return
      const line = buf.slice(0, nl).trim()
      try {
        finish(resolve, line ? JSON.parse(line) : {})
      } catch (err) {
        finish(reject, err)
      }
    })
    socket.on('error', err => finish(reject, err))
    socket.on('end', () => {
      if (!settled) finish(reject, new Error('IPC closed without reply'))
    })
  })
}

/** Starts a Unix Domain Socket JSON-lines server. */
export async function startIpcServer(sockPath, onMessage) {
  await fs.unlink(sockPath).catch(() => undefined)
  const server = net.createServer(socket => {
    let buf = ''
    socket.on('data', async chunk => {
      buf += chunk.toString('utf8')
      let nl
      while ((nl = buf.indexOf('\n')) >= 0) {
        const line = buf.slice(0, nl).trim()
        buf = buf.slice(nl + 1)
        if (!line) continue
        let reply
        try {
          const msg = JSON.parse(line)
          reply = await onMessage(msg)
        } catch (err) {
          reply = { ok: false, error: err instanceof Error ? err.message : String(err) }
        }
        try {
          socket.write(`${JSON.stringify(reply ?? { ok: true })}\n`)
        } catch {
          // Client already disconnected.
        }
      }
    })
  })

  await new Promise((resolve, reject) => {
    server.once('error', reject)
    server.listen(sockPath, () => {
      server.removeListener('error', reject)
      resolve()
    })
  })
  await fs.chmod(sockPath, 0o600).catch(() => undefined)

  return {
    async close() {
      await new Promise(resolve => server.close(() => resolve()))
      await fs.unlink(sockPath).catch(() => undefined)
    },
  }
}
