import { MantineProvider } from '@mantine/core';
import { render, screen, fireEvent } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { decodeEventPage, decodeReveal } from '../api/events';
import { EventTable, ReviewText } from './Activity';

const fixture = {id: 42, timestamp:'2027-01-01T10:00:00Z', decision:'SAFE', structural_decision:'CAUTION',
 effective_decision:'APPROVAL', source:'hook', agent:'claude', profile:'strict',mode:'unknown',observed_response:'unknown',
 analysis_status:'incomplete', policy_state:'primary', minimum_decision:'APPROVAL', analysis_reason_codes:['dynamic_target'],
 analysis_subcommands:1,analysis_inputs:2,command:'PRIVATE_FIXTURE',cwd:'/private'};
it('preserves metadata only and rejects duplicate or out of order IDs',()=>{
  const page=decodeEventPage({events:[fixture],next_before:42});
  expect(page.events[0]).not.toHaveProperty('command');
  expect(page.events[0]).not.toHaveProperty('cwd');
  expect(()=>decodeEventPage({events:[fixture,fixture]})).toThrow();
  expect(()=>decodeEventPage({events:[fixture],next_before:900})).toThrow();
});
it('renders effective policy independently of structural classification and selects metadata by ID',()=>{
  const page=decodeEventPage({events:[fixture]});
  const select=vi.fn();
  render(<MantineProvider env="test"><EventTable events={page.events} onSelect={select}/></MantineProvider>);
  expect(screen.getByText('APPROVAL')).toBeVisible();
  expect(screen.getByText('CAUTION')).toBeVisible();
  expect(screen.queryByText('PRIVATE_FIXTURE')).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole('button',{name:'Inspect event 42'}));
  expect(select).toHaveBeenCalledWith(42);
});
it('renders explicit reveal as inert plain text and shows incomplete warning',()=>{
  const text=decodeReveal({command:'<script>alert(1)</script>',reason:'Fixture',cwd:'/tmp',workspace:'',complete:false});
  const {container}=render(<MantineProvider env="test"><ReviewText text={text}/></MantineProvider>);
  expect(screen.getByText('<script>alert(1)</script>')).toBeVisible();
  expect(container.querySelector('script')).toBeNull();
  expect(screen.getByText('Incomplete display')).toBeVisible();
});
