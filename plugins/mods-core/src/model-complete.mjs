import { spawn } from 'node:child_process'
import { log } from './log.mjs'
import { spent } from './spend.mjs'

const DEFAULT_CANDIDATES = {
  judge: ['gemini-3.8-flash-low', 'gemini-4-hydrogen-low'],
  light: ['gemini-3.8-flash-low', 'gemini-4-hydrogen-low'],
  standard: ['gemini-3.8-flash-medium', 'gemini-4-hydrogen-medium'],
}

const RETRYABLE_RE = /(?:^|\D)(?:429|502|503|504)(?:\D|$)|rate.?limit|quota|overload|temporarily unavailable|capacity|timeout|timed out|ECONNRESET|ETIMEDOUT|unavailable/i
const AGENT_MISSING_RE = /agent.*not found|unknown agent|no such agent/i

function runAgyPrint({ agyBin, args, env, timeoutMs }) {
  return new Promise((resolve, reject) => {
    const child = spawn(agyBin, args, { env, stdio: ['ignore', 'pipe', 'pipe'] })
    let stdout = ''
    let stderr = ''
    let settled = false
    const timer = setTimeout(() => {
      if (settled) return
      settled = true
      child.kill('SIGKILL')
      reject(new Error(`agy helper timed out after ${timeoutMs}ms`))
    }, timeoutMs)

    child.stdout.on('data', d => { stdout += d.toString('utf8') })
    child.stderr.on('data', d => { stderr += d.toString('utf8') })
    child.on('error', err => {
      if (settled) return
      settled = true
      clearTimeout(timer)
      reject(err)
    })
    child.on('close', code => {
      if (settled) return
      settled = true
      clearTimeout(timer)
      resolve({ code: code ?? 1, stdout, stderr })
    })
  })
}

async function deleteTempConversation(conversationId) {
  const addr = process.env.ANTIGRAVITY_LS_ADDRESS
  const csrf = process.env.ANTIGRAVITY_CSRF_TOKEN
  if (!addr || !csrf || !conversationId) return
  try {
    await fetch(`http://${addr}/product.v1.ConversationService/DeleteConversation`, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        'Connect-Protocol-Version': '1',
        'x-antigravity-csrf-token': csrf,
      },
      body: JSON.stringify({ conversationId }),
      signal: AbortSignal.timeout(2000),
    })
  } catch {
    // Best-effort cleanup only.
  }
}

function parseJsonOutput(stdout) {
  const trimmed = stdout.trim()
  if (!trimmed) return null
  try {
    return JSON.parse(trimmed)
  } catch {
    const idx = trimmed.lastIndexOf('{')
    if (idx < 0) return null
    try {
      return JSON.parse(trimmed.slice(idx))
    } catch {
      return null
    }
  }
}

/**
 * Runs a fast, cheap subscription model call via `agy -p` with `AGY_MODS_HELPER=1`
 * to avoid hook recursion, bounded failover across candidates, and spend tracking.
 */
export async function modelComplete(paths, {
  mod,
  role = 'judge',
  fallback = 'gemini-3.8-flash-low',
  candidates,
  prompt,
  timeoutMs = 20_000,
  agentName = 'mods-helper',
}) {
  const override = process.env.AGY_MODS_JUDGE_MODEL?.trim()
  const list = override
    ? [override, ...(candidates || DEFAULT_CANDIDATES[role] || [fallback])]
    : [...(candidates || DEFAULT_CANDIDATES[role] || [fallback])]
  if (!list.includes(fallback)) list.push(fallback)

  const agyBin = process.env.AGY_BIN || 'agy'
  const secs = Math.max(5, Math.ceil(timeoutMs / 1000))
  const env = { ...process.env, AGY_MODS_HELPER: '1' }

  let useAgent = Boolean(agentName)
  let lastError = ''

  for (const model of list.slice(0, 4)) {
    const buildArgs = withAgent => [
      ...(withAgent && agentName ? ['--agent', agentName] : []),
      '--model', model,
      '--disable-slash-commands',
      '--output-format', 'json',
      '--print-timeout', `${secs}s`,
      '-p', prompt,
    ]

    try {
      let res = await runAgyPrint({ agyBin, args: buildArgs(useAgent), env, timeoutMs: timeoutMs + 3000 })
      if (res.code !== 0 && useAgent && AGENT_MISSING_RE.test(res.stderr + res.stdout)) {
        useAgent = false
        res = await runAgyPrint({ agyBin, args: buildArgs(false), env, timeoutMs: timeoutMs + 3000 })
      }

      const parsed = parseJsonOutput(res.stdout)
      if (res.code === 0 && parsed && parsed.status === 'SUCCESS') {
        const usage = parsed.usage || {}
        await spent(paths, { mod, model, usage })
        if (parsed.conversation_id) {
          void deleteTempConversation(parsed.conversation_id)
        }
        return {
          ok: true,
          model,
          text: String(parsed.response ?? ''),
          usage,
        }
      }

      lastError = parsed?.error || res.stderr.trim() || `exit ${res.code}`
      if (!RETRYABLE_RE.test(lastError)) {
        await log(paths, { file: `${mod}.log`, line: `modelComplete(${model}) non-retryable: ${lastError}` })
        break
      }
      await log(paths, { file: `${mod}.log`, line: `modelComplete(${model}) retryable: ${lastError}` })
    } catch (err) {
      lastError = err instanceof Error ? err.message : String(err)
      await log(paths, { file: `${mod}.log`, line: `modelComplete(${model}) error: ${lastError}` })
      if (!RETRYABLE_RE.test(lastError)) break
    }
  }

  return { ok: false, model: list[0] ?? fallback, text: '', error: lastError || 'helper failed' }
}
