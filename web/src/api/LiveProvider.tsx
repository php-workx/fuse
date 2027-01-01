import { useQuery, useQueryClient } from '@tanstack/react-query';
import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { localStatus, useSession, type LocalStatus } from './session';
import { FrameDecoder, nextInvalidation, type FeedFrame, type Category } from './live';

export type PendingItem = { handle: string; created_at: string; expires_at: string; source: string; action_kind: string };
export type PendingPage = { items: PendingItem[]; database: string; secret: string; rejected_in_page: number; next_cursor?: string };
type Connection = 'disconnected' | 'connecting' | 'live' | 'stale' | 'unavailable';
type LiveView = { connection: Connection; pending: PendingPage | undefined; status: LocalStatus | undefined; unread: number; markRead: () => void };
const disconnected: LiveView = { connection: 'disconnected', pending: undefined, status: undefined, unread: 0, markRead: () => {} };
const LiveContext = createContext<LiveView>(disconnected);

function decodePending(value: unknown): PendingPage {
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
    let offline = !navigator.onLine;
    function scheduleRetry(delay: number) {
      clearTimeout(retry);
      if (!stopped && !offline) retry = setTimeout(() => void connect(), delay);
    }
    const onOffline = () => {
      offline = true;
      clearTimeout(retry);
      active?.abort();
      setConnection('stale');
    };
    const onOnline = () => {
      offline = false;
      scheduleRetry(0);
    };
    async function connect() {
      if (stopped || offline) return;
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
          const resetBaseline = previous === null || previous.epoch !== frame.epoch || frame.sequence !== previous.sequence + 1 || frame.changed.includes('unavailable');
          const changed = nextInvalidation(previous, frame);
          previous = frame;
          if (changed.includes('unavailable')) setConnection('unavailable');
          else if (changed.includes('refresh') || !changed.includes('heartbeat')) setConnection(current => current === 'unavailable' && !changed.includes('refresh') ? current : 'live');
          invalidate(changed, resetBaseline);
        });
      } catch { /* Retry only the passive stream, never an action. */ }
      finally { clearTimeout(watchdog!); controller.abort(); }
      if (!stopped) {
        setConnection('stale');
        const delay = Math.min(15_000, 500 * 2 ** Math.min(attempts++, 5));
        scheduleRetry(delay + Math.random() * 250);
      }
    }
    window.addEventListener('offline', onOffline);
    window.addEventListener('online', onOnline);
    if (offline) setConnection('stale');
    else void connect();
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
  const invalidate = useCallback((changed: Category[], reset: boolean) => {
    if (reset) resetBaseline.current = true;
    if (changed.includes('refresh') || changed.includes('unavailable')) {
      void client.invalidateQueries({ queryKey: ['console'] });
    } else {
      for (const category of changed) {
        if (category !== 'heartbeat') void client.invalidateQueries({ queryKey: ['console', category] });
      }
    }
  }, [client]);
  const connection = useConnection(session.openStream, invalidate);
  const status = useQuery({
    queryKey: ['console', 'status'],
    queryFn: async ({ signal }) => localStatus(await session.read('/status', new URLSearchParams(), signal)),
    retry: false, staleTime: Infinity, refetchOnWindowFocus: false, refetchOnReconnect: false,
    refetchInterval: connection === 'stale' || connection === 'unavailable' ? 5_000 : false,
  });
  const pending = useQuery({
    queryKey: ['console', 'pending'],
    queryFn: async ({ signal }) => decodePending(await session.read('/pending', new URLSearchParams({ limit: '100' }), signal)),
    retry: false, staleTime: Infinity, refetchOnWindowFocus: false, refetchOnReconnect: false,
    refetchInterval: connection === 'stale' ? 5_000 : false,
  });
  useEffect(() => {
    if (!pending.data || pending.data.database !== 'ready' || pending.data.secret !== 'available' || pending.isError) return;
    const handles = new Set(pending.data.items.map(item => item.handle));
    if (known.current && !resetBaseline.current) {
      const newCount = [...handles].filter(handle => !known.current?.has(handle)).length;
      if (newCount) setUnread(count => Math.min(100, count + newCount));
    }
    known.current = handles;
    resetBaseline.current = false;
  }, [pending.data, pending.dataUpdatedAt, pending.isError]);
  const markRead = useCallback(() => setUnread(0), []);
  const value = useMemo(() => ({
    connection, pending: connection === 'live' && !pending.isError ? pending.data : undefined,
    status: connection === 'live' && !status.isError ? status.data : undefined, unread, markRead,
  }), [connection, pending.data, pending.isError, status.data, status.isError, unread, markRead]);
  return <LiveContext.Provider value={value}>{children}</LiveContext.Provider>;
}

export function LiveProvider({ children }: Readonly<{ children: ReactNode }>) {
  const { phase } = useSession();
  return phase === 'paired' ? <ConnectedLive>{children}</ConnectedLive> : <LiveContext.Provider value={disconnected}>{children}</LiveContext.Provider>;
}

export function useLive() { return useContext(LiveContext); }
