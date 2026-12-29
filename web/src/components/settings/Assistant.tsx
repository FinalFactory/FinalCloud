import { useCallback, useEffect, useRef, useState } from 'react';
import {
  CheckCircle2,
  Cloud,
  Cpu,
  Download,
  Pencil,
  PlugZap,
  Plus,
  RefreshCw,
  Server,
  Sparkles,
  Trash2,
  XCircle,
} from 'lucide-react';
import {
  aiProviders,
  assistant,
  providerKindIDs,
  providerKinds,
  type AIModelInfo,
  type AIProvider,
  type AIPullState,
  type AITestResult,
  type ProviderKind,
  type Settings,
} from '../../assistant';
import { errorText, Notice } from '../shared';

interface DraftProvider {
  id?: string;
  kind: ProviderKind;
  name: string;
  base_url: string;
  default_model: string;
  api_key: string;
  clear_api_key: boolean;
  has_api_key: boolean;
  enabled: boolean;
}

function emptyDraft(kind: ProviderKind): DraftProvider {
  const meta = providerKinds[kind];
  return {
    kind,
    name: meta.defaultName,
    base_url: meta.defaultBaseUrl,
    default_model: meta.defaultModel,
    api_key: '',
    clear_api_key: false,
    has_api_key: false,
    enabled: true,
  };
}

function fmtBytes(b?: number): string {
  if (!b || b <= 0) return '';
  if (b >= 1e9) return (b / 1e9).toFixed(2) + ' GB';
  if (b >= 1e6) return (b / 1e6).toFixed(0) + ' MB';
  return (b / 1e3).toFixed(0) + ' KB';
}

export function AssistantSettings() {
  const [list, setList] = useState<AIProvider[]>();
  const [cfg, setCfg] = useState<Settings>();
  const [loadErr, setLoadErr] = useState('');

  // Provider editor state
  const [draft, setDraft] = useState<DraftProvider | null>(null);
  const [provBusy, setProvBusy] = useState(false);
  const [provErr, setProvErr] = useState('');

  // Per-provider test / models / pull state
  const [testing, setTesting] = useState<Record<string, boolean>>({});
  const [testRes, setTestRes] = useState<Record<string, AITestResult>>({});
  const [modelsOpen, setModelsOpen] = useState<Record<string, boolean>>({});
  const [modelsLoading, setModelsLoading] = useState<Record<string, boolean>>({});
  const [modelsByProv, setModelsByProv] = useState<Record<string, AIModelInfo[]>>({});
  const [modelsErr, setModelsErr] = useState<Record<string, string>>({});
  const [pullInput, setPullInput] = useState<Record<string, string>>({});
  const [pullState, setPullState] = useState<Record<string, AIPullState>>({});
  const pollTimers = useRef<Record<string, ReturnType<typeof setTimeout>>>({});

  // Global AI chat settings state
  const [chatBusy, setChatBusy] = useState(false);
  const [chatErr, setChatErr] = useState('');
  const [chatSaved, setChatSaved] = useState(false);
  const [chatModels, setChatModels] = useState<AIModelInfo[]>([]);
  const [chatModelsLoading, setChatModelsLoading] = useState(false);

  const reload = useCallback(async () => {
    setLoadErr('');
    try {
      const [provs, settings] = await Promise.all([aiProviders.list(), assistant.settings()]);
      setList(provs);
      setCfg(settings);
    } catch (e) {
      setLoadErr(errorText(e));
    }
  }, []);

  useEffect(() => {
    void reload();
    return () => {
      Object.values(pollTimers.current).forEach(clearTimeout);
    };
  }, [reload]);

  const pollPull = useCallback(async (id: string) => {
    try {
      const st = await aiProviders.pullStatus(id);
      setPullState((prev) => ({ ...prev, [id]: st }));
      if (st.active) {
        clearTimeout(pollTimers.current[id]);
        pollTimers.current[id] = setTimeout(() => void pollPull(id), 1000);
      } else if (st.done) {
        // Refresh models automatically after download completes
        try {
          const mods = await aiProviders.models(id);
          setModelsByProv((prev) => ({ ...prev, [id]: mods }));
        } catch {
          // ignore refresh errors
        }
      }
    } catch {
      // ignore transient poll failures
    }
  }, []);

  async function saveProvider(e: React.FormEvent) {
    e.preventDefault();
    if (!draft) return;
    setProvErr('');
    setProvBusy(true);
    try {
      const payload = {
        name: draft.name.trim(),
        kind: draft.kind,
        base_url: draft.base_url.trim(),
        default_model: draft.default_model.trim(),
        enabled: draft.enabled,
        ...(draft.api_key.trim() ? { api_key: draft.api_key.trim() } : {}),
        ...(draft.clear_api_key ? { clear_api_key: true } : {}),
      };
      const saved = draft.id ? await aiProviders.update(draft.id, payload) : await aiProviders.create(payload);
      setDraft(null);
      await reload();
      // If Global AI Chat has no provider selected yet, prefill this one in UI
      setCfg((prev) =>
        prev && !prev.provider_id
          ? { ...prev, provider_id: saved.id, provider: saved.kind, model: saved.default_model || prev.model }
          : prev,
      );
      window.dispatchEvent(new Event('finalcloud:assistant-settings'));
    } catch (err) {
      setProvErr(errorText(err));
    } finally {
      setProvBusy(false);
    }
  }

  async function deleteProvider(p: AIProvider) {
    if (!confirm(`Delete provider "${p.name}"? Modules currently using it will need another provider selected.`))
      return;
    setProvErr('');
    try {
      await aiProviders.remove(p.id);
      await reload();
      window.dispatchEvent(new Event('finalcloud:assistant-settings'));
    } catch (err) {
      setProvErr(errorText(err));
    }
  }

  async function runTest(p: AIProvider) {
    setTesting((prev) => ({ ...prev, [p.id]: true }));
    try {
      const res = await aiProviders.test(p.id, p.default_model);
      setTestRes((prev) => ({ ...prev, [p.id]: res }));
      if (res.models) {
        setModelsByProv((prev) => ({ ...prev, [p.id]: res.models! }));
      }
    } catch (err) {
      setTestRes((prev) => ({
        ...prev,
        [p.id]: { ok: false, message: errorText(err), latency_ms: 0, model_count: 0 },
      }));
    } finally {
      setTesting((prev) => ({ ...prev, [p.id]: false }));
    }
  }

  async function loadModels(p: AIProvider) {
    setModelsOpen((prev) => ({ ...prev, [p.id]: true }));
    setModelsLoading((prev) => ({ ...prev, [p.id]: true }));
    setModelsErr((prev) => ({ ...prev, [p.id]: '' }));
    try {
      const mods = await aiProviders.models(p.id);
      setModelsByProv((prev) => ({ ...prev, [p.id]: mods }));
    } catch (err) {
      setModelsErr((prev) => ({ ...prev, [p.id]: errorText(err) }));
    } finally {
      setModelsLoading((prev) => ({ ...prev, [p.id]: false }));
    }
  }

  async function startPull(p: AIProvider) {
    const model = (pullInput[p.id] ?? p.default_model).trim();
    if (!model) return;
    try {
      const st = await aiProviders.startPull(p.id, model);
      setPullState((prev) => ({ ...prev, [p.id]: st }));
      if (st.active) {
        clearTimeout(pollTimers.current[p.id]);
        pollTimers.current[p.id] = setTimeout(() => void pollPull(p.id), 1000);
      }
    } catch (err) {
      setPullState((prev) => ({
        ...prev,
        [p.id]: { active: false, model, error: errorText(err) },
      }));
    }
  }

  async function fetchChatModels(providerId: string) {
    if (!providerId) return;
    setChatModelsLoading(true);
    setChatErr('');
    try {
      setChatModels(await aiProviders.models(providerId));
    } catch (err) {
      setChatErr(errorText(err));
    } finally {
      setChatModelsLoading(false);
    }
  }

  if (!list || !cfg) {
    return loadErr ? <Notice tone="danger">{loadErr}</Notice> : <small>Loading…</small>;
  }

  const enabledProviders = list.filter((p) => p.enabled);
  const selectedChatProv = enabledProviders.find((p) => p.id === cfg.provider_id);

  return (
    <div className="aiSettingsStack">
      {/* ==================== 1. AI PROVIDERS ==================== */}
      <section className="card aiSettings">
        <div className="cardHead">
          <span className="ico">
            <Server />
          </span>
          <div className="grow">
            <h2>AI Providers</h2>
            <small>
              Add local Ollama servers, OpenRouter, OpenAI, Claude, Gemini, or any OpenAI-compatible hub. All modules
              (Mail Sorter, Support Desk, Finance, and Global AI Chat) reuse these providers without separate keys or
              URLs.
            </small>
          </div>
          {!draft && (
            <button
              type="button"
              className="act-primary"
              onClick={() => {
                setProvErr('');
                setDraft(emptyDraft('ollama'));
              }}
            >
              <Plus /> Add provider
            </button>
          )}
        </div>

        {provErr && <Notice tone="danger">{provErr}</Notice>}

        {draft && (
          <form className="aiProvForm" onSubmit={saveProvider}>
            <div className="row between wrap">
              <h3>{draft.id ? `Edit ${draft.name}` : 'Add AI provider'}</h3>
              {!draft.id && (
                <div className="row wrap aiPresets">
                  {providerKindIDs.map((kind) => (
                    <button
                      key={kind}
                      type="button"
                      className={draft.kind === kind ? 'act-primary sm' : 'act-secondary sm'}
                      onClick={() => setDraft(emptyDraft(kind))}
                    >
                      {providerKinds[kind].label}
                    </button>
                  ))}
                </div>
              )}
            </div>
            <small>{providerKinds[draft.kind].hint}</small>

            <fieldset disabled={provBusy}>
              <div className="aiGrid2">
                <label>
                  Display name
                  <input
                    required
                    maxLength={80}
                    placeholder={providerKinds[draft.kind].defaultName}
                    value={draft.name}
                    onChange={(e) => setDraft({ ...draft, name: e.target.value })}
                  />
                </label>
                <label>
                  Default model (optional)
                  <input
                    placeholder={providerKinds[draft.kind].defaultModel || 'model-id'}
                    value={draft.default_model}
                    onChange={(e) => setDraft({ ...draft, default_model: e.target.value })}
                  />
                </label>
              </div>

              <label>
                Endpoint / Base URL
                <input
                  type="url"
                  required
                  placeholder={providerKinds[draft.kind].defaultBaseUrl || 'https://api.example.com/v1'}
                  value={draft.base_url}
                  onChange={(e) => setDraft({ ...draft, base_url: e.target.value })}
                />
              </label>

              <label>
                API key{' '}
                {draft.has_api_key && (
                  <small>{draft.clear_api_key ? 'Will be removed' : 'Encrypted in vault · leave blank to keep'}</small>
                )}
                <input
                  type="password"
                  autoComplete="new-password"
                  required={!draft.id && providerKinds[draft.kind].needsKey}
                  disabled={draft.clear_api_key}
                  placeholder={
                    draft.has_api_key
                      ? '•••••••• stored in vault'
                      : providerKinds[draft.kind].needsKey
                        ? 'Enter API key'
                        : 'Optional (leave blank for local servers)'
                  }
                  value={draft.api_key}
                  onChange={(e) => setDraft({ ...draft, api_key: e.target.value })}
                />
              </label>

              <div className="row wrap">
                <label className="row">
                  <input
                    type="checkbox"
                    checked={draft.enabled}
                    onChange={(e) => setDraft({ ...draft, enabled: e.target.checked })}
                  />
                  Enabled for modules and chat
                </label>
                {draft.id && draft.has_api_key && (
                  <label className="row">
                    <input
                      type="checkbox"
                      checked={draft.clear_api_key}
                      onChange={(e) =>
                        setDraft({ ...draft, clear_api_key: e.target.checked, api_key: e.target.checked ? '' : draft.api_key })
                      }
                    />
                    Clear stored API key
                  </label>
                )}
              </div>

              <div className="row">
                <button className="act-primary" type="submit">
                  {provBusy ? 'Saving…' : draft.id ? 'Save provider' : 'Add provider'}
                </button>
                <button
                  type="button"
                  className="act-secondary"
                  onClick={() => {
                    setDraft(null);
                    setProvErr('');
                  }}
                >
                  Cancel
                </button>
              </div>
            </fieldset>
          </form>
        )}

        {list.length === 0 && !draft ? (
          <div className="aiEmptyBox">
            <p>No AI providers configured yet. Add one to get started:</p>
            <div className="row wrap">
              {providerKindIDs.map((kind) => (
                <button
                  key={kind}
                  type="button"
                  className="act-secondary"
                  onClick={() => {
                    setProvErr('');
                    setDraft(emptyDraft(kind));
                  }}
                >
                  <Plus /> {providerKinds[kind].label}
                </button>
              ))}
            </div>
          </div>
        ) : (
          <div className="aiProvList">
            {list.map((p) => {
              const res = testRes[p.id];
              const mods = modelsByProv[p.id];
              const pull = pullState[p.id];
              const open = !!modelsOpen[p.id];
              return (
                <div key={p.id} className={'aiProvItem' + (p.enabled ? '' : ' disabled')}>
                  <div className="aiProvTop">
                    <div className="aiProvMeta">
                      <div className="row wrap">
                        <strong>{p.name}</strong>
                        <span className="aiBadge">{providerKinds[p.kind]?.label ?? p.kind}</span>
                        <span className={'aiBadge ' + (p.is_local ? 'local' : 'cloud')}>
                          {p.is_local ? <Cpu /> : <Cloud />}
                          {p.is_local ? 'Local' : 'Cloud'}
                        </span>
                        {!p.enabled && <span className="aiBadge warn">Disabled</span>}
                      </div>
                      <small className="aiProvSub">
                        <code>{p.base_url}</code>
                        {p.default_model && (
                          <>
                            {' · '}Default: <code>{p.default_model}</code>
                          </>
                        )}
                        {' · '}
                        {p.has_api_key ? 'API key stored' : 'No API key'}
                      </small>
                    </div>
                    <div className="row wrap aiProvActions">
                      <button
                        type="button"
                        className="act-secondary sm"
                        disabled={!!testing[p.id]}
                        onClick={() => void runTest(p)}
                      >
                        <PlugZap /> {testing[p.id] ? 'Testing…' : 'Test'}
                      </button>
                      <button
                        type="button"
                        className="act-secondary sm"
                        disabled={!!modelsLoading[p.id]}
                        onClick={() =>
                          open
                            ? setModelsOpen((prev) => ({ ...prev, [p.id]: false }))
                            : void loadModels(p)
                        }
                      >
                        <RefreshCw /> {modelsLoading[p.id] ? 'Loading…' : open ? 'Hide models' : 'Models'}
                      </button>
                      <button
                        type="button"
                        className="act-secondary sm"
                        onClick={() => {
                          setProvErr('');
                          setDraft({
                            id: p.id,
                            kind: p.kind,
                            name: p.name,
                            base_url: p.base_url,
                            default_model: p.default_model,
                            api_key: '',
                            clear_api_key: false,
                            has_api_key: p.has_api_key,
                            enabled: p.enabled,
                          });
                        }}
                      >
                        <Pencil /> Edit
                      </button>
                      <button
                        type="button"
                        className="act-secondary sm danger"
                        title="Delete provider"
                        onClick={() => void deleteProvider(p)}
                      >
                        <Trash2 />
                      </button>
                    </div>
                  </div>

                  {res && (
                    <div className={'aiTestLine ' + (res.ok ? 'ok' : 'err')}>
                      {res.ok ? <CheckCircle2 /> : <XCircle />}
                      <span>
                        {res.message}
                        {res.latency_ms > 0 ? ` (${res.latency_ms} ms)` : ''}
                      </span>
                    </div>
                  )}

                  {open && (
                    <div className="aiModelsDrawer">
                      {modelsErr[p.id] && <Notice tone="danger">{modelsErr[p.id]}</Notice>}
                      {mods && mods.length > 0 && (
                        <div className="aiModelChips">
                          {mods.slice(0, 60).map((m) => (
                            <button
                              key={m.id}
                              type="button"
                              className={'aiModelChip' + (p.default_model === m.id ? ' active' : '')}
                              title="Click to set as default model for this provider"
                              onClick={async () => {
                                try {
                                  await aiProviders.update(p.id, {
                                    name: p.name,
                                    kind: p.kind,
                                    base_url: p.base_url,
                                    default_model: m.id,
                                    enabled: p.enabled,
                                  });
                                  await reload();
                                } catch (err) {
                                  setProvErr(errorText(err));
                                }
                              }}
                            >
                              <span>{m.id}</span>
                              {(m.parameter_size || m.size) && (
                                <small>
                                  {[m.parameter_size, fmtBytes(m.size)].filter(Boolean).join(' · ')}
                                </small>
                              )}
                            </button>
                          ))}
                          {mods.length > 60 && (
                            <small className="muted">+{mods.length - 60} more models available</small>
                          )}
                        </div>
                      )}
                      {mods && mods.length === 0 && !modelsErr[p.id] && (
                        <small>No models installed on this server yet.</small>
                      )}

                      {p.kind === 'ollama' && (
                        <div className="aiPullRow">
                          <input
                            placeholder="Pull Ollama model (e.g. qwen3.5:4b, llama3.2:3b)"
                            value={pullInput[p.id] ?? p.default_model}
                            onChange={(e) => setPullInput((prev) => ({ ...prev, [p.id]: e.target.value }))}
                          />
                          <button
                            type="button"
                            className="act-secondary sm"
                            disabled={!!pull?.active}
                            onClick={() => void startPull(p)}
                          >
                            <Download /> Pull model
                          </button>
                          {pull?.active && (
                            <button
                              type="button"
                              className="act-secondary sm"
                              onClick={async () => {
                                const st = await aiProviders.cancelPull(p.id);
                                setPullState((prev) => ({ ...prev, [p.id]: st }));
                              }}
                            >
                              Cancel
                            </button>
                          )}
                        </div>
                      )}

                      {pull && (pull.active || pull.done || pull.error || pull.status) && (
                        <div className="aiPullStatus">
                          <small className={pull.error ? 'err' : pull.done ? 'ok' : ''}>
                            {pull.active
                              ? `Pulling ${pull.model}: ${pull.status || 'starting…'}${pull.total ? ` (${fmtBytes(pull.completed)} / ${fmtBytes(pull.total)} · ${pull.percent ?? 0}%)` : ''}`
                              : pull.error
                                ? pull.error
                                : pull.status}
                          </small>
                          {pull.active && (
                            <progress max={100} value={pull.total ? pull.percent ?? 0 : undefined} />
                          )}
                        </div>
                      )}
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </section>

      {/* ==================== 2. GLOBAL AI CHAT ==================== */}
      <form
        className="card aiSettings"
        onChange={() => setChatSaved(false)}
        onSubmit={async (e) => {
          e.preventDefault();
          setChatErr('');
          setChatBusy(true);
          try {
            const saved = await assistant.save({
              provider_id: cfg.provider_id ?? '',
              provider: selectedChatProv?.kind ?? cfg.provider,
              model: cfg.model.trim(),
              require_approval_for_metadata: cfg.require_approval_for_metadata,
            });
            setCfg(saved);
            setChatSaved(true);
            window.dispatchEvent(new Event('finalcloud:assistant-settings'));
          } catch (err) {
            setChatErr(errorText(err));
          } finally {
            setChatBusy(false);
          }
        }}
      >
        <div className="cardHead">
          <span className="ico">
            <Sparkles />
          </span>
          <div>
            <h2>Global AI Chat</h2>
            <small>
              Choose which configured provider and model new conversations in the Global AI Chat drawer use by default.
            </small>
          </div>
        </div>
        <fieldset disabled={chatBusy}>
          {enabledProviders.length === 0 ? (
            <Notice tone="info">Add at least one enabled AI provider above to configure Global AI Chat.</Notice>
          ) : (
            <>
              <div className="aiGrid2">
                <label>
                  Provider
                  <select
                    required
                    value={cfg.provider_id ?? ''}
                    onChange={(e) => {
                      const pid = e.target.value;
                      const picked = enabledProviders.find((p) => p.id === pid);
                      setChatModels([]);
                      setCfg({
                        ...cfg,
                        provider_id: pid,
                        provider: picked?.kind ?? cfg.provider,
                        model: picked?.default_model || cfg.model,
                      });
                    }}
                  >
                    <option value="">Select a provider…</option>
                    {enabledProviders.map((p) => (
                      <option key={p.id} value={p.id}>
                        {p.name} ({providerKinds[p.kind]?.label ?? p.kind} · {p.is_local ? 'Local' : 'Cloud'})
                      </option>
                    ))}
                  </select>
                </label>

                <label>
                  Model
                  <div className="row">
                    <input
                      className="grow"
                      required
                      list="global-chat-models"
                      placeholder={selectedChatProv?.default_model || 'Model ID'}
                      value={cfg.model}
                      onChange={(e) => setCfg({ ...cfg, model: e.target.value })}
                    />
                    <button
                      type="button"
                      className="act-secondary"
                      disabled={!cfg.provider_id || chatModelsLoading}
                      onClick={() => void fetchChatModels(cfg.provider_id ?? '')}
                    >
                      <RefreshCw /> {chatModelsLoading ? '…' : 'Models'}
                    </button>
                  </div>
                </label>
              </div>
              <datalist id="global-chat-models">
                {chatModels.map((m) => (
                  <option key={m.id} value={m.id} />
                ))}
              </datalist>
            </>
          )}

          <label className="row">
            <input
              type="checkbox"
              checked={cfg.require_approval_for_metadata}
              onChange={(e) => setCfg({ ...cfg, require_approval_for_metadata: e.target.checked })}
            />
            Require approval for metadata such as mail subjects and calendar titles
          </label>

          {chatErr && <Notice tone="danger">{chatErr}</Notice>}
          <div className="row">
            <button className="act-primary" disabled={enabledProviders.length === 0 || !cfg.provider_id}>
              Save chat defaults
            </button>
            {chatSaved && <small role="status">Saved</small>}
          </div>
        </fieldset>
      </form>
    </div>
  );
}
