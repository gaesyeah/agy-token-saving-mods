import fs from 'node:fs/promises'
import path from 'node:path'

const CHAT_TTL_MS = 14 * 86_400_000

async function readJsonObj(filePath) {
  try {
    const raw = await fs.readFile(filePath, 'utf8')
    const parsed = JSON.parse(raw)
    return parsed && typeof parsed === 'object' && !Array.isArray(parsed) ? parsed : {}
  } catch {
    return {}
  }
}

async function writeAtomicJson(filePath, obj) {
  await fs.mkdir(path.dirname(filePath), { recursive: true })
  const tmp = `${filePath}.${process.pid}.${Math.random().toString(36).slice(2)}.tmp`
  await fs.writeFile(tmp, `${JSON.stringify(obj, null, 2)}\n`, 'utf8')
  await fs.rename(tmp, filePath)
}

function makeStore(filePath) {
  return {
    async get(key) {
      const all = await readJsonObj(filePath)
      return all[key]
    },
    async set(key, value) {
      const all = await readJsonObj(filePath)
      if (value === undefined) delete all[key]
      else all[key] = value
      await writeAtomicJson(filePath, all)
    },
    async all() {
      return readJsonObj(filePath)
    },
    async patch(obj) {
      const all = await readJsonObj(filePath)
      const next = { ...all, ...obj }
      for (const [k, v] of Object.entries(next)) {
        if (v === undefined) delete next[k]
      }
      await writeAtomicJson(filePath, next)
      return next
    },
  }
}

function safeName(s) {
  return String(s || 'default').replace(/[^a-zA-Z0-9._-]/g, '_')
}

async function pruneOldChatFiles(chatsDir) {
  try {
    const entries = await fs.readdir(chatsDir, { withFileTypes: true })
    const cutoff = Date.now() - CHAT_TTL_MS
    for (const ent of entries) {
      if (!ent.isFile() || !ent.name.endsWith('.json')) continue
      const p = `${chatsDir}/${ent.name}`
      const st = await fs.stat(p).catch(() => null)
      if (st && st.mtimeMs < cutoff) {
        await fs.unlink(p).catch(() => undefined)
      }
    }
  } catch {
    // Ignore cleanup errors.
  }
}

export function createStore(paths, modName) {
  return makeStore(`${paths.stateDir}/${safeName(modName)}.json`)
}

export function createChatState(paths, modName, conversationId) {
  const chatsDir = `${paths.stateDir}/chats`
  if (Math.random() < 0.05) void pruneOldChatFiles(chatsDir)
  return makeStore(`${chatsDir}/${safeName(modName)}-${safeName(conversationId || 'session')}.json`)
}
