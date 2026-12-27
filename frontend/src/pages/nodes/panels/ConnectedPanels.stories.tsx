import { useState } from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import type { Meta, StoryObj } from '@storybook/react-vite';
import { MemoryRouter } from 'react-router';
import { expect, within } from 'storybook/test';

import { keys } from '@/api/queryKeys';
import type { NodePanelView } from '@/generated/types';
import ConnectedPanels from './ConnectedPanels';

const base = {
  createdAt: 1,
  clientCount: 0,
  exclusiveCount: 0,
  onlineCount: 0,
  conflictCount: 0,
  usage: 0,
};

function panels(now: number): NodePanelView[] {
  return [
    {
      ...base,
      id: 1,
      name: 'z1',
      address: '192.0.2.10',
      state: 'active',
      lastSeenAt: now,
      clientCount: 128,
      exclusiveCount: 120,
      onlineCount: 12,
      usage: 7 * 2 ** 30,
    },
    {
      ...base,
      id: 2,
      name: 'z2',
      address: '192.0.2.11',
      state: 'active',
      lastSeenAt: now - 600_000,
      clientCount: 40,
      conflictCount: 3,
    },
    {
      ...base,
      id: 3,
      name: 'z3',
      address: '192.0.2.12',
      state: 'disconnected',
      lastSeenAt: now,
    },
  ];
}

function Fixture({ empty, rtl }: { empty?: boolean; rtl?: boolean }) {
  const [client] = useState(() => {
    const query = new QueryClient({
      defaultOptions: {
        queries: { staleTime: Infinity, refetchInterval: false, retry: false },
      },
    });
    const rows = () => (empty ? [] : panels(Date.now()));
    query.setQueryDefaults(keys.nodePanels.list(), { queryFn: rows });
    query.setQueryData(keys.nodePanels.list(), rows());
    return query;
  });
  return (
    <QueryClientProvider client={client}>
      <MemoryRouter>
        <div dir={rtl ? 'rtl' : 'ltr'}>
          <ConnectedPanels />
        </div>
      </MemoryRouter>
    </QueryClientProvider>
  );
}

const meta = {
  title: 'Nodes/Connected Panels',
  component: Fixture,
} satisfies Meta<typeof Fixture>;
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
