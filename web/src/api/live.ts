const categories = ['refresh', 'events', 'pending', 'summary', 'status', 'heartbeat', 'unavailable'] as const;
export type Category = typeof categories[number];
export type FeedFrame = { epoch: string; sequence: number; changed: Category[]; server_now: string };

function isCategory(value: unknown): value is Category {
  return typeof value === 'string' && (categories as readonly string[]).includes(value);
}

function decodeFrame(line: string): FeedFrame {
  if (!line.startsWith('data: ')) throw new Error('Invalid live frame');
  const value: unknown = JSON.parse(line.slice(6));
  if (!value || typeof value !== 'object') throw new Error('Invalid live frame');
  const data = value as Record<string, unknown>;
  const { epoch, sequence, changed, server_now } = data;
  if (typeof epoch !== 'string' || !/^[A-Za-z0-9_-]{43}$/.test(epoch) ||
      typeof sequence !== 'number' || !Number.isSafeInteger(sequence) || sequence < 0 ||
      !Array.isArray(changed) || changed.length === 0 || changed.length > categories.length || !changed.every(isCategory) ||
      typeof server_now !== 'string' || !Number.isFinite(Date.parse(server_now))) {
    throw new Error('Invalid live frame');
  }
  return { epoch, sequence, changed, server_now };
}

// The local server emits exactly one JSON data line per frame.
export class FrameDecoder {
  private buffer = '';
  push(chunk: string): FeedFrame[] {
    this.buffer += chunk;
    const frames: FeedFrame[] = [];
    let boundary = this.buffer.indexOf('\n\n');
    while (boundary >= 0) {
      if (boundary > 16_384) throw new Error('Live frame too large');
      frames.push(decodeFrame(this.buffer.slice(0, boundary)));
      this.buffer = this.buffer.slice(boundary + 2);
      boundary = this.buffer.indexOf('\n\n');
    }
    if (this.buffer.length > 16_384) throw new Error('Live frame too large');
    return frames;
  }
}

export function nextInvalidation(previous: FeedFrame | null, frame: FeedFrame): Category[] {
  if (frame.changed.includes('unavailable')) return ['unavailable'];
  if (!previous || previous.epoch !== frame.epoch || frame.sequence !== previous.sequence + 1 ||
      frame.changed.includes('refresh')) return ['refresh'];
  return frame.changed;
}
