import { describe, expect, it } from 'vitest';

import { hubLinkStatus, hubReasonKey, parseHubCode, relativeSince } from '@/lib/hub';

const encode = (value: unknown) =>
  '3xhub1.' + Buffer.from(JSON.stringify(value)).toString('base64url');

describe('parseHubCode', () => {
  it('reads where a code leads, ignoring surrounding space', () => {
    const code = encode({ url: 'https://hub.example.com:2053/base/', token: 'secret' });
    expect(parseHubCode(`  ${code}\n`)).toEqual({
      url: 'https://hub.example.com:2053/base/',
      host: 'hub.example.com:2053',
    });
  });

  it.each([
    ['nothing', ''],
    ['a plain token', 'secret'],
    ['garbage after the prefix', '3xhub1.%%%'],
    ['no token', encode({ url: 'https://hub.example.com/' })],
    ['a non-web address', encode({ url: 'ftp://hub.example.com/', token: 't' })],
  ])('rejects %s', (_name, code) => {
    expect(parseHubCode(code)).toBeNull();
  });
});

describe('hubLinkStatus', () => {
  const now = 1_000_000_000;
  const link = { state: 'active', waiting: false, lastSeenAt: now - 1000 };

  it.each([
    ['connected', {}],
    ['offline', { lastSeenAt: now - 121_000 }],
    ['waiting', { waiting: true, lastSeenAt: 0 }],
    ['disconnected', { state: 'disconnected', waiting: true }],
    ['left', { state: 'left' }],
  ])('is %s', (status, change) => {
    expect(hubLinkStatus({ ...link, ...change }, now)).toBe(status);
  });
});

it('says why a name was refused', () => {
  expect(hubReasonKey('name_used_on_hub')).toBe('pages.nodes.hub.reasonOnHub');
  expect(hubReasonKey('name_used_by_panel')).toBe('pages.nodes.hub.reasonByPanel');
  expect(hubReasonKey('address_in_use')).toBe('pages.nodes.hub.reasonAddress');
});

it('tells how long ago a panel was seen', () => {
  expect(relativeSince(0, 3 * 60_000, 'en-US')).toBe('3 minutes ago');
  expect(relativeSince(0, 2 * 3_600_000, 'en-US')).toBe('2 hours ago');
});
