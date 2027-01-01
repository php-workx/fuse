import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState } from 'react';
import type { ReactNode } from 'react';
import { decodeInventory, type IntegrationInventory } from './inventory';

export const SESSION_KEY = 'fuse.console.session';
const tokenFormat = /^[A-Za-z0-9_-]{43}$/;

type SessionView = { read_only: boolean; server_time: string; expires_at: string; idle_expires_at: string };
export type LocalStatus = { database: string; secret: string; mode: string; profile: string; policy: string; integrations: IntegrationInventory };
type Phase = 'unpaired' | 'checking' | 'paired' | 'offline';
type SessionState = { phase: Phase; view: SessionView | null; status: LocalStatus | null; error: string | null };
export type ReadPath = '/status' | '/pending' | '/grants' | '/summary' | '/events' | '/exports/events' | '/exports/stats';
export type ApprovalScope = 'once' | 'command' | 'session' | 'forever';
export type ApprovalDecision = 'approve' | 'deny';
export type ResponseReceipt = { recorded: true; audited: boolean };
export class MutationFailure extends Error {
  constructor(readonly kind: 'stale' | 'forbidden' | 'unauthorized' | 'invalid' | 'uncertain') { super(kind); }
}
type ConsoleSession = SessionState & {
  serverNow: () => number;
  respond: (handle:string, revision:string, decision:ApprovalDecision, scope:ApprovalScope, signal:AbortSignal) => Promise<ResponseReceipt>;
  revoke: (handle:string, revision:string, signal:AbortSignal) => Promise<void>; detail: (kind: 'events' | 'pending' | 'grants', id: number | string, reveal: boolean, signal: AbortSignal) => Promise<unknown>; read: (path: ReadPath, params: URLSearchParams, signal: AbortSignal) => Promise<unknown>; openStream: (signal: AbortSignal) => Promise<Response>; pair: (code: string) => Promise<void>; refresh: () => Promise<void>; logout: () => Promise<void> };
const SessionContext = createContext<ConsoleSession | null>(null);

class RequestFailure extends Error {
  constructor(readonly kind: 'unauthorized' | 'rate' | 'unavailable') { super(kind); }
}

function object(value: unknown): Record<string, unknown> {
  if (!value || typeof value !== 'object' || Array.isArray(value)) throw new RequestFailure('unavailable');
  return value as Record<string, unknown>;
}

function sessionView(value: unknown): SessionView {
  const data = object(value);
  const { read_only, server_time, expires_at, idle_expires_at } = data;
  if (typeof read_only !== 'boolean' || typeof server_time !== 'string' || typeof expires_at !== 'string' || typeof idle_expires_at !== 'string') {
    throw new RequestFailure('unavailable');
  }
  const now = Date.parse(server_time), end = Date.parse(expires_at), idle = Date.parse(idle_expires_at);
  if (!Number.isFinite(now) || !Number.isFinite(end) || !Number.isFinite(idle) || end <= now || idle <= now) throw new RequestFailure('unavailable');
  return { read_only, server_time, expires_at, idle_expires_at };
}

export function localStatus(value: unknown): LocalStatus {
  const data = object(value);
  const domains = {
    database: ['missing', 'ready', 'incompatible', 'unavailable'], secret: ['unknown', 'available', 'unavailable'],
    mode: ['enabled', 'disabled', 'dry_run', 'invalid'], profile: ['relaxed', 'balanced', 'strict', 'custom', 'unknown'],
    policy: ['default', 'primary', 'last_known_good', 'invalid', 'unknown'],
  } as const;
  const read = (key: keyof typeof domains): string => {
    const item = data[key];
    if (typeof item !== 'string' || !(domains[key] as readonly string[]).includes(item)) throw new RequestFailure('unavailable');
    return item;
  };
  return { database: read('database'), secret: read('secret'), mode: read('mode'), profile: read('profile'), policy: read('policy'), integrations: decodeInventory(data.integrations) };
}

// A bearer is exactly 32 random bytes, canonically encoded as unpadded base64url.
// Re-encoding rejects nonzero unused bits as well as arbitrary free-form text.
function canonicalBearer(value: unknown): string | null {
  if (typeof value !== 'string' || !tokenFormat.test(value)) return null;
  try {
    const bytes = atob(value.replaceAll('-', '+').replaceAll('_', '/') + '=');
    if (bytes.length !== 32) return null;
    // Exactly 32 bytes always produce one trailing padding character.
    const canonical = btoa(bytes).slice(0, -1).replaceAll('+', '-').replaceAll('/', '_');
    return canonical === value ? canonical : null;
  } catch { return null; }
}

function storedToken(): string | null {
  try { return canonicalBearer(sessionStorage.getItem(SESSION_KEY)); }
  catch { return null; }
}

function saveToken(token: string | null): void {
  try {
    const canonical = canonicalBearer(token);
    if (canonical) sessionStorage.setItem(SESSION_KEY, canonical);
    else sessionStorage.removeItem(SESSION_KEY);
  } catch { /* Memory-only pairing remains available when storage is blocked. */ }
}

async function request(path: '/session/pair' | '/session' | '/session/logout' | '/status', token: string | null,
  signal?: AbortSignal, options?: { code?: string; active?: boolean; logout?: boolean }): Promise<unknown> {
  const headers = new Headers({ Accept: 'application/json' });
  if (token) headers.set('Authorization', `Bearer ${token}`);
  if (options?.active) headers.set('X-Fuse-Activity', '1');
  if (options?.code !== undefined) headers.set('Content-Type', 'application/json');
  const deadline = AbortSignal.timeout(6_000);
  const requestSignal = signal ? AbortSignal.any([signal, deadline]) : deadline;
  const method=options?.code !== undefined || options?.logout ? 'POST' : 'GET';
  // Fetch's no-referrer policy can serialize Origin as null on a non-CORS
  // POST. Use CORS mode for fixed local POST routes, keeping strict server
  // Origin checks, same-origin CSP, omitted credentials and no redirects.
  const response = await fetch(`/api/v1${path}`, {
    method, headers, signal: requestSignal,
    body: options?.code !== undefined ? JSON.stringify({ code: options.code }) : undefined,
    credentials: 'omit', cache: 'no-store', mode: method==='POST'?'cors':'same-origin', redirect: 'error', referrerPolicy: 'no-referrer',
  });
  if (!response.ok) {
    if (response.status === 401) throw new RequestFailure('unauthorized');
    if (response.status === 429) throw new RequestFailure('rate');
    throw new RequestFailure('unavailable');
  }
  return response.json() as Promise<unknown>;
}

const initial = (phase: Phase = 'unpaired', error: string | null = null): SessionState => ({ phase, view: null, status: null, error });

export function SessionProvider({ children, onClear }: Readonly<{ children: ReactNode; onClear?: () => void }>) {
  const [savedToken] = useState(storedToken);
  const token = useRef(savedToken);
  const leaseDeadline = useRef(0);
  const serverClock=useRef<{time:number;monotonic:number}|null>(null);
  const serverNow=useCallback(()=>serverClock.current ? serverClock.current.time+performance.now()-serverClock.current.monotonic : Number.NaN,[]);
  const controller = useRef<AbortController | null>(null);
  const lastActivity = useRef(0);
  const [state, setState] = useState<SessionState>(() => initial(token.current ? 'checking' : 'unpaired'));

  const clear = useCallback((error: string | null = null) => {
    controller.current?.abort(); token.current = null; leaseDeadline.current = 0; serverClock.current=null; saveToken(null); onClear?.(); setState(initial('unpaired', error));
  }, [onClear]);

  const start = () => { controller.current?.abort(); const next = new AbortController(); controller.current = next; return next; };

  const check = useCallback(async (bearer: string, active: boolean, loading: boolean) => {
    const pending = start();
    if (loading) setState(previous => ({ ...previous, phase: 'checking', status: null, error: null }));
    try {
      const view = sessionView(await request('/session', bearer, pending.signal, { active }));
      serverClock.current={time:Date.parse(view.server_time),monotonic:performance.now()};
      leaseDeadline.current = Date.now() + Math.min(Date.parse(view.expires_at), Date.parse(view.idle_expires_at)) - Date.parse(view.server_time);
      const status = localStatus(await request('/status', bearer, pending.signal));
      if (!pending.signal.aborted) {
        if (active) { lastActivity.current = Date.now(); }
        saveToken(bearer);
        setState({ phase: 'paired', view, status, error: null });
      }
    } catch (error) {
      if (pending.signal.aborted) return;
      if (error instanceof RequestFailure && error.kind === 'unauthorized') clear();
      else { saveToken(null); setState(previous => ({ ...previous, phase: 'offline', status: null, error: 'Local service unavailable. Reconnect to verify the session.' })); }
    }
  }, [clear]);

  const pair = useCallback(async (code: string) => {
    const pending = start();
    setState(initial('checking'));
    let verifiedView: SessionView | null = null;
    try {
      const value = object(await request('/session/pair', null, pending.signal, { code: code.trim() }));
      const view = sessionView(value); verifiedView = view;
      serverClock.current={time:Date.parse(view.server_time),monotonic:performance.now()};
      leaseDeadline.current = Date.now() + Math.min(Date.parse(view.expires_at), Date.parse(view.idle_expires_at)) - Date.parse(view.server_time);
      const bearer = canonicalBearer(value.token);
      if (!bearer) throw new RequestFailure('unavailable');
      if (pending.signal.aborted) return;
      token.current = bearer; saveToken(bearer);
      const status = localStatus(await request('/status', bearer, pending.signal));
      if (!pending.signal.aborted) { lastActivity.current = Date.now(); setState({ phase: 'paired', view, status, error: null }); }
    } catch (error) {
      if (pending.signal.aborted) return;
      if (token.current && !(error instanceof RequestFailure && error.kind === 'unauthorized')) {
        saveToken(null); setState({ phase: 'offline', view: verifiedView, status: null, error: 'Pairing succeeded but local data is unavailable. Reconnect to verify.' });
      } else {
        clear(error instanceof RequestFailure && error.kind === 'rate' ? 'Too many attempts. Wait a minute, then request a fresh code.' : 'Pairing failed. Request a fresh code in the terminal.');
      }
    }
  }, [clear]);

  const authorizedRead = useCallback(async (path: string, signal: AbortSignal, stream: boolean, reveal = false): Promise<Response> => {
    const bearer = token.current;
    if (!bearer) throw new RequestFailure('unauthorized');
    const headers = new Headers({ Accept: stream ? 'text/event-stream' : 'application/json', Authorization: `Bearer ${bearer}` });
    const response = await fetch(`/api/v1${path}`, {
      method: reveal ? 'POST' : 'GET', headers, signal: stream ? signal : AbortSignal.any([signal, AbortSignal.timeout(6_000)]),
      credentials: 'omit', cache: 'no-store', mode: reveal?'cors':'same-origin', redirect: 'error', referrerPolicy: 'no-referrer',
    });
    if (response.status === 401) {
      if (token.current === bearer && !signal.aborted) clear();
      throw new RequestFailure('unauthorized');
    }
    if (!response.ok || token.current !== bearer || signal.aborted) throw new RequestFailure('unavailable');
    return response;
  }, [clear]);
  const read = useCallback(async (path: ReadPath, params: URLSearchParams, signal: AbortSignal) => {
    const query = params.toString();
    const response = await authorizedRead(query ? `${path}?${query}` : path, signal, false);
    return response.json() as Promise<unknown>;
  }, [authorizedRead]);
  const detail = useCallback(async (kind: 'events' | 'pending' | 'grants', id: number | string, reveal: boolean, signal: AbortSignal) => {
    if (kind === 'events' ? typeof id !== 'number' || !Number.isSafeInteger(id) || id < 1 :
        typeof id !== 'string' || !tokenFormat.test(id)) throw new RequestFailure('unavailable');
    const response = await authorizedRead(`/${kind}/${id}${reveal ? '/reveal' : ''}`, signal, false, reveal);
    return response.json() as Promise<unknown>;
  }, [authorizedRead]);

  const mutate = useCallback(async (path:string, body:Record<string,string>, signal:AbortSignal):Promise<unknown> => {
    const bearer=token.current;
    if (!bearer) throw new MutationFailure('unauthorized');
    try {
      const response=await fetch(`/api/v1${path}`, {
        method:'POST', headers:new Headers({Accept:'application/json','Authorization':`Bearer ${bearer}`,'Content-Type':'application/json'}),
        body:JSON.stringify(body), signal:AbortSignal.any([signal,AbortSignal.timeout(6_000)]),
        credentials:'omit', cache:'no-store', mode:'cors', redirect:'error', referrerPolicy:'no-referrer',
      });
      if(token.current!==bearer||signal.aborted)throw new MutationFailure('uncertain');
      if(response.status===401){clear();throw new MutationFailure('unauthorized');}
      if([404,409,410].includes(response.status))throw new MutationFailure('stale');
      if(response.status===403)throw new MutationFailure('forbidden');
      if([400,405,413,429].includes(response.status))throw new MutationFailure('invalid');
      if(!response.ok)throw new MutationFailure('uncertain');
      return await response.json() as unknown;
    } catch (error) {
      if(error instanceof MutationFailure)throw error;
      throw new MutationFailure('uncertain');
    }
  },[clear]);
  const respond=useCallback(async (handle:string,revision:string,decision:ApprovalDecision,scope:ApprovalScope,signal:AbortSignal):Promise<ResponseReceipt>=>{
    if(!canonicalBearer(handle)||!canonicalBearer(revision)||!['approve','deny'].includes(decision)||
      !['once','command','session','forever'].includes(scope)||(decision==='deny'&&scope!=='once'))throw new MutationFailure('invalid');
    const receipt=object(await mutate(`/pending/${handle}/response`,{revision,decision,scope},signal));
    if(receipt.recorded!==true||typeof receipt.audited!=='boolean')throw new MutationFailure('uncertain');
    return {recorded:true,audited:receipt.audited};
  },[mutate]);
  const revoke=useCallback(async(handle:string,revision:string,signal:AbortSignal)=>{
    if(!canonicalBearer(handle)||!canonicalBearer(revision))throw new MutationFailure('invalid');
    const receipt=object(await mutate(`/grants/${handle}/revoke`,{revision,confirm:'revoke'},signal));
    if(receipt.revoked!==true)throw new MutationFailure('uncertain');
  },[mutate]);

  const openStream = useCallback((signal: AbortSignal) => authorizedRead('/stream', signal, true), [authorizedRead]);

  const refresh = useCallback(async () => { if (token.current) await check(token.current, true, true); else clear(); }, [check, clear]);

  const logout = useCallback(async () => {
    const bearer = token.current;
    clear();
    if (!bearer) return;
    try { await request('/session/logout', bearer, undefined, { logout: true }); }
    catch (error) {
      if (!(error instanceof RequestFailure && error.kind === 'unauthorized') && !token.current) {
        setState(initial('unpaired', 'Local session cleared. Server logout could not be confirmed.'));
      }
    }
  }, [clear]);

  useEffect(() => {
    if (token.current) void check(token.current, false, true);
    else saveToken(null);
    return () => controller.current?.abort();
  }, [check]);

  useEffect(() => {
    if (!state.view && state.phase !== 'offline') return;
    const fallbackDeadline = Date.now() + 15 * 60_000;
    let timer: number;
    const checkDeadline = () => {
      // A renewal can finish its session request while status is still
      // outstanding. The old timer must honor the updated verified lease.
      const remaining = (leaseDeadline.current || fallbackDeadline) - Date.now();
      if (remaining <= 0) clear('Session expired. Request a fresh pairing code.');
      else timer = window.setTimeout(checkDeadline, remaining);
    };
    checkDeadline();
    return () => window.clearTimeout(timer);
  }, [state.view, state.phase, clear]);

  useEffect(() => {
    if (state.phase !== 'paired') return;
    const interaction = (event: Event) => {
      if (!event.isTrusted || !token.current || Date.now() - lastActivity.current < 30_000) return;
      lastActivity.current = Date.now(); void check(token.current, true, false);
    };
    window.addEventListener('pointerdown', interaction); window.addEventListener('keydown', interaction);
    return () => { window.removeEventListener('pointerdown', interaction); window.removeEventListener('keydown', interaction); };
  }, [state.phase, check]);

  const contextValue = useMemo(() => ({ ...state, pair, refresh, logout, read, openStream, detail, respond, revoke, serverNow }), [state, pair, refresh, logout, read, openStream, detail, respond, revoke, serverNow]);
  return <SessionContext.Provider value={contextValue}>{children}</SessionContext.Provider>
}

export function useSession(): ConsoleSession {
  const value = useContext(SessionContext);
  if (!value) throw new Error('Console session provider missing');
  return value;
}
