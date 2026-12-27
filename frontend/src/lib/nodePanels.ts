import type { NodePanelView } from '@/generated/types';

// A panel polls every few seconds; two silent minutes means it is not there.
const OFFLINE_AFTER_MS = 2 * 60 * 1000;

export type PanelStatus = 'online' | 'offline' | 'disconnected';

export function panelStatus(
  panel: Pick<NodePanelView, 'state' | 'lastSeenAt'>,
  now: number,
): PanelStatus {
  if (panel.state === 'disconnected') return 'disconnected';
  return now - panel.lastSeenAt > OFFLINE_AFTER_MS ? 'offline' : 'online';
}

export const PANEL_STATUS_BADGE: Record<PanelStatus, 'success' | 'warning' | 'default'> = {
  online: 'success',
  offline: 'warning',
  disconnected: 'default',
};

// Why this server did not add a connected panel's client.
export function conflictReasonKey(reason: string): string {
  switch (reason) {
    case 'name_used_on_node':
      return 'pages.nodes.panels.reasonOnNode';
    case 'address_in_use':
      return 'pages.nodes.panels.reasonAddress';
    default:
      return 'pages.nodes.panels.reasonByPanel';
  }
}

// What the admin of this panel is told about a client its node did not add.
export function refusalTextKey(reason: string): string {
  switch (reason) {
    case 'name_used_on_node':
      return 'pages.nodes.refused.savedOnNode';
    case 'address_in_use':
      return 'pages.nodes.refused.savedAddress';
    default:
      return 'pages.nodes.refused.savedByPanel';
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
