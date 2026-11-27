export type EffortLevel = 'low' | 'medium' | 'high' | 'xhigh' | 'max'

export interface ModsPaths {
  home: string
  geminiDir: string
  agyDir: string
  configDir: string
  modsDir: string
  logsDir: string
  stateDir: string
  repoRoot: string
}

export interface ModsConfig {
  roles: Record<
    string,
    {
      models?: string[]
      preferPatterns: string[]
      preferEffort: string
      fallback: string[]
    }
  >
  orchestrator: {
    executorHints: string[]
  }
  cacheAlarm: {
    bustTokens: number
  }
  catalog: {
    cacheHours: number
  }
  helper: {
    agentName: string
    timeoutMs: number
  }
  prices: Array<{
    pattern: string
    name: string
    input: number
    output: number
    cacheRead: number
  }>
}

export interface ModStore {
  get<T = unknown>(key: string): Promise<T | undefined>
  set(key: string, value: unknown): Promise<void>
  all(): Promise<Record<string, unknown>>
  patch(obj: Record<string, unknown>): Promise<Record<string, unknown>>
}

export interface ModelStep {
  stepIndex: number
  model: string
  inputTokens: number
  cacheReadTokens: number
  outputTokens: number
  thinkingTokens: number
  content: string
}

export interface CurrentEffortInfo {
  isOrchestrator: boolean
  modelId: string
  effort: EffortLevel | ''
  plannerModel: string
  plannerEffort: EffortLevel | ''
  executorModel: string
  executorEffort: EffortLevel | ''
}

export interface TranscriptSummary {
  userInputs: Array<{ stepIndex: number; text: string }>
  modelSteps: ModelStep[]
  lastUser: { stepIndex: number; text: string } | null
  lastAssistant: string
  lastModel: ModelStep | null
  previousModel: ModelStep | null
  currentEffort: CurrentEffortInfo
}

export interface ModsUsage {
  input_tokens?: number
  output_tokens?: number
  cache_read_tokens?: number
  cache_creation_input_tokens?: number
  thinking_tokens?: number
}

export interface SpendRow {
  mod: string
  model: string
  calls: number
  in: number
  out: number
  usd: number
}

export interface EffortSwitchRequest {
  mod?: string
  mode: 'standalone' | 'orchestrator'
  standaloneLevel?: EffortLevel
  planner?: EffortLevel
  executor?: EffortLevel
  prompt: string
  resumePrompt?: string
  why?: string
  interactive?: boolean
  currentLabel: string
  conversationId: string
  bypassHash: string
  autoPatch?: Record<string, unknown>
}

export interface ScreenStatus {
  rawLines: string[]
  modelLabel: string
  isOrchestrator: boolean
  plannerLabel?: string
  effortBadge?: string
}

export interface ModelsCatalog {
  fetchedAt: number
  families: Record<string, EffortLevel[]>
}

export interface CacheAlarmCheckResult {
  bust: boolean
  wrote: number
  read: number
}

export interface HookEvent {
  hookEventName: 'SessionStart' | 'PreInvocation' | 'PostInvocation' | 'PreToolUse' | 'PostToolUse' | 'Stop'
  conversationId?: string
  workspacePaths?: string[]
  transcriptPath?: string
  artifactDirectoryPath?: string
  modelName?: string
  lastUserInput?: string
  cwd?: string
  invocationNum?: number
  initialNumSteps?: number
  executionNum?: number
  terminationReason?: string
  continuationActive?: boolean
  [key: string]: unknown
}

export interface HookResult {
  injectSteps?: Array<Record<string, unknown>>
  terminationBehavior?: '' | 'terminate' | 'force_continue'
  decision?: string
  reason?: string
}

export interface ModsContext {
  paths: ModsPaths
  config(): Promise<ModsConfig>
  switches(): Promise<Record<string, unknown>>
  readSwitches(): Promise<Record<string, unknown>>
  writeSwitches(set: Record<string, unknown>): Promise<void>
  log(input: { file: string; line: string }): Promise<void>
  append(input: { path: string; text: string }): Promise<void>
  ledger(row: Record<string, unknown>): Promise<void>
  store(modName: string): ModStore
  chatState(modName: string, conversationId: string): ModStore
  spent(input: { mod: string; model: string; usage: ModsUsage }): Promise<void>
  spend(): Promise<{ today: SpendRow[]; week: SpendRow[] }>
  parseTranscript(filePath?: string, modelName?: string): Promise<TranscriptSummary>
  modelsCatalog(opts?: { refresh?: boolean; backgroundRefresh?: boolean }): Promise<ModelsCatalog>
  clampEffort(level: string, modelId?: string): Promise<EffortLevel | ''>
  cacheAlarm: {
    check(input: { watched: boolean; inputTokens?: number; cacheReadTokens?: number }): Promise<CacheAlarmCheckResult>
  }
  modelComplete(input: {
    mod: string
    role?: string
    fallback?: string
    candidates?: string[]
    prompt: string
    timeoutMs?: number
  }): Promise<{ ok: boolean; model: string; text: string; usage?: ModsUsage; error?: string }>
  pty: {
    isAvailable(): Promise<boolean>
    screenStatus(): Promise<ScreenStatus | null>
    consumeBypass(input: { mod: string; conversationId: string; hash: string }): Promise<{ matched: boolean; didSwitch: boolean }>
    requestEffortSwitch(req: EffortSwitchRequest): Promise<{ ok: boolean; reason?: string }>
  }
  userMarkdown(markdown: string, systemText?: string): Record<string, unknown>
}

export type HookHandler = (ctx: ModsContext, event: HookEvent) => Promise<HookResult | void> | HookResult | void

export interface ModRegistrar {
  name: string
  on(eventName: HookEvent['hookEventName'], handler: HookHandler): void
}

export type ModRegisterFn = (api: ModRegistrar) => void | Promise<void>
