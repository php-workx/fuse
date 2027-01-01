import { MantineProvider } from '@mantine/core';
import { render, screen, fireEvent } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { Notices } from './Notifications';

afterEach(() => vi.unstubAllGlobals());

it('shows a verified queue count, opens a generic drawer, and falls back when browser notices are unsupported', async () => {
  vi.stubGlobal('Notification', undefined);
  const markRead = vi.fn();
  render(<MantineProvider env="test"><Notices connection="live" pendingCount={2} truncated={false} unread={1} markRead={markRead}/></MantineProvider>);
  fireEvent.click(screen.getByRole('button', {name:'Notifications, 1 new'}));
  expect(await screen.findByText('2 verified pending requests')).toBeVisible();
  expect(screen.getByText('Browser notifications are unavailable. In-console notices remain active.')).toBeVisible();
  expect(markRead).toHaveBeenCalledOnce();
});

it('requests browser permission only when clicked and keeps in-console notices on denial', async () => {
  const requestPermission = vi.fn(async () => 'denied');
  vi.stubGlobal('Notification', { permission:'default', requestPermission });
  render(<MantineProvider env="test"><Notices connection="live" pendingCount={0} truncated={false} unread={0} markRead={() => {}}/></MantineProvider>);
  expect(requestPermission).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole('button', {name:'Notifications, 0 new'}));
  fireEvent.click(await screen.findByRole('button',{name:'Enable browser notifications'}));
  expect(await screen.findByText('Browser notifications are blocked. In-console notices remain active.')).toBeVisible();
  expect(requestPermission).toHaveBeenCalledOnce();
});

it('rechecks browser permission changed outside the console when the drawer opens',async()=>{
  const notification={permission:'denied',requestPermission:vi.fn(async()=> 'granted')};
  vi.stubGlobal('Notification',notification);
  render(<MantineProvider env="test"><Notices connection="live" pendingCount={1} truncated={false} unread={0} markRead={()=>{}}/></MantineProvider>);
  notification.permission='granted';
  fireEvent.click(screen.getByRole('button',{name:'Notifications, 0 new'}));
  fireEvent.click(await screen.findByRole('button',{name:'Enable browser notifications'}));
  expect(await screen.findByRole('button',{name:'Disable browser notifications'})).toBeVisible();
  expect(notification.requestPermission).toHaveBeenCalledOnce();
});

it('keeps in-console notices usable if browser notification support disappears',async()=>{
  const notification={permission:'granted',requestPermission:vi.fn(async()=> 'granted')};
  vi.stubGlobal('Notification',notification);
  const markRead=vi.fn();
  const view=(unread:number)=><MantineProvider env="test"><Notices connection="live" pendingCount={1} truncated={false} unread={unread} markRead={markRead}/></MantineProvider>;
  const {rerender}=render(view(0));
  fireEvent.click(screen.getByRole('button',{name:'Notifications, 0 new'}));
  fireEvent.click(await screen.findByRole('button',{name:'Enable browser notifications'}));
  expect(await screen.findByRole('button',{name:'Disable browser notifications'})).toBeVisible();
  vi.stubGlobal('Notification',undefined);
  rerender(view(1));
  expect(await screen.findByText('Browser notifications are unavailable. In-console notices remain active.')).toBeVisible();
});
