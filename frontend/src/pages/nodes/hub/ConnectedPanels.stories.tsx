import { useState } from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import type { Meta, StoryObj } from '@storybook/react-vite';
import { expect, within } from 'storybook/test';

import { keys } from '@/api/queryKeys';
import type { HubLinkView } from '@/generated/types';
import ConnectedPanels from './ConnectedPanels';

const base = { createdAt: 1, clientCount: 0, onlineCount: 0, conflictCount: 0, usage: 0 };

function links(now: number): HubLinkView[] {
  return [
    {
      ...base,
      id: 1,
      name: 'z1',
      state: 'active',
      waiting: false,
      lastSeenAt: now,
      clientCount: 128,
      onlineCount: 12,
      usage: 7 * 2 ** 30,
    },
    {
      ...base,
      id: 2,
      name: 'z2',
      state: 'active',
      waiting: false,
      lastSeenAt: now - 600_000,
      clientCount: 40,
      conflictCount: 3,
    },
    { ...base, id: 3, name: 'z3', state: 'disconnected', waiting: false, lastSeenAt: now },
    { ...base, id: 4, name: 'new-panel', state: 'active', waiting: true, lastSeenAt: 0 },
  ];
}

function Fixture({ empty, rtl }: { empty?: boolean; rtl?: boolean }) {
  const [client] = useState(() => {
    const query = new QueryClient({
      defaultOptions: { queries: { staleTime: Infinity, refetchInterval: false, retry: false } },
    });
    query.setQueryDefaults(keys.hub.links(), {
      queryFn: () => (empty ? [] : links(Date.now())),
    });
    query.setQueryData(keys.hub.links(), empty ? [] : links(Date.now()));
    return query;
  });
  return (
    <QueryClientProvider client={client}>
      <div dir={rtl ? 'rtl' : 'ltr'}>
        <ConnectedPanels />
      </div>
    </QueryClientProvider>
  );
}

const meta = { title: 'Nodes/Connected Panels', component: Fixture } satisfies Meta<typeof Fixture>;
export default meta;
type Story = StoryObj<typeof meta>;

export const Panels: Story = {
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await expect(canvas.getByText('z1')).toBeVisible();
  },
};

export const Empty: Story = { args: { empty: true } };

export const RightToLeft: Story = { args: { rtl: true } };
