import { fireEvent, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import ConnectedPanels from '@/pages/nodes/hub/ConnectedPanels';
import ConnectHubModal from '@/pages/nodes/hub/ConnectHubModal';
import HubRefusedModal from '@/pages/nodes/hub/HubRefusedModal';
import { HttpUtil, Msg } from '@/utils';
import { renderWithProviders } from './test-utils';

const link = {
  id: 3,
  name: 'z1',
  state: 'active',
  waiting: false,
  lastSeenAt: Date.now(),
  createdAt: 1,
  clientCount: 128,
  onlineCount: 4,
  conflictCount: 0,
  usage: 0,
};

const refusal = {
  nodeId: 7,
  nodeName: 'hub-1',
  email: 'ali',
  reason: 'name_used_by_panel',
  seenAt: 1,
  suggestion: 'ali-z2',
};

function answer(byPath: Record<string, unknown>) {
  return vi
    .spyOn(HttpUtil, 'get')
    .mockImplementation(async (path: string) => new Msg(true, '', byPath[path] ?? []) as never);
}

afterEach(() => vi.restoreAllMocks());

describe('connected panels', () => {
  it('explains the three steps when no panel is connected', async () => {
    answer({});
    renderWithProviders(<ConnectedPanels />);
    expect(await screen.findByText('Create a code here')).toBeTruthy();
    expect(screen.getByRole('button', { name: /Connect a panel/ })).toBeTruthy();
  });

  it('asks before disconnecting and says how many clients go', async () => {
    answer({ '/panel/api/hub/links': [link] });
    const post = vi
      .spyOn(HttpUtil, 'post')
      .mockResolvedValue(new Msg(true, '', { removed: 128 }) as never);
    renderWithProviders(<ConnectedPanels />);

    fireEvent.click(await screen.findByRole('button', { name: 'Disconnect' }));
    expect(await screen.findByText(/Its 128 clients are removed/)).toBeTruthy();
    expect(post).not.toHaveBeenCalled();

    const confirm = screen.getAllByRole('button', { name: 'Disconnect' }).at(-1)!;
    fireEvent.click(confirm);
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith('/panel/api/hub/links/disconnect/3', undefined),
    );
  });
});

describe('connect to a hub', () => {
  it('does not send a code that is not one', () => {
    const post = vi.spyOn(HttpUtil, 'post');
    renderWithProviders(<ConnectHubModal open onClose={() => {}} />);
    fireEvent.change(screen.getByLabelText(/Connection code/), {
      target: { value: 'nonsense' },
    });
    expect(screen.getByText('This is not a connection code.')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Test code' })).toHaveProperty('disabled', true);
    expect(post).not.toHaveBeenCalled();
  });
});

describe('refused clients', () => {
  it('renames with the suggested name, or the one typed', async () => {
    answer({
      '/panel/api/nodes/hub/refusals': [refusal, { ...refusal, nodeId: 8, email: 'eve' }],
    });
    const post = vi.spyOn(HttpUtil, 'post').mockResolvedValue(new Msg(true) as never);
    renderWithProviders(<HubRefusedModal node={{ id: 7, name: 'hub-1' }} onClose={() => {}} />);

    const input = await screen.findByLabelText('New name for ali');
    expect((input as HTMLInputElement).value).toBe('ali-z2');
    expect(screen.queryByText('eve')).toBeNull();
    expect(screen.getByText(/subscription link, quota and used traffic stay/)).toBeTruthy();

    fireEvent.change(input, { target: { value: 'ali-home' } });
    fireEvent.click(screen.getByRole('button', { name: 'Rename and add' }));
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/panel/api/nodes/hub/rename',
        { nodeId: 7, items: [{ email: 'ali', newEmail: 'ali-home' }] },
        expect.anything(),
      ),
    );
  });

  it('asks for a new address, not a new name, when the address is taken', async () => {
    answer({
      '/panel/api/nodes/hub/refusals': [{ ...refusal, reason: 'address_in_use' }],
    });
    renderWithProviders(<HubRefusedModal node={{ id: 7, name: 'hub-1' }} onClose={() => {}} />);

    expect(await screen.findByText(/Change its address/)).toBeTruthy();
    expect(screen.queryByLabelText('New name for ali')).toBeNull();
    expect(screen.getByRole('button', { name: 'Rename all' })).toHaveProperty('disabled', true);
  });
});
