import { req } from './api';

export const providerKinds = {
  ollama: {
    label: 'Ollama',
    defaultName: 'Local Ollama',
    defaultBaseUrl: 'http://host.docker.internal:11434',
    defaultModel: 'qwen3.5:4b',
    needsKey: false,
    hint: 'Local or LAN Ollama instance (e.g. http://192.168.1.50:11434). Supports pulling models directly.',
  },
  openai: {
    label: 'OpenAI',
    defaultName: 'OpenAI',
    defaultBaseUrl: 'https://api.openai.com/v1',
    defaultModel: 'gpt-4o-mini',
    needsKey: true,
    hint: 'Official OpenAI API.',
  },
  claude: {
    label: 'Claude',
    defaultName: 'Anthropic Claude',
    defaultBaseUrl: 'https://api.anthropic.com',
    defaultModel: 'claude-sonnet-4-6',
    needsKey: true,
    hint: 'Anthropic Messages API.',
  },
  gemini: {
    label: 'Gemini',
    defaultName: 'Google Gemini',
    defaultBaseUrl: 'https://generativelanguage.googleapis.com',
    defaultModel: 'gemini-2.5-flash',
    needsKey: true,
    hint: 'Google AI Studio / Gemini API.',
  },
  openrouter: {
    label: 'OpenRouter',
    defaultName: 'OpenRouter',
    defaultBaseUrl: 'https://openrouter.ai/api/v1',
    defaultModel: 'openai/gpt-4o-mini',
    needsKey: true,
    hint: 'Unified hub for OpenAI, Claude, Gemini, Llama, DeepSeek, Qwen, and more.',
  },
  openai_compat: {
    label: 'OpenAI-Compatible',
    defaultName: 'Custom Endpoint',
    defaultBaseUrl: '',
    defaultModel: '',
    needsKey: false,
    hint: 'LM Studio, vLLM, LocalAI, OpenWebUI, Groq, Mistral, Together, or any OpenAI-compatible server.',
  },
} as const;

export type ProviderKind = keyof typeof providerKinds;
export const providerKindIDs = Object.keys(providerKinds) as ProviderKind[];

// Legacy alias map kept for older conversations and tests
export const providers: Record<string, { label: string; model: string }> = {
  ollama: { label: 'Ollama', model: 'qwen3.5:4b' },
  gemini: { label: 'Gemini', model: 'gemini-2.5-flash' },
  claude: { label: 'Claude', model: 'claude-sonnet-4-6' },
  openai: { label: 'OpenAI', model: 'gpt-4o-mini' },
  openrouter: { label: 'OpenRouter', model: 'openai/gpt-4o-mini' },
  openai_compat: { label: 'OpenAI-Compatible', model: '' },
};
export type Provider = ProviderKind;
export const providerIDs = providerKindIDs;

export interface AIProvider {
  id: string;
  name: string;
  kind: ProviderKind;
  base_url: string;
  default_model: string;
  enabled: boolean;
  has_api_key: boolean;
  is_local: boolean;
  created_at?: string;
  updated_at?: string;
}

export interface AIProviderInput {
  name: string;
  kind: ProviderKind;
  base_url: string;
  default_model: string;
  enabled?: boolean;
  api_key?: string;
  clear_api_key?: boolean;
}

export interface AIModelInfo {
  id: string;
  name: string;
  family?: string;
  parameter_size?: string;
  size?: number;
}

export interface AITestResult {
  ok: boolean;
  message: string;
  latency_ms: number;
  models?: AIModelInfo[];
  model_count: number;
  model_installed?: boolean;
}

export interface AIPullState {
  active: boolean;
  provider_id?: string;
  model?: string;
  status?: string;
  completed?: number;
  total?: number;
  percent?: number;
  done?: boolean;
  error?: string;
  updated_at?: string;
}

export type Model = { provider_id?: string; provider: string; model: string };
export type Settings = Model & {
  base_url: string;
  configured?: Partial<Record<string, boolean>>;
  require_approval_for_metadata: boolean;
};
export type Args = Record<string, string | boolean | string[]>;
export type Consent = {
  id: string;
  message_id: string;
  module_id: string;
  tool_name: string;
  privacy_badge: string;
  privacy_mode: string;
  summary_text: string;
  preview_payload: unknown;
  arguments: Args;
  editable_fields: string[];
  payload_sha256: string;
  status: 'pending' | 'approved' | 'denied' | 'expired';
  expires_at: string;
  redaction_map_ref?: string;
  rehydration_endpoint?: string;
};
export type Conversation = Model & {
  id: string;
  title: string;
  pending: number;
  messages?: {
    id: string;
    role: 'user' | 'assistant' | 'tool';
    content: string;
    created_at: string;
    tool_calls?: { id: string; name: string }[];
  }[];
  consents?: Consent[];
};

const aiRoot = '/api/ai/providers';
const root = '/api/assistant/';
const chats = root + 'conversations';

function post<T>(url: string, body?: unknown) {
  return req<T>(url, { method: 'POST', body: JSON.stringify(body) });
}

export const aiProviders = {
  list: () => req<{ providers: AIProvider[] }>(aiRoot).then((r) => r.providers ?? []),
  create: (input: AIProviderInput) => post<AIProvider>(aiRoot, input),
  update: (id: string, input: AIProviderInput) =>
    req<AIProvider>(aiRoot + '/' + encodeURIComponent(id), {
      method: 'PUT',
      body: JSON.stringify(input),
    }),
  remove: (id: string) =>
    req<{ deleted: boolean }>(aiRoot + '/' + encodeURIComponent(id), { method: 'DELETE' }),
  models: (id: string) =>
    req<{ models: AIModelInfo[] }>(aiRoot + '/' + encodeURIComponent(id) + '/models').then((r) => r.models ?? []),
  test: (id: string, model?: string) =>
    post<AITestResult>(aiRoot + '/' + encodeURIComponent(id) + '/test', model ? { model } : {}),
  pullStatus: (id: string) => req<AIPullState>(aiRoot + '/' + encodeURIComponent(id) + '/pull'),
  startPull: (id: string, model: string) =>
    post<AIPullState>(aiRoot + '/' + encodeURIComponent(id) + '/pull', { model }),
  cancelPull: (id: string) =>
    req<AIPullState>(aiRoot + '/' + encodeURIComponent(id) + '/pull', { method: 'DELETE' }),
};

export const assistant = {
  settings: () => req<Settings>(root + 'settings'),
  save: (settings: Partial<Settings>, api_keys?: Partial<Record<string, string | null>>) =>
    req<Settings>(root + 'settings', {
      method: 'PUT',
      body: JSON.stringify({ ...settings, configured: undefined, ...(api_keys ? { api_keys } : {}) }),
    }),
  list: () => req<{ conversations: Conversation[] }>(chats),
  get: (id: string) => req<Conversation>(chats + '/' + encodeURIComponent(id)),
  create: ({ provider_id, provider, model }: Model) =>
    post<Conversation>(chats, { provider_id: provider_id ?? '', provider, model }),
  remove: (id: string) => req(chats + '/' + encodeURIComponent(id), { method: 'DELETE' }),
  send: (id: string, content: string) =>
    post<Conversation>(chats + '/' + encodeURIComponent(id) + '/messages', { content }),
  resolve: (c: Consent, approve: boolean, edits?: Args) =>
    post<Conversation>(
      root + 'consents/' + encodeURIComponent(c.id) + (approve ? '/approve' : '/deny'),
      approve ? { payload_sha256: c.payload_sha256, edited_args: edits ?? null } : undefined,
    ),
};

export function providerDisplayName(
  target: { provider_id?: string; provider?: string },
  list?: AIProvider[],
): string {
  if (target.provider_id && list) {
    const found = list.find((p) => p.id === target.provider_id);
    if (found) return found.name;
  }
  if (target.provider && providers[target.provider]) {
    return providers[target.provider].label;
  }
  return target.provider || 'AI';
}

export async function localNames(c: Consent) {
  if (!c.rehydration_endpoint || !c.redaction_map_ref || c.status !== 'approved')
    throw Error('Keine Referenzen verfügbar.');
  const url = new URL(c.rehydration_endpoint, location.origin);
  const prefix = '/m/' + c.module_id + '/';
  if (url.pathname === '/pseudonyms/resolve') url.pathname = prefix + 'pseudonyms/resolve';
  if (url.origin !== location.origin || !url.pathname.startsWith(prefix) || /%|\\/.test(url.pathname))
    throw Error('Ungültiger lokaler Pfad.');
  url.searchParams.set('redaction_map_ref', c.redaction_map_ref);
  const data = await req<Record<string, unknown>>(url.pathname + url.search, { redirect: 'error' });
  return Object.fromEntries(
    Object.entries(data.mapping ?? data.map ?? data).filter(
      ([key, value]) => /^[A-Z][A-Z_]*_[A-Z0-9]+$/.test(key) && typeof value === 'string',
    ),
  ) as Record<string, string>;
}
