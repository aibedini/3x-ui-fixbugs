import type { HubLinkView } from '@/generated/types';

const CODE_PREFIX = '3xhub1.';
const OFFLINE_AFTER_MS = 2 * 60 * 1000;

// Reads where a connection code leads, so a mistyped paste is caught before any request.
export function parseHubCode(code: string): { url: string; host: string } | null {
  const text = code.trim();
  if (!text.startsWith(CODE_PREFIX)) return null;
  try {
    const base64 = text.slice(CODE_PREFIX.length).replace(/-/g, '+').replace(/_/g, '/');
    const bytes = Uint8Array.from(atob(base64), (c) => c.charCodeAt(0));
    const value = JSON.parse(new TextDecoder().decode(bytes)) as { url?: unknown; token?: unknown };
    if (typeof value.url !== 'string' || typeof value.token !== 'string' || !value.token)
      return null;
    const url = new URL(value.url);
    if (url.protocol !== 'http:' && url.protocol !== 'https:') return null;
    return { url: value.url, host: url.host };
  } catch {
    return null;
  }
}

export type HubLinkStatus = 'connected' | 'waiting' | 'offline' | 'disconnected' | 'left';

export function hubLinkStatus(
  link: Pick<HubLinkView, 'state' | 'waiting' | 'lastSeenAt'>,
  now: number,
): HubLinkStatus {
  if (link.state === 'disconnected') return 'disconnected';
  if (link.state === 'left') return 'left';
  if (link.waiting) return 'waiting';
  return now - link.lastSeenAt > OFFLINE_AFTER_MS ? 'offline' : 'connected';
}

export const HUB_STATUS_BADGE: Record<
  HubLinkStatus,
  'success' | 'processing' | 'warning' | 'default'
> = {
  connected: 'success',
  waiting: 'processing',
  offline: 'warning',
  disconnected: 'default',
  left: 'default',
};

// The translation key that says why the hub refused a name.
export function hubReasonKey(reason: string): string {
  switch (reason) {
    case 'name_used_on_hub':
      return 'pages.nodes.hub.reasonOnHub';
    case 'address_in_use':
      return 'pages.nodes.hub.reasonAddress';
    default:
      return 'pages.nodes.hub.reasonByPanel';
  }
}

export function relativeSince(time: number, now: number, language: string): string {
  const format = new Intl.RelativeTimeFormat(language, { numeric: 'auto' });
  const seconds = Math.max(0, Math.round((now - time) / 1000));
  if (seconds < 60) return format.format(-seconds, 'second');
  if (seconds < 3600) return format.format(-Math.floor(seconds / 60), 'minute');
  if (seconds < 86400) return format.format(-Math.floor(seconds / 3600), 'hour');
  return format.format(-Math.floor(seconds / 86400), 'day');
}
