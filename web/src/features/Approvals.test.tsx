import { MantineProvider } from '@mantine/core';
import { render, screen, fireEvent } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { QueueTable } from './Approvals';
const fixture={handle:'A'.repeat(43),created_at:'2027-01-01T10:00:00Z',expires_at:'2027-01-01T10:05:00Z',source:'hook',action_kind:'shell'};
it('lists only verified metadata and provides a read-only review handoff, not an approve button',()=>{
  const select=vi.fn();
  render(<MantineProvider env="test"><QueueTable items={[fixture]} onSelect={select}/></MantineProvider>);
  expect(screen.getByText('shell')).toBeVisible();
  expect(screen.queryByRole('button',{name:'Approve'})).not.toBeInTheDocument();
  expect(screen.queryByText(fixture.handle)).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole('button',{name:'Review request'}));
  expect(select).toHaveBeenCalledWith(fixture.handle);
});
