import { Alert, AppShell, Badge, Burger, Group, Paper, Stack, Text, Title } from '@mantine/core';
import { useDisclosure } from '@mantine/hooks';
import { NavLink, Navigate, Route, Routes } from 'react-router-dom';
import styles from './App.module.css';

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

  return (
    <AppShell
      layout="alt"
      header={{ height: 64 }}
      navbar={{ width: 224, breakpoint: 'sm', collapsed: { mobile: !navigationOpened } }}
      padding="lg"
      classNames={{ header: styles.header, navbar: styles.navbar, main: styles.main }}
    >
      <AppShell.Header>
        <Group justify="space-between" className={styles.topbar}>
          <Group>
            <Burger hiddenFrom="sm" opened={navigationOpened} onClick={toggle}
              aria-label="Toggle navigation" aria-expanded={navigationOpened} size="sm" />
            <Text fw={700} className={styles.brand}>fuse<span>.</span></Text>
            <Text size="sm" c="dimmed" visibleFrom="sm">Local console</Text>
          </Group>
          <Badge color="gray" variant="light" radius="sm">Read-only</Badge>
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
              </NavLink>
            ))}
          </nav>
          <Paper withBorder p="sm" radius="md" className={styles.connection}>
            <Text size="sm" fw={600}>Private by design</Text>
            <Text size="xs" c="dimmed">No local service connected</Text>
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
                  <Alert variant="light" color="gray" title="Local service not connected" radius="md">
                    Data is unavailable. No decisions, approvals, or integration status are inferred while disconnected.
                  </Alert>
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
