import fs from 'node:fs/promises'
import path from 'node:path'

const MAX_LOG_BYTES = 2_000_000
const KEEP_LOG_BYTES = 1_000_000

/** Appends text to a file, creating parent directories. */
export async function appendFile(filePath, text) {
  await fs.mkdir(path.dirname(filePath), { recursive: true })
  await fs.appendFile(filePath, text, 'utf8')
}

/**
 * Appends one timestamped line to logsDir/<file> (or absolute path).
 * Rotates past 2 MB down to the last 1 MB on whole-line boundaries. Never throws.
 */
export async function log(paths, { file, line }) {
  try {
    const target = file.startsWith('/') ? file : `${paths.logsDir}/${file}`
    const at = new Date().toISOString()
    const cleanLine = String(line).endsWith('\n') ? String(line) : `${line}\n`
    await appendFile(target, `${at} ${cleanLine}`)
    const st = await fs.stat(target)
    if (st.size > MAX_LOG_BYTES) {
      const fd = await fs.open(target, 'r')
      try {
        const start = Math.max(0, st.size - KEEP_LOG_BYTES)
        const buf = Buffer.alloc(st.size - start)
        await fd.read(buf, 0, buf.length, start)
        const text = buf.toString('utf8')
        const nl = text.indexOf('\n')
        const trimmed = nl >= 0 ? text.slice(nl + 1) : text
        const tmp = `${target}.${process.pid}.tmp`
        await fs.writeFile(tmp, trimmed, 'utf8')
        await fs.rename(tmp, target)
      } finally {
        await fd.close()
      }
    }
  } catch {
    // Never throw from logging.
  }
}

/** Appends one row to ~/.gemini/mods-logs/savings.jsonl. */
export async function ledger(paths, row) {
  try {
    await appendFile(`${paths.logsDir}/savings.jsonl`, `${JSON.stringify({ at: new Date().toISOString(), ...row })}\n`)
  } catch {
    // Best effort.
  }
}
