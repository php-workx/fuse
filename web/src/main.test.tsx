import { act, screen } from '@testing-library/react';
import { expect, it, vi } from 'vitest';

it('mounts the actual disconnected console entrypoint in the root', async () => {
  const root = document.createElement('div');
  root.id = 'root';
  document.body.appendChild(root);
  vi.resetModules();
  const { consoleRoot } = await import('./main');
  expect(await screen.findByRole('heading', { name: 'Overview' })).toBeVisible();
  expect(screen.getByText('Local service not connected')).toBeVisible();
  act(() => consoleRoot.unmount());
  root.remove();
});

it('fails clearly when a host page has no console root', async () => {
  document.getElementById('root')?.remove();
  vi.resetModules();
  await expect(import('./main')).rejects.toThrow('Fuse console root is missing');
});
