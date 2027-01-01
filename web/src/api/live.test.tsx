import { describe, expect, it } from 'vitest';
import { FrameDecoder, nextInvalidation, type FeedFrame } from './live';

const epoch = 'A'.repeat(43);
const now = '2027-01-01T12:00:00Z';
const frame = (sequence: number, changed: FeedFrame['changed'] = ['pending'], e = epoch): FeedFrame => ({ epoch: e, sequence, changed, server_now: now });
const wire = (value: unknown) => 'data: ' + JSON.stringify(value) + '\n\n';

describe('live wire protocol', () => {
  it('decodes complete frames across arbitrary chunks and multiple messages', () => {
    const parser = new FrameDecoder();
    const first = wire(frame(1));
    expect(parser.push(first.slice(0, 25))).toEqual([]);
    expect(parser.push(first.slice(25) + wire(frame(2, ['heartbeat'])))).toEqual([frame(1), frame(2, ['heartbeat'])]);
  });
  it('rejects malformed or oversized frames rather than trusting unknown categories', () => {
    expect(() => new FrameDecoder().push(wire({...frame(1), changed: ['secret']}))).toThrow();
    expect(() => new FrameDecoder().push('x'.repeat(16385))).toThrow();
    expect(() => new FrameDecoder().push(wire(frame(-1)))).toThrow();
    expect(() => new FrameDecoder().push(wire({...frame(1), server_now: 'invalid'}))).toThrow();
  });
  it('forces a full refresh on initial connection, sequence gap or epoch change', () => {
    expect(nextInvalidation(null, frame(1))).toEqual(['refresh']);
    expect(nextInvalidation(frame(1), frame(3))).toEqual(['refresh']);
    expect(nextInvalidation(frame(3), frame(1, ['pending'], 'B'.repeat(43)))).toEqual(['refresh']);
    expect(nextInvalidation(frame(1), frame(2))).toEqual(['pending']);
    expect(nextInvalidation(frame(2), frame(2))).toEqual(['refresh']);
    expect(nextInvalidation(frame(2), frame(3, ['unavailable']))).toEqual(['unavailable']);
    expect(nextInvalidation(frame(3, ['unavailable']), frame(4, ['heartbeat']))).toEqual(['heartbeat']);
  });
});
