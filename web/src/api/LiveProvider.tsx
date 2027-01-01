import { useQuery, useQueryClient } from '@tanstack/react-query';
import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { localStatus, useSession, type LocalStatus } from './session';
import { FrameDecoder, nextInvalidation, type FeedFrame, type Category } from './live';

export type PendingItem = { handle: string; created_at: string; expires_at: string; source: string; action_kind: string };
export type PendingPage = { items: PendingItem[]; database: string; secret: string; rejected_in_page: number; next_cursor?: string };
type Connection = 'disconnected' | 'connecting' | 'live' | 'stale' | 'unavailable';
type Projection = 'status' | 'pending' | 'events' | 'summary' | 'grants';
const projections: readonly Projection[] = ['status','pending','events','summary','grants'];
type LiveView = { connection: Connection; refreshing: ReadonlySet<Projection>; pending: PendingPage | undefined; status: LocalStatus | undefined; unread: number; markRead: () => void };
const disconnected: LiveView = { connection: 'disconnected', refreshing: new Set(), pending: undefined, status: undefined, unread: 0, markRead: () => {} };
const LiveContext = createContext<LiveView>(disconnected);

export function decodePending(value: unknown): PendingPage {
  if (!value || typeof value !== 'object') throw new Error('Pending unavailable');
  const data = value as PendingPage;
  if (!['ready', 'missing'].includes(data.database) || !['available', 'unknown', 'unavailable'].includes(data.secret) ||
      !Array.isArray(data.items) || data.items.length > 100 || !Number.isSafeInteger(data.rejected_in_page) || data.rejected_in_page < 0 ||
      (data.next_cursor !== undefined && !/^[A-Za-z0-9_-]{43}$/.test(data.next_cursor))) throw new Error('Pending unavailable');
  const items = data.items.map(item => {
    if (!item || typeof item !== 'object' || typeof item.handle !== 'string' || !/^[A-Za-z0-9_-]{43}$/.test(item.handle) ||
        typeof item.created_at !== 'string' || !Number.isFinite(Date.parse(item.created_at)) ||
        typeof item.expires_at !== 'string' || !Number.isFinite(Date.parse(item.expires_at)) ||
        typeof item.source !== 'string' || item.source.length > 80 || typeof item.action_kind !== 'string' || item.action_kind.length > 80) {
      throw new Error('Pending unavailable');
    }
    const { handle, created_at, expires_at, source, action_kind } = item;
    return { handle, created_at, expires_at, source, action_kind };
  });
  return { items, database: data.database, secret: data.secret, rejected_in_page: data.rejected_in_page, next_cursor: data.next_cursor };
}

async function consumeStream(response: Response, controller: AbortController, onFrame: (frame: FeedFrame) => void) {
  if (!response.body || !response.headers.get('Content-Type')?.startsWith('text/event-stream')) throw new Error('Live stream unavailable');
  const reader = response.body.getReader();
  const decoder = new TextDecoder('utf-8', { fatal: true });
  const parser = new FrameDecoder();
  const cancel = () => { void reader.cancel().catch(() => {}); };
  controller.signal.addEventListener('abort', cancel, { once: true });
  try {
    while (!controller.signal.aborted) {
      const result = await reader.read();
      if (result.done) break;
      for (const frame of parser.push(decoder.decode(result.value, { stream: true }))) {
        if (!controller.signal.aborted) onFrame(frame);
      }
    }
  } finally {
    controller.signal.removeEventListener('abort', cancel);
    await reader.cancel().catch(() => {});
    reader.releaseLock();
  }
}

function useConnection(openStream: (signal: AbortSignal) => Promise<Response>, invalidate: (categories: Category[], resetBaseline: boolean) => void) {
  const [connection, setConnection] = useState<Connection>('connecting');
  useEffect(() => {
    let stopped = false;
    let active: AbortController | undefined;
    let retry: ReturnType<typeof setTimeout>;
    let attempts = 0;
    function scheduleRetry(delay: number) {
      clearTimeout(retry);
      if (!stopped) retry = setTimeout(() => void connect(), delay);
    }
    const onOffline = () => {
      clearTimeout(retry);
      setConnection('stale');
      if (active) active.abort();
      else scheduleRetry(0);
    };
    const onOnline = () => {
      if (!active) scheduleRetry(0);
    };
    async function connect() {
      if (stopped || active) return;
      const controller = new AbortController();
      active = controller;
      let watchdog: ReturnType<typeof setTimeout>;
      const resetWatchdog = () => {
        clearTimeout(watchdog);
        watchdog = setTimeout(() => controller.abort(), 10_000);
      };
      resetWatchdog();
      let previous: FeedFrame | null = null;
      try {
        const response = await openStream(controller.signal);
        await consumeStream(response, controller, frame => {
          if (stopped) return;
          resetWatchdog();
          attempts = 0;
          const resetBaseline = previous?.epoch !== frame.epoch || frame.sequence !== previous.sequence + 1 || frame.changed.includes('unavailable');
          const changed = nextInvalidation(previous, frame);
          previous = frame;
          if (changed.includes('unavailable')) setConnection('unavailable');
          else if (changed.includes('refresh') || !changed.includes('heartbeat')) setConnection(current => current === 'unavailable' && !changed.includes('refresh') ? current : 'live');
          invalidate(changed, resetBaseline);
        });
      } catch { /* Retry only the passive stream, never an action. */ }
      finally { clearTimeout(watchdog!); controller.abort(); if (active === controller) active = undefined; }
      if (!stopped) {
        setConnection('stale');
        const delay = Math.min(15_000, 500 * 2 ** Math.min(attempts++, 5));
        scheduleRetry(delay + Math.random() * 250);
      }
    }
    window.addEventListener('offline', onOffline);
    window.addEventListener('online', onOnline);
    // Browser online state describes external connectivity, not loopback.
    void connect();
    return () => {
      stopped = true; active?.abort(); clearTimeout(retry);
      window.removeEventListener('offline', onOffline);
      window.removeEventListener('online', onOnline);
    };
  }, [openStream, invalidate]);
  return connection;
}

function ConnectedLive({ children }: Readonly<{ children: ReactNode }>) {
  const session = useSession();
  const client = useQueryClient();
  const [unread, setUnread] = useState(0);
  const known = useRef<Set<string> | null>(null);
  const resetBaseline = useRef(true);
  const [refreshing, setRefreshing] = useState<ReadonlySet<Projection>>(() => new Set());
  const queued = useRef(new Map<Projection, { dirty: boolean }>());
  const generation = useRef(0);
  useEffect(() => () => { generation.current++; queued.current.clear(); }, []);

  const invalidate = useCallback((changed: Category[], reset: boolean) => {
    if (reset) resetBaseline.current = true;
    const affected = changed.includes('refresh') || changed.includes('unavailable') ?
      projections : projections.filter(category => category==='grants'?changed.includes('pending')||changed.includes('events'):changed.includes(category));
    const epoch = generation.current;
    for (const category of affected) {
      const queryKey = ['console', category];
      // Mark even inactive projections stale. One bounded refresh drain per
      // category preserves invalidations during initial and subsequent reads.
      void client.invalidateQueries({ queryKey, refetchType: 'none' });
      const existing = queued.current.get(category);
      if (existing) { existing.dirty = true; continue; }
      const job = { dirty: true };
      queued.current.set(category, job);
      setRefreshing(current => new Set([...current, category]));
      const drain = async () => {
        while (job.dirty && generation.current === epoch) {
          job.dirty = false;
          // Cancel an outstanding initial query explicitly; refetch alone
          // can reuse its old promise when no cached data is present.
          await client.cancelQueries({ queryKey });
          if (generation.current !== epoch) return;
          await client.invalidateQueries({ queryKey }, { cancelRefetch: false });
        }
        if (generation.current !== epoch) return;
        queued.current.delete(category);
        setRefreshing(current => {
          const next = new Set(current); next.delete(category); return next;
        });
      };
      void drain();
    }
  }, [client]);
  const connection = useConnection(session.openStream, invalidate);
  const status = useQuery({
    queryKey: ['console', 'status'],
    queryFn: async ({ signal }) => localStatus(await session.read('/status', new URLSearchParams(), signal)),
    retry: false, networkMode: 'always', staleTime: Infinity, refetchOnWindowFocus: false, refetchOnReconnect: false,
    refetchInterval: connection === 'stale' || connection === 'unavailable' ? 5_000 : false,
  });
  const pending = useQuery({
    queryKey: ['console', 'pending'],
    queryFn: async ({ signal }) => decodePending(await session.read('/pending', new URLSearchParams({ limit: '100' }), signal)),
    retry: false, networkMode: 'always', staleTime: Infinity, refetchOnWindowFocus: false, refetchOnReconnect: false,
    refetchInterval: connection === 'stale' ? 5_000 : false,
  });
  useEffect(() => {
    if (connection !== 'live' || refreshing.has('pending') || pending.isStale || pending.data?.database !== 'ready' || pending.data.secret !== 'available' || pending.isError) return;
    const handles = new Set(pending.data.items.map(item => item.handle));
    if (known.current && !resetBaseline.current) {
      const newCount = [...handles].filter(handle => !known.current?.has(handle)).length;
      if (newCount) setUnread(count => Math.min(100, count + newCount));
    }
    known.current = handles;
    resetBaseline.current = false;
  }, [connection, refreshing, pending.data, pending.dataUpdatedAt, pending.isError, pending.isStale]);
  const markRead = useCallback(() => setUnread(0), []);
  const value = useMemo(() => ({
    connection, refreshing, pending: connection === 'live' && !refreshing.has('pending') && !pending.isStale && !pending.isError ? pending.data : undefined,
    status: connection === 'live' && !refreshing.has('status') && !status.isStale && !status.isError ? status.data : undefined, unread, markRead,
  }), [connection, refreshing, pending.data, pending.isError, pending.isStale, status.data, status.isError, status.isStale, unread, markRead]);
  return <LiveContext.Provider value={value}>{children}</LiveContext.Provider>;
}

export function LiveProvider({ children }: Readonly<{ children: ReactNode }>) {
  const { phase } = useSession();
  return phase === 'paired' ? <ConnectedLive>{children}</ConnectedLive> : <LiveContext.Provider value={disconnected}>{children}</LiveContext.Provider>;
}

export function useLive() { return useContext(LiveContext); }
