import { MantineProvider } from '@mantine/core';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { App } from './App';
import { SessionProvider, SESSION_KEY } from '../api/session';

const token = 'A'.repeat(43);
const code = 'B'.repeat(43);
const session = { read_only: true, server_time: '2027-01-01T12:00:00Z', expires_at: '2027-01-01T20:00:00Z', idle_expires_at: '2027-01-01T12:15:00Z' };
const status = { database: 'ready', secret: 'available', mode: 'enabled', profile: 'strict', policy: 'primary' };
const response = (body: unknown, statusCode = 200) => new Response(JSON.stringify(body), { status: statusCode, headers: { 'Content-Type': 'application/json' } });

function renderApp() {
  return render(<MantineProvider defaultColorScheme="dark" env="test"><MemoryRouter><SessionProvider><App /></SessionProvider></MemoryRouter></MantineProvider>);
}

beforeEach(() => sessionStorage.clear());
afterEach(() => { vi.unstubAllGlobals(); vi.restoreAllMocks(); sessionStorage.clear(); });

describe('local pairing', () => {
  it('uses the single-use code only in the pairing request, then reads local status and logs out', async () => {
    const fetcher = vi.fn(async (url: string, init?: RequestInit) => {
      expect(init?.credentials).toBe('omit');
      expect(init?.cache).toBe('no-store');
      if (url === '/api/v1/session/pair') {
        expect(init?.method).toBe('POST');
        expect(JSON.parse(String(init?.body))).toEqual({ code });
        return response({ ...session, token });
      }
      expect(new Headers(init?.headers).get('Authorization')).toBe(`Bearer ${token}`);
      if (url === '/api/v1/status') return response(status);
      if (url === '/api/v1/session/logout') return response({ logged_out: true });
      throw new Error('unexpected path');
    });
    vi.stubGlobal('fetch', fetcher);
    renderApp();
    fireEvent.change(screen.getByLabelText('Pairing code'), { target: { value: code } });
    fireEvent.click(screen.getByRole('button', { name: 'Connect' }));
    expect(await screen.findByText('Connected to local service')).toBeVisible();
    expect(screen.getByText('strict')).toBeVisible();
    expect(sessionStorage.getItem(SESSION_KEY)).toBe(token);
    expect(sessionStorage).toHaveLength(1);
    expect(localStorage.getItem(SESSION_KEY)).toBeNull();
    expect(document.body.textContent).not.toContain(code);
    fireEvent.click(screen.getByRole('button', { name: 'Log out' }));
    await waitFor(() => expect(fetcher.mock.calls.some(([url]) => url === '/api/v1/session/logout')).toBe(true));
    expect(sessionStorage.getItem(SESSION_KEY)).toBeNull();
    expect(screen.getByText('Local service not connected')).toBeVisible();
  });

  it('clears an invalid stored token instead of claiming connection', async () => {
    sessionStorage.setItem(SESSION_KEY, token);
    vi.stubGlobal('fetch', vi.fn(async () => response({ code: 'unauthorized' }, 401)));
    renderApp();
    expect(await screen.findByLabelText('Pairing code')).toBeVisible();
    expect(sessionStorage.getItem(SESSION_KEY)).toBeNull();
    expect(screen.queryByText('Connected to local service')).not.toBeInTheDocument();
  });

  it('reports an invalid pairing generically without retaining the code', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => response({ message: 'private malicious response text' }, 401)));
    renderApp();
    fireEvent.change(screen.getByLabelText('Pairing code'), { target: { value: code } });
    fireEvent.click(screen.getByRole('button', { name: 'Connect' }));
    expect(await screen.findByText('Pairing failed. Request a fresh code in the terminal.')).toBeVisible();
    expect(screen.getByLabelText('Pairing code')).toHaveValue('');
    expect(document.body.textContent).not.toContain('private malicious response text');
    expect(sessionStorage.getItem(SESSION_KEY)).toBeNull();
  });
});

it('keeps bearer memory-only when storage is denied, and refreshes only on explicit action', async () => {
  const original = Storage.prototype.setItem;
  vi.spyOn(Storage.prototype, 'setItem').mockImplementation(function (this: Storage, key, value) {
    if (key === SESSION_KEY) throw new DOMException('storage denied');
    original.call(this, key, value);
  });
  const fetcher = vi.fn(async (url: string, init?: RequestInit) => {
    if (url === '/api/v1/session/pair') return response({ ...session, token });
    if (url === '/api/v1/status') {
      expect(new Headers(init?.headers).get('X-Fuse-Activity')).toBeNull();
      return response(status);
    }
    if (url === '/api/v1/session') {
      expect(new Headers(init?.headers).get('X-Fuse-Activity')).toBe('1');
      return response(session);
    }
    throw new Error('unexpected path');
  });
  vi.stubGlobal('fetch', fetcher);
  renderApp();
  fireEvent.change(screen.getByLabelText('Pairing code'), { target: { value: code } });
  fireEvent.click(screen.getByRole('button', { name: 'Connect' }));
  expect(await screen.findByText('Connected to local service')).toBeVisible();
  expect(sessionStorage.getItem(SESSION_KEY)).toBeNull();
  fireEvent.click(screen.getByRole('button', { name: 'Refresh status' }));
  await waitFor(() => expect(fetcher.mock.calls.some(([url]) => url === '/api/v1/session')).toBe(true));
  expect(await screen.findByText('Connected to local service')).toBeVisible();
});

it('removes an unverified persisted token on disconnect, but can reconnect from memory', async () => {
  sessionStorage.setItem(SESSION_KEY, token);
  let offline = true;
  vi.stubGlobal('fetch', vi.fn(async (url: string) => {
    if (offline) throw new TypeError('network unavailable');
    if (url === '/api/v1/session') return response(session);
    return response(status);
  }));
  renderApp();
  expect(await screen.findByRole('button', { name: 'Reconnect' })).toBeVisible();
  expect(sessionStorage.getItem(SESSION_KEY)).toBeNull();
  offline = false;
  fireEvent.click(screen.getByRole('button', { name: 'Reconnect' }));
  expect(await screen.findByText('Connected to local service')).toBeVisible();
  expect(sessionStorage.getItem(SESSION_KEY)).toBe(token);
});

it('rejects a non-canonical stored bearer and clears it before any HTTP request', async () => {
  // B in the final character carries nonzero unused bits for a 32-byte value.
  sessionStorage.setItem(SESSION_KEY, `${'A'.repeat(42)}B`);
  const fetcher = vi.fn(async () => response({ code: 'unauthorized' }, 401));
  vi.stubGlobal('fetch', fetcher);
  renderApp();
  expect(await screen.findByLabelText('Pairing code')).toBeVisible();
  expect(fetcher).not.toHaveBeenCalled();
  expect(sessionStorage.getItem(SESSION_KEY)).toBeNull();
});

it('never saves or sends a non-canonical bearer returned by pairing', async () => {
  const fetcher = vi.fn(async () => response({ ...session, token: `${'A'.repeat(42)}B` }));
  vi.stubGlobal('fetch', fetcher);
  renderApp();
  fireEvent.change(screen.getByLabelText('Pairing code'), { target: { value: code } });
  fireEvent.click(screen.getByRole('button', { name: 'Connect' }));
  expect(await screen.findByText('Pairing failed. Request a fresh code in the terminal.')).toBeVisible();
  expect(fetcher).toHaveBeenCalledTimes(1);
  expect(sessionStorage.getItem(SESSION_KEY)).toBeNull();
});
