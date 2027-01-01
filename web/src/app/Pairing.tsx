import { Alert, Button, Group, Paper, PasswordInput, Stack, Text } from '@mantine/core';
import { useState } from 'react';
import type { FormEvent } from 'react';
import { useSession } from '../api/session';

export function Pairing() {
  const session = useSession();
  const [code, setCode] = useState('');
  if (session.phase === 'paired') return null;
  const submit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const input = code; setCode(''); void session.pair(input);
  };
  return <Paper withBorder p="lg" radius="md">
    <Stack gap="md">
      <Text fw={700}>Pair with Fuse</Text>
      <Text size="sm" c="dimmed">Copy the one-time pairing code from your local Fuse terminal. Codes expire in two minutes; press Enter in the terminal for a new code.</Text>
      {session.error && <Alert color="orange" role="alert">{session.error}</Alert>}
      {session.phase === 'offline' ? <Group><Button onClick={() => void session.refresh()}>Reconnect</Button><Button variant="default" onClick={() => void session.logout()}>Clear session</Button></Group> :
        <form onSubmit={submit} autoComplete="off">
          <Stack gap="sm">
            <PasswordInput label="Pairing code" value={code} onChange={(event) => setCode(event.currentTarget.value)} autoComplete="off" maxLength={128} disabled={session.phase === 'checking'} />
            <Button type="submit" disabled={code.trim().length === 0 || session.phase === 'checking'} loading={session.phase === 'checking'}>Connect</Button>
          </Stack>
        </form>}
    </Stack>
  </Paper>;
}
