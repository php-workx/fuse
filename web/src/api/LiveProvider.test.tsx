import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { render, screen, waitFor, fireEvent, act } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { SessionProvider, SESSION_KEY, useSession } from './session';
import { LiveProvider, useLive } from './LiveProvider';

const token = 'A'.repeat(43);
const now = '2027-01-01T12:00:00Z';
const view = { read_only: true, server_time: now, expires_at: '2027-01-01T20:00:00Z', idle_expires_at: '2027-01-01T12:15:00Z' };
const status = { database: 'ready', secret: 'available', mode: 'enabled', profile: 'strict', policy: 'primary' };
const item = (handle: string) => ({ handle, created_at: now, expires_at: view.idle_expires_at, source: 'claude', action_kind: 'shell' });
const json = (body: unknown) => new Response(JSON.stringify(body));
function Probe() {
  const live = useLive();
  const session = useSession();
  return <><div>{live.connection}</div><div>Pending: {live.pending?.items.length ?? 'unknown'}</div><div>New: {live.unread}</div>
    <button onClick={() => void session.logout()}>Logout</button></>;
}
afterEach(() => { vi.unstubAllGlobals(); sessionStorage.clear(); });

it('authenticates passive stream and queue reads, skips initial notices, refreshes on invalidation and aborts on logout', async () => {
  sessionStorage.setItem(SESSION_KEY, token);
  const old = item('B'.repeat(43)), added = item('C'.repeat(43));
  let items = [old];
  let stream!: ReadableStreamDefaultController<Uint8Array>;
  let signal: AbortSignal | undefined;
  const encoder = new TextEncoder();
  const send = (sequence: number, changed: string[]) => stream.enqueue(encoder.encode('data: '+JSON.stringify({ epoch: token, sequence, changed, server_now: now })+'\n\n'));
  vi.stubGlobal('fetch', vi.fn(async (url: string, init?: RequestInit) => {
    expect(new Headers(init?.headers).get('Authorization')).toBe('Bearer '+token);
    expect(new Headers(init?.headers).has('X-Fuse-Activity')).toBe(false);
    if (url === '/api/v1/session') return json(view);
    if (url === '/api/v1/status') return json(status);
    if (url === '/api/v1/session/logout') return json({});
    if (url === '/api/v1/pending?limit=100') return json({items, database:'ready', secret:'available', rejected_in_page:0});
    if (url === '/api/v1/stream') {
      signal = init?.signal ?? undefined;
      return new Response(new ReadableStream({ start(c) { stream = c; send(0, ['refresh']); } }), {headers:{'Content-Type':'text/event-stream'}});
    }
    throw new Error('unexpected path');
  }));
  const client = new QueryClient({defaultOptions:{queries:{retry:false}}});
  render(<QueryClientProvider client={client}><SessionProvider onClear={() => client.clear()}><LiveProvider><Probe/></LiveProvider></SessionProvider></QueryClientProvider>);
  await screen.findByText('Pending: 1');
  expect(screen.getByText('New: 0')).toBeVisible();
  expect(screen.getByText('live')).toBeVisible();
  items = [old, added];
  await act(async () => send(1, ['refresh']));
  await screen.findByText('Pending: 2');
  await screen.findByText('New: 1');
  await act(async () => send(2, ['pending']));
  await waitFor(() => expect(screen.getByText('New: 1')).toBeVisible());
  await act(async () => window.dispatchEvent(new Event('offline')));
  expect(await screen.findByText('stale')).toBeVisible();
  expect(screen.getByText('Pending: unknown')).toBeVisible();
  fireEvent.click(screen.getByRole('button',{name:'Logout'}));
  await waitFor(() => expect(signal?.aborted).toBe(true));
  expect(screen.getByText('Pending: unknown')).toBeVisible();
  expect(screen.getByText('New: 0')).toBeVisible();
});
