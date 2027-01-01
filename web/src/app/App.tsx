import { Alert, AppShell, Badge, Burger, Button, Group, Paper, SimpleGrid, Stack, Text, Title } from '@mantine/core';
import { useState } from 'react';
import { useDisclosure } from '@mantine/hooks';
import { NavLink, Navigate, Route, Routes } from 'react-router-dom';
import styles from './App.module.css';
import { Pairing } from './Pairing';
import { useSession } from '../api/session';
import { useLive } from '../api/LiveProvider';
import { ConsoleNotices } from './Notifications';
import { SummaryView } from '../features/Summary';
import { ActivityView } from '../features/Activity';
import { ApprovalsView } from '../features/Approvals';
import { HealthWarnings, IntegrationView, SettingsView } from '../features/Health';

const sections = [
  { title: 'Overview', path: '/', description: 'Current policy decisions, activity and pending requests.' },
  { title: 'Approvals', path: '/approvals', description: 'Review pending authorization requests and their current status.' },
  { title: 'Activity', path: '/activity', description: 'Inspect recorded decisions and their effective policy outcomes.' },
  { title: 'Statistics', path: '/statistics', description: 'Understand decision distribution, coverage and approval pressure.' },
  { title: 'Integrations', path: '/integrations', description: 'See configured integration posture and verification status.' },
  { title: 'Settings', path: '/settings', description: 'Manage console appearance and local preferences.' },
] as const;

export function App() {
  const [navigationOpened, { toggle, close }] = useDisclosure(false);
  const session = useSession();
  const live = useLive();
  const [noticeRequest,setNoticeRequest]=useState(0);

  return (
    <AppShell
      layout="alt"
      header={{ height: 64 }}
      navbar={{ width: 224, breakpoint: 'sm', collapsed: { mobile: !navigationOpened } }}
      padding="lg"
      classNames={{ header: styles.header, navbar: styles.navbar, main: styles.main }}
    >
      <AppShell.Header>
        <Group justify="space-between" wrap="nowrap" gap="xs" className={styles.topbar}>
          <Group wrap="nowrap" gap="xs">
            <Burger hiddenFrom="sm" opened={navigationOpened} onClick={toggle}
              aria-label="Toggle navigation" aria-expanded={navigationOpened} size="sm" />
            <Text fw={700} className={styles.brand}>fuse<span>.</span></Text>
            <Text size="sm" c="dimmed" visibleFrom="sm">Local console</Text>
          </Group>
          <Group gap="xs" wrap="nowrap"><Badge visibleFrom="xs" color="gray" variant="light" radius="sm">Read-only</Badge>
            {session.phase === 'paired' && <><ConsoleNotices openRequest={noticeRequest}/><Button variant="subtle" size="xs" onClick={() => void session.logout()}>Log out</Button></>}
          </Group>
        </Group>
      </AppShell.Header>
      <AppShell.Navbar p="md" aria-label="Console navigation">
        <Stack gap="sm" className={styles.sidebar}>
          <Group gap="sm" className={styles.sidebarBrand}>
            <span className={styles.mark} aria-hidden="true">F</span>
            <div>
              <Text fw={700} size="xl" lh={1.1}>fuse<span className={styles.accent}>.</span></Text>
              <Text c="dimmed" size="xs">LOCAL CONSOLE</Text>
            </div>
          </Group>
          <Text c="dimmed" size="xs" fw={700} className={styles.navLabel}>WORKSPACE</Text>
          <nav aria-label="Sections" className={styles.links}>
            {sections.map((section, index) => (
              <NavLink
                key={section.path}
                to={section.path}
                end={section.path === '/'}
                className={({ isActive }) => isActive ? styles.activeLink : styles.link}
                onClick={close}
              >
                <span aria-hidden="true" className={styles.index}>{String(index + 1).padStart(2, '0')}</span>
                {section.title}
                {section.path === '/approvals' && live.pending?.database === 'ready' && live.pending.secret === 'available' && <Badge size="xs" variant="light">{live.pending.items.length}{live.pending.next_cursor ? '+' : ''}</Badge>}
              </NavLink>
            ))}
          </nav>
          <Paper withBorder p="sm" radius="md" className={styles.connection}>
            <Text size="sm" fw={600}>Private by design</Text>
            <Text size="xs" c="dimmed">{session.phase === 'paired' ? 'Connected to local service' : 'No local service connected'}</Text>
            {session.phase === 'paired' && <Badge size="xs" variant="light" color={live.connection === 'live' ? 'green' : 'yellow'} aria-live="polite">{live.connection === 'live' ? 'Live updates' : `Updates: ${live.connection}`}</Badge>}
          </Paper>
        </Stack>
      </AppShell.Navbar>
      <AppShell.Main>
        <Routes>
          {sections.map(section => (
            <Route
              key={section.path}
              path={section.path}
              element={
                <Stack gap="lg" className={styles.content}>
                  <div>
                    <Title order={1}>{section.title}</Title>
                    <Text c="dimmed" mt="xs">{section.description}</Text>
                  </div>
                  <SectionBody path={section.path} openNotices={()=>setNoticeRequest(n=>n+1)} />
                </Stack>
              }
            />
          ))}
          <Route path="*" element={<Navigate to="/" replace />} />
        </Routes>
      </AppShell.Main>
    </AppShell>
  );
}

function SectionBody({ path,openNotices }: Readonly<{ path: string;openNotices:()=>void }>) {
  const session = useSession();
  const live = useLive();
  const status = live.connection === 'disconnected' ? session.status : live.status;
  if (session.phase !== 'paired') {
    return <>
      <Alert variant="light" color="gray" title="Local service not connected" radius="md">
        Data is unavailable. No decisions, approvals, or integration status are inferred while disconnected.
      </Alert>
      <Pairing />
    </>;
  }
  if (path === '/' && status) {
    return <Stack gap="lg"><Paper withBorder p="lg"><Stack gap="sm">
      <Group justify="space-between"><Title order={2}>Local status</Title><Button size="xs" variant="default" onClick={() => void session.refresh()}>Refresh status</Button></Group>
      <SimpleGrid cols={{base:1,xs:2,lg:4}}><Text>Mode: <strong>{status.mode}</strong></Text><Text>Profile: <strong>{status.profile}</strong></Text>
      <Text>Policy: <strong>{status.policy}</strong></Text><Text>Database: <strong>{status.database}</strong></Text></SimpleGrid>
      <Text size="sm" c="dimmed">Configured posture, not live harness certification.</Text>
    </Stack></Paper><HealthWarnings status={status}/>{live.connection !== 'disconnected' && <><SummaryView/><ApprovalsView compact/><ActivityView compact/></>}</Stack>;
  }
  if (path === '/approvals') return <ApprovalsView/>;
  if (path === '/activity') return <ActivityView/>;
  if (path === '/integrations') return <IntegrationView/>;
  if (path === '/settings') return <SettingsView openNotices={openNotices}/>;
  if (path === '/statistics') return <SummaryView statistics/>;
  if (path === '/' && !status) return <Alert color="yellow" title="Live data unavailable">Waiting for verified local status. No cached posture is shown as current.</Alert>;
  return <Alert variant="light" color="gray" title="Read-only connection">The local service is connected. This detailed view is not yet available in the current preview.</Alert>;
}
