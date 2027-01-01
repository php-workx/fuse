import { Badge, Button, Drawer, Group, Stack, Text } from '@mantine/core';
import { useDisclosure } from '@mantine/hooks';
import { useEffect, useRef, useState } from 'react';
import { useLive } from '../api/LiveProvider';

type Props = {
  connection: string; pendingCount: number | null; truncated: boolean; unread: number; markRead: () => void; openRequest?: number;
};

export function Notices({ connection, pendingCount, truncated, unread, markRead, openRequest = 0 }: Readonly<Props>) {
  const [opened, { open, close }] = useDisclosure(false);
  const supported = typeof Notification !== 'undefined';
  const [permission, setPermission] = useState<NotificationPermission>(() => supported ? Notification.permission : 'denied');
  const [enabled, setEnabled] = useState(false);
  useEffect(() => {
    if (opened && typeof Notification !== 'undefined') {
      setPermission(Notification.permission);
      if (Notification.permission !== 'granted') setEnabled(false);
    }
  }, [opened, supported]);
  const previous = useRef(unread);
  const previousRequest = useRef(openRequest);
  useEffect(() => {
    if (previousRequest.current !== openRequest) { previousRequest.current = openRequest; markRead(); open(); }
  }, [openRequest, markRead, open]);
  const active = useRef<Notification | null>(null);

  useEffect(() => {
    const count = unread - previous.current;
    previous.current = unread;
    if (!enabled || count <= 0 || connection !== 'live' || typeof Notification === 'undefined' || Notification.permission !== 'granted') return;
    try {
      active.current?.close();
      const notice = new Notification('Fuse: pending authorization', { body: `${count} new verified request${count === 1 ? '' : 's'}. Open the local console to review.` });
      notice.onclick = () => { window.focus(); notice.close(); };
      active.current = notice;
    } catch { setEnabled(false); }
  }, [enabled, supported, unread, connection]);
  useEffect(() => () => active.current?.close(), []);

  const enable = async () => {
    if (typeof Notification === 'undefined') return;
    try {
      const result = await Notification.requestPermission();
      setPermission(result);
      setEnabled(result === 'granted');
    } catch { setEnabled(false); }
  };
  const showDrawer = () => { markRead(); open(); };
  return <>
    <Button size="xs" variant="subtle" onClick={showDrawer} aria-label={`Notifications, ${unread} new`}>
      Notifications {unread > 0 && <Badge ml={5} size="xs" variant="light">{unread}</Badge>}
    </Button>
    <Drawer opened={opened} onClose={close} position="right" title="Notifications" size="sm" closeButtonProps={{"aria-label":"Close notifications"}}>
      <Stack gap="md">
        {pendingCount === null || connection !== 'live' ?
          <Text c="dimmed">Current pending count is unavailable.</Text> :
          <Text fw={600}>{truncated ? 'At least ' : ''}{pendingCount} verified pending request{pendingCount === 1 ? '' : 's'}</Text>}
        <Text size="sm" c="dimmed">Review requests in Approvals. Notifications never approve a request.</Text>
        <Text size="sm" c="dimmed">Browser notices are optional, only while this console is open. Permission can change when the local port changes.</Text>
        {!supported && <Text size="sm">Browser notifications are unavailable. In-console notices remain active.</Text>}
        {supported && permission === 'denied' && <Text size="sm">Browser notifications are blocked. In-console notices remain active.</Text>}
        {supported && permission !== 'denied' && <Group>
          {enabled ? <Button variant="default" onClick={() => { setEnabled(false); active.current?.close(); }}>Disable browser notifications</Button> :
            <Button variant="default" onClick={() => void enable()}>Enable browser notifications</Button>}
        </Group>}
      </Stack>
    </Drawer>
  </>;
}

export function ConsoleNotices({openRequest=0}:Readonly<{openRequest?:number}>) {
  const live = useLive();
  const available = live.pending?.database === 'ready' && live.pending.secret === 'available';
  return <Notices connection={live.connection} pendingCount={available ? live.pending!.items.length : null}
    truncated={!!live.pending?.next_cursor} unread={live.unread} markRead={live.markRead} openRequest={openRequest}/>;
}
