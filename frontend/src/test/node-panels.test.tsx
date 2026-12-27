import { fireEvent, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { MemoryRouter } from 'react-router';

import ConnectedPanels from '@/pages/nodes/panels/ConnectedPanels';
import RefusedModal from '@/pages/nodes/refused/RefusedModal';
import SetPanelModal from '@/pages/clients/SetPanelModal';
import { HttpUtil, Msg } from '@/utils';
import { renderWithProviders } from './test-utils';

const panel = {
  id: 3,
  name: 'z1',
  address: '192.0.2.10',
  state: 'active',
  lastSeenAt: Date.now(),
  createdAt: 1,
  clientCount: 128,
  exclusiveCount: 120,
  onlineCount: 4,
  conflictCount: 0,
  usage: 0,
};

const refusal = {
  nodeId: 7,
  nodeName: 'node-1',
  email: 'ali',
  reason: 'name_used_by_panel',
  seenAt: 1,
  suggestion: 'ali-2',
};

function answer(byPath: Record<string, unknown>) {
  return vi.spyOn(HttpUtil, 'get').mockImplementation(async (path: string) => {
    const key = path.split('?')[0]!;
    return new Msg(true, '', byPath[key] ?? []) as never;
  });
}

const renderPanels = () =>
  renderWithProviders(
    <MemoryRouter>
      <ConnectedPanels />
    </MemoryRouter>,
  );

afterEach(() => vi.restoreAllMocks());

describe('connected panels', () => {
  it('explains how to connect one when there is none', async () => {
    answer({});
    renderPanels();
    expect(await screen.findByText('Create an API token here.')).toBeTruthy();
  });

  it('asks before switching a panel off and says how many clients go', async () => {
    answer({ '/panel/api/nodes/panels': [panel] });
    const post = vi
      .spyOn(HttpUtil, 'post')
      .mockResolvedValue(new Msg(true, '', { removed: 120 }) as never);
    renderPanels();

    fireEvent.click(await screen.findByRole('switch', { name: 'Enabled · z1' }));
    expect(await screen.findByText(/^120 clients are removed/)).toBeTruthy();
    expect(post).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole('button', { name: 'Switch off' }));
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/panel/api/nodes/panels/setEnable/3',
        { enable: false },
        expect.anything(),
      ),
    );
  });

  it('switches a panel on without asking and offers removal only while it is off', async () => {
    answer({
      '/panel/api/nodes/panels': [{ ...panel, state: 'disconnected' }],
    });
    const post = vi.spyOn(HttpUtil, 'post').mockResolvedValue(new Msg(true) as never);
    renderPanels();

    expect(await screen.findByRole('button', { name: 'Delete' })).toBeTruthy();
    fireEvent.click(screen.getByRole('switch', { name: 'Enabled · z1' }));
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/panel/api/nodes/panels/setEnable/3',
        { enable: true },
        expect.anything(),
      ),
    );
  });

  it('loads a panel’s clients only when its row is opened', async () => {
    const get = answer({
      '/panel/api/nodes/panels': [panel],
      '/panel/api/nodes/panels/clients/3': {
        total: 1,
        items: [
          {
            email: 'alice',
            enable: true,
            inbounds: ['in'],
            usage: 0,
            lastOnline: 0,
            online: false,
          },
        ],
      },
    });
    renderPanels();

    const expand = await screen.findByRole('button', { name: 'Expand row' });
    expect(get.mock.calls.some(([path]) => path.includes('/clients/'))).toBe(false);
    fireEvent.click(expand);
    expect(await screen.findByText('alice')).toBeTruthy();
  });

  it('will not save a name another panel already has', async () => {
    answer({
      '/panel/api/nodes/panels': [panel, { ...panel, id: 4, name: 'z2' }],
    });
    renderPanels();

    fireEvent.click((await screen.findAllByRole('button', { name: 'Rename' }))[0]!);
    fireEvent.change(await screen.findByRole('textbox', { name: 'Panel name' }), {
      target: { value: 'Z2' },
    });
    expect(screen.getByRole('alert').textContent).toContain('already has this name');
    expect(screen.getByRole('button', { name: 'Save' })).toHaveProperty('disabled', true);
  });
});

describe('setting a client’s panel', () => {
  it('offers only panels that are on, and sends the choice', async () => {
    const post = vi.spyOn(HttpUtil, 'post').mockResolvedValue(new Msg(true) as never);
    const done = vi.fn();
    renderWithProviders(
      <SetPanelModal
        emails={['alice']}
        panels={[
          { id: 1, name: 'z1', state: 'active' },
          { id: 2, name: 'z2', state: 'disconnected' },
        ]}
        onClose={() => {}}
        onDone={done}
      />,
    );

    fireEvent.mouseDown(screen.getByRole('combobox', { name: 'Panel' }));
    expect(await screen.findByTitle('z1')).toBeTruthy();
    expect(screen.queryByTitle('z2')).toBeNull();
    fireEvent.click(screen.getByTitle('z1'));
    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(done).toHaveBeenCalled());
    expect(post).toHaveBeenCalledWith(
      '/panel/api/nodes/panels/assign',
      { emails: ['alice'], panelId: 1 },
      expect.anything(),
    );
  });
});

describe('refused clients', () => {
  it('renames with the suggested name, or the one typed', async () => {
    answer({
      '/panel/api/nodes/refusals': [refusal, { ...refusal, nodeId: 8, email: 'eve' }],
    });
    const post = vi.spyOn(HttpUtil, 'post').mockResolvedValue(new Msg(true) as never);
    renderWithProviders(<RefusedModal node={{ id: 7, name: 'node-1' }} onClose={() => {}} />);

    const input = await screen.findByLabelText('New name for ali');
    expect((input as HTMLInputElement).value).toBe('ali-2');
    expect(screen.queryByText('eve')).toBeNull();

    fireEvent.change(input, { target: { value: 'ali-home' } });
    fireEvent.click(screen.getByRole('button', { name: 'Rename and add' }));
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/panel/api/nodes/refusals/rename',
        { nodeId: 7, items: [{ email: 'ali', newEmail: 'ali-home' }] },
        expect.anything(),
      ),
    );
  });

  it('asks for a new address, not a new name, when the address is taken', async () => {
    answer({
      '/panel/api/nodes/refusals': [{ ...refusal, reason: 'address_in_use' }],
    });
    renderWithProviders(<RefusedModal node={{ id: 7, name: 'node-1' }} onClose={() => {}} />);

    expect(await screen.findByText(/Change its address/)).toBeTruthy();
    expect(screen.queryByLabelText('New name for ali')).toBeNull();
  });
});
