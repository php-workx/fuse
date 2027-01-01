import { Alert, Badge, Button, Code, Group, Paper, SegmentedControl, SimpleGrid, Stack, Text, Title, useMantineColorScheme } from '@mantine/core';
import { useSession, type LocalStatus } from '../api/session';
import { useLive } from '../api/LiveProvider';

function ConfiguredBadge({state}:Readonly<{state:string}>) {
  const warning=state==='partial'||state==='invalid'||state==='disabled';
  const subduedColor=warning?'yellow':'gray';
  const color=state==='configured'?'green':subduedColor;
  return <Badge color={color} variant="light">{state}</Badge>;
}

function Capability({name,configured}:Readonly<{name:string;configured:boolean}>) {
  return <Group justify="space-between"><Text size="sm">{name}</Text><Text size="sm" c="dimmed">{configured?'Configured':'Not verified as configured'}</Text></Group>;
}

export function HealthWarnings({status}:Readonly<{status:LocalStatus}>) {
  return <Stack gap="xs">
    {status.mode==='disabled'&&<Alert title="Fuse disabled" color="yellow">The configured mediation mode is disabled.</Alert>}
    {status.mode==='dry_run'&&<Alert title="Dry-run mode" color="blue">Recorded classifications are not evidence of enforcement.</Alert>}
    {status.mode==='invalid'&&<Alert title="Mode unavailable" color="yellow">The configured mediation mode could not be verified.</Alert>}
    {status.policy==='invalid'&&<Alert title="Policy invalid" color="red">The policy could not be loaded as a valid snapshot. Review local diagnostics.</Alert>}
    {status.policy==='last_known_good'&&<Alert title="Last-known-good policy" color="yellow">Fuse is using the retained policy snapshot rather than the primary policy.</Alert>}
    {status.database==='missing'&&<Alert title="Database not initialized" color="blue">No observations are recorded. The console does not create local state.</Alert>}
    {['incompatible','unavailable'].includes(status.database)&&<Alert title="Database unavailable" color="red">Review the installed version and local state using fuse doctor.</Alert>}
    {status.secret==='unavailable'&&<Alert title="Approval verification unavailable" color="red">Pending requests cannot be verified. No web response is available.</Alert>}
  </Stack>;
}

export function HealthView({status}:Readonly<{status:LocalStatus|undefined}>) {
  if(!status)return <Alert color="yellow" title="Integration health unavailable">Awaiting a current local status snapshot.</Alert>;
  const {claude,codex,mcp}=status.integrations;
  const claudeReadable=['configured','partial','unconfigured'].includes(claude.state);
  return <Stack>
    <Alert title="Live delivery not certified" color="blue">These checks inspect static configuration at the local console launch context. They do not execute a harness, verify actual delivery, or establish complete coverage. Project-specific overrides can change the result.</Alert>
    <HealthWarnings status={status}/>
    <Paper p="md" withBorder><Stack>
      <Title order={2}>Local health</Title><SimpleGrid cols={{base:1,sm:2,lg:4}}>
        <Text>Mode: <strong>{status.mode}</strong></Text><Text>Profile: <strong>{status.profile}</strong></Text>
        <Text>Policy: <strong>{status.policy}</strong></Text><Text>Database: <strong>{status.database}</strong></Text>
        <Text>Approval verifier: <strong>{status.secret}</strong></Text>
      </SimpleGrid>
    </Stack></Paper>
    <SimpleGrid cols={{base:1,lg:2}}>
      <Paper withBorder p="md"><Stack gap="sm">
        <Group justify="space-between"><Title order={3}>Claude Code</Title><ConfiguredBadge state={claude.state}/></Group>
        {claudeReadable?<><Capability name="Bash hook" configured={claude.bash}/><Capability name="MCP hook" configured={claude.mcp}/>
          <Group justify="space-between"><Text size="sm">Native file hooks</Text><Text size="sm">{claude.native_files} of 4</Text></Group>
          <Capability name="Skill shell hook" configured={claude.skill_shell}/><Capability name="Native search hook" configured={claude.native_search}/>
          <Capability name="Host failure blocking" configured={claude.failure_blocking}/></>:
          <Text c="dimmed" size="sm">No verified static hook inventory is available.</Text>}
        <Text size="xs" c="dimmed">Host support, hook delivery and nested Code Mode coverage are unverified.</Text>
      </Stack></Paper>
      <Paper withBorder p="md"><Stack gap="sm">
        <Group justify="space-between"><Title order={3}>Codex</Title><ConfiguredBadge state={codex.state}/></Group>
        <Text>Mode: <strong>{codex.mode}</strong></Text>
        <Text size="sm" c="dimmed">Native Bash hook or explicit shell MCP fallback; host trust and full native/MCP coverage remain unverified.</Text>
      </Stack></Paper>
      <Paper withBorder p="md"><Stack gap="sm">
        <Group justify="space-between"><Title order={3}>MCP proxy</Title><ConfiguredBadge state={mcp.state}/></Group>
        {['configured','unconfigured'].includes(mcp.state)&&<Text>{mcp.proxy_count} configured proxies</Text>}
        <Text size="sm" c="dimmed">The configuration count does not prove that downstream tools are mediated or reachable.</Text>
      </Stack></Paper>
      <Paper withBorder p="md"><Stack gap="sm">
        <Title order={3}>Other harnesses</Title>
        <Text size="sm">OpenCode · Pi · Antigravity</Text>
        <Badge color="gray" variant="light">Dedicated adapters planned</Badge>
        <Text size="sm" c="dimmed">No native integration certification in this version.</Text>
      </Stack></Paper>
    </SimpleGrid>
    <Paper p="md" withBorder><Stack gap="xs"><Title order={3}>Local diagnostics</Title>
      <Text size="sm">For detailed checks and local setup guidance, run:</Text><Code block>fuse doctor --security</Code>
      <Text size="xs" c="dimmed">The web console does not execute this command or change configuration.</Text>
    </Stack></Paper>
  </Stack>;
}

export function IntegrationView() {
  const live=useLive();
  return <HealthView status={live.connection==='live'?live.status:undefined}/>;
}

export function Appearance({openNotices}:Readonly<{openNotices:()=>void}>) {
  const {colorScheme,setColorScheme}=useMantineColorScheme();
  return <Stack>
    <Paper p="md" withBorder><Stack>
      <Title order={2}>Appearance</Title><Text size="sm" c="dimmed">A local preference for this browser origin.</Text>
      <SegmentedControl aria-label="Color scheme" value={colorScheme} data={[{label:'Dark',value:'dark'},{label:'Light',value:'light'},{label:'System',value:'auto'}]}
        onChange={value=>{if(value==='dark'||value==='light'||value==='auto')setColorScheme(value);}}/>
    </Stack></Paper>
    <Paper p="md" withBorder><Stack><Title order={2}>Notifications</Title>
      <Text size="sm">In-console notices are active while connected. Browser notifications require your permission, operate only while the console is open, and never approve a request.</Text>
      <Button variant="default" onClick={openNotices}>Manage notifications</Button>
    </Stack></Paper>
  </Stack>;
}

export function SettingsView({openNotices}:Readonly<{openNotices:()=>void}>) {
  const session=useSession();
  return <Stack><Appearance openNotices={openNotices}/>
    <Paper p="md" withBorder><Stack>
      <Title order={2}>Local session</Title>
      {session.view&&<><Text size="sm">Idle expiry: {new Date(session.view.idle_expires_at).toLocaleString()}</Text>
        <Text size="sm">Absolute expiry: {new Date(session.view.expires_at).toLocaleString()}</Text></>}
      <Text size="sm">Pairing codes are issued only in the terminal. Press Enter there for a fresh single-use code.</Text>
      <Button variant="default" onClick={()=>void session.logout()}>Log out of local session</Button>
    </Stack></Paper>
    <Paper p="md" withBorder><Stack>
      <Title order={2}>Privacy and access</Title>
      <Text size="sm">IPv4 loopback only. No account, telemetry, external assets or remote access. The temporary bearer stays in session storage or memory; revealed details are not stored. Only the appearance preference is persisted locally.</Text>
      <Text size="sm">Closing this console does not stop or weaken Fuse. The foreground server can be stopped with Ctrl-C in the terminal.</Text>
      <Text size="sm">To prevent browser approval and revocation, restart in read-only mode:</Text>
      <Code block>fuse web --no-open --read-only</Code>
      <Text size="sm" c="dimmed">Policy, integration configuration and decision models remain managed outside this browser.</Text>
    </Stack></Paper>
  </Stack>;
}
