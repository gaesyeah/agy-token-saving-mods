import type { EffortLevel } from '../mods-core/host/types.ts'

export const LEVELS: readonly EffortLevel[] = ['low', 'medium', 'high', 'xhigh', 'max']

export const NAMES: Record<EffortLevel, string> = {
  low: 'Low',
  medium: 'Medium',
  high: 'High',
  xhigh: 'Extra high',
  max: 'Max',
}

export function norm(s: string): string {
  const t = String(s || '').toLowerCase().replace(/[^a-z]/g, '')
  if (t === 'extrahigh' || t === 'xhigh') return 'xhigh'
  return t
}

export function asLevel(v: unknown): EffortLevel | '' {
  if (typeof v !== 'string') return ''
  const t = norm(v)
  return (LEVELS as readonly string[]).includes(t) ? (t as EffortLevel) : ''
}

export function cleanWhy(raw: string): string {
  return String(raw || '')
    .replace(/\s*[—–]\s*/g, ', ')
    .replace(/\bship(s|ped|ping)?\b/gi, 'publish')
    .replace(/\s+/g, ' ')
    .trim()
    .replace(/^["'`\s]+|["'`\s.]+$/g, '')
    .slice(0, 90)
}

function stripEffortSuffix(modelId: string): string {
  return String(modelId || '').toLowerCase().trim().replace(/-(low|medium|high|xhigh|max)$/i, '')
}

/**
 * Clamps a requested effort level to the closest level supported by `modelId`
 * in the dynamic `agy models` catalog (`families`). When `families` is empty
 * or the model is unknown, returns the normalized level unchanged.
 */
export function clampLevelForModel(
  level: string,
  modelId = '',
  families: Record<string, readonly EffortLevel[]> = {},
): EffortLevel | '' {
  const lvl = asLevel(level)
  if (!lvl) return ''
  const entries = Object.entries(families || {})
  if (entries.length === 0) return lvl

  const raw = String(modelId || '').toLowerCase().trim()
  const base = stripEffortSuffix(raw)

  let supported: readonly EffortLevel[] | null = null
  if (base && Array.isArray(families[base]) && families[base].length > 0) {
    supported = families[base]
  } else if (raw) {
    const sorted = entries
      .filter(([, lvls]) => Array.isArray(lvls) && lvls.length > 0)
      .sort((a, b) => b[0].length - a[0].length)
    for (const [fam, lvls] of sorted) {
      if (raw.includes(fam) || (base && fam.includes(base)) || fam.includes(raw)) {
        supported = lvls
        break
      }
      const tokens = fam.split(/[-_\s]+/).filter(t => t.length >= 4 && !/^(gemini|claude|pro)$/i.test(t))
      if (tokens.some(t => raw.includes(t))) {
        supported = lvls
        break
      }
    }
  }

  if (!supported || supported.length === 0) return lvl
  if (supported.includes(lvl)) return lvl

  const targetIdx = LEVELS.indexOf(lvl)
  let best = supported[0]
  let bestDist = Infinity
  for (const cand of supported) {
    const idx = LEVELS.indexOf(cand)
    if (idx < 0) continue
    const dist = Math.abs(idx - targetIdx)
    if (dist < bestDist || (dist === bestDist && idx < LEVELS.indexOf(best))) {
      best = cand
      bestDist = dist
    }
  }
  return best
}

const BEN_FRAMEWORK = `Ask these four questions in this order and stop at the first yes:

1. Will the person go back and forth with the assistant on this, or is it a simple task? Then low.
   Examples: brainstorming options, quick rewrites (friendlier, shorter), sorting or tagging items, short summaries, rough first drafts or outlines, small tweaks to something already made, simple questions.
2. Would a hidden mistake cost money, a client, trust or a wrong decision? Then high.
   Examples: checking numbers across sources, open-ended analysis with no set path (why did churn go up), reviewing a contract for risk, fact-checking, going through long documents, verifying and testing work made at a lower level, building or fixing a skill.
3. Is the person handing off a long, hard and critical job and walking away, with no time to answer questions? All three must be true. Then xhigh.
   Examples: a full research report from a year of calls and tickets, reviewing a 50 page agreement before signing, an investor pitch deck as the best one shot. Answer max only when the prompt asks for the deepest possible work and says it is critical; otherwise xhigh.
4. Everything else is medium: everyday writing, repurposing content, meeting summaries with decisions and next steps, standard reports in a set format, quick research before a call. If you are not sure, medium.

A task being long does not make it high. Rule-following work stays low or medium.
A prompt that has the assistant change code, files, data or a database, or run a job of many steps, is never low.
In code work: diagnosing a bug, explaining how code behaves, or reviewing a diff is at least medium; an architecture decision, security work, or a data or database migration is high.
If the prompt only approves, answers a question, or says to go on with earlier work (yes, go, ok, do it, option 2), judge the work it starts: read the assistant's last reply to see what that work is.`

export function buildStandalonePrompt(text: string, lastReply: string, now: string): string {
  return `You pick the effort level an AI assistant should use for one prompt. Effort sets how much time, reading and checking the assistant spends, and how many decisions it makes alone. It is not how smart the assistant is.

${BEN_FRAMEWORK}

The person's own level for this chat: ${now || 'unknown'}

Assistant's last reply (first 1200 characters, for context):
<reply>
${lastReply || '(none, this is the first prompt)'}
</reply>

The new prompt:
<prompt>
${String(text || '').slice(0, 4000)}
</prompt>

Reply with JSON only: {"level": "low|medium|high|xhigh|max", "why": "the reason in under 12 plain words"}`
}

export function buildOrchestratorPrompt(
  text: string,
  lastReply: string,
  currentPlanner: string,
  currentExecutor: string,
): string {
  return `You pick two effort levels for an Orchestrator setup (Planner + Executor) on one prompt.
- "planner" sets how deeply the Planner model inspects, reasons, and designs the plan.
- "executor" sets how deeply the Executor model thinks while editing files, running commands, and implementing steps.

For "planner", ${BEN_FRAMEWORK}

For "executor":
- If planner is low, executor is low.
- If the task is mostly mechanical edits, boilerplate, running commands, or following an explicit checklist/plan, executor is low or medium (even when planner is high).
- If implementation requires tricky debugging, multi-file invariants, security-sensitive edits, or database/data migrations, executor is high (or xhigh only when critical and handed off).

Current levels for this chat: Planner=${currentPlanner || 'unknown'}, Executor=${currentExecutor || 'unknown'}

Assistant's last reply (first 1200 characters, for context):
<reply>
${lastReply || '(none, this is the first prompt)'}
</reply>

The new prompt:
<prompt>
${String(text || '').slice(0, 4000)}
</prompt>

Reply with JSON only: {"planner": "low|medium|high|xhigh|max", "executor": "low|medium|high|xhigh|max", "why": "the reason in under 12 plain words"}`
}

export function parseStandalonePick(raw: string): { level: EffortLevel; why: string } | null {
  const m = /\{[\s\S]*\}/.exec(String(raw || ''))
  if (!m) return null
  try {
    const j = JSON.parse(m[0]) as { level?: unknown; why?: unknown }
    const level = asLevel(j.level)
    if (!level) return null
    return { level, why: cleanWhy(typeof j.why === 'string' ? j.why : '') }
  } catch {
    return null
  }
}

export function parseOrchestratorPick(raw: string): { planner: EffortLevel; executor: EffortLevel; why: string } | null {
  const m = /\{[\s\S]*\}/.exec(String(raw || ''))
  if (!m) return null
  try {
    const j = JSON.parse(m[0]) as { planner?: unknown; executor?: unknown; why?: unknown }
    const planner = asLevel(j.planner)
    const executor = asLevel(j.executor)
    if (!planner || !executor) return null
    return {
      planner,
      executor,
      why: cleanWhy(typeof j.why === 'string' ? j.why : ''),
    }
  } catch {
    return null
  }
}
