import { MantineProvider } from '@mantine/core';
import { render, screen, fireEvent } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { describe, expect, it } from 'vitest';
import { App } from './App';
import { SessionProvider } from '../api/session';

describe('navigation shell', () => {
  it('exposes all approved sections and an honest disconnected state', () => {
    render(<MantineProvider defaultColorScheme="dark" env="test"><MemoryRouter><SessionProvider><App /></SessionProvider></MemoryRouter></MantineProvider>);
    const sections = ['Overview', 'Approvals', 'Activity', 'Statistics', 'Integrations', 'Settings'];
    for (const section of sections) {
      expect(screen.getByRole('link', { name: section })).toBeVisible();
    }
    expect(screen.getByRole('heading', { name: 'Overview' })).toBeVisible();
    expect(screen.getByText('Local service not connected')).toBeVisible();
    expect(screen.getByText('Read-only')).toBeVisible();

    for (const section of sections.slice(1)) {
      fireEvent.click(screen.getByRole('link', { name: section }));
      expect(screen.getByRole('heading', { name: section })).toBeVisible();
      expect(screen.getByRole('link', { name: section })).toHaveAttribute('aria-current', 'page');
    }
    expect(screen.queryByRole('button', { name: /approve|deny/i })).not.toBeInTheDocument();
  });
});

it('recovers unknown routes without fabricating a connected state', async () => {
  render(<MantineProvider defaultColorScheme="dark" env="test"><MemoryRouter initialEntries={['/unavailable']}><SessionProvider><App /></SessionProvider></MemoryRouter></MantineProvider>);
  expect(await screen.findByRole('heading', { name: 'Overview' })).toBeVisible();
  expect(screen.getByText('Local service not connected')).toBeVisible();
  expect(screen.getByRole('link', { name: 'Overview' })).toHaveAttribute('aria-current', 'page');
});
