import { MantineProvider } from '@mantine/core';
import { render, screen, fireEvent } from '@testing-library/react';
import { expect,it,vi } from 'vitest';
import { decodeInventory } from '../api/inventory';
import { HealthView, Appearance } from './Health';

const inventory = {
  claude:{state:'configured',bash:true,mcp:true,native_files:2,skill_shell:false,native_search:true,failure_blocking:true},
  codex:{state:'configured',mode:'native'},mcp:{state:'configured',proxy_count:2},live_certification:'unverified' as const,
};
const status={database:'ready',secret:'available',mode:'enabled',profile:'strict',policy:'primary',integrations:inventory};
it('never represents configuration as live certification and omits raw values',()=>{
  const parsed=decodeInventory({...inventory,claude:{...inventory.claude,command:'PRIVATE',path:'/private'}});
  expect(parsed.claude).not.toHaveProperty('command');
  expect(()=>decodeInventory({...inventory, live_certification:'certified'})).toThrow();
  render(<MantineProvider env="test"><HealthView status={{...status,integrations:parsed}}/></MantineProvider>);
  expect(screen.getByText('Live delivery not certified')).toBeVisible();
  expect(screen.getByText('2 of 4')).toBeVisible();
  expect(screen.queryByText('PRIVATE')).not.toBeInTheDocument();
});
it('shows invalid policy, unavailable key and dry-run mode as separate warnings',()=>{
  render(<MantineProvider env="test"><HealthView status={{...status,mode:'dry_run',policy:'invalid',secret:'unavailable'}}/></MantineProvider>);
  expect(screen.getByText('Dry-run mode')).toBeVisible();
  expect(screen.getByText('Policy invalid')).toBeVisible();
  expect(screen.getByText('Approval verification unavailable')).toBeVisible();
});
it('lets the operator switch trusted appearance settings and open shared notification controls',()=>{
  const open=vi.fn();
  render(<MantineProvider defaultColorScheme="dark" env="test"><Appearance openNotices={open}/></MantineProvider>);
  fireEvent.click(screen.getByText('Light', {exact:true}));
  expect(document.documentElement).toHaveAttribute('data-mantine-color-scheme','light');
  fireEvent.click(screen.getByRole('button',{name:'Manage notifications'}));
  expect(open).toHaveBeenCalledOnce();
});
