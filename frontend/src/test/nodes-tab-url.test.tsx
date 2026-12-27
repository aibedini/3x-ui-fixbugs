import { screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { Link, MemoryRouter } from 'react-router';
import { expect, it, vi } from 'vitest';

import { HttpUtil, Msg } from '@/utils';
import NodesPage from '@/pages/nodes/NodesPage';
import { renderWithProviders } from './test-utils';

vi.mock('@/layouts/AppSidebar', () => ({ default: () => <Link to="/nodes">menu</Link> }));

it('returns to the first tab when the menu links to the page without a hash', async () => {
  const counts = {
    inboundCount: 0,
    clientCount: 0,
    activeCount: 0,
    disabledCount: 0,
    depletedCount: 0,
    onlineCount: 0,
  };
  vi.spyOn(HttpUtil, 'get').mockImplementation(async (path) =>
    path === '/panel/api/nodes/overview'
      ? new Msg(true, '', { nodes: [], master: { counts }, fleet: counts })
      : new Msg(true, '', []),
  );
  renderWithProviders(
    <MemoryRouter initialEntries={['/nodes#panels']}>
      <NodesPage />
    </MemoryRouter>,
  );
  const [nodes, panels] = await screen.findAllByRole('tab');
  expect(panels.getAttribute('aria-selected')).toBe('true');
  await userEvent.click(screen.getByText('menu'));
  expect(nodes.getAttribute('aria-selected')).toBe('true');
});
