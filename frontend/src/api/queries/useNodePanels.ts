import { keepPreviousData, useQuery, useQueryClient } from '@tanstack/react-query';

import { keys } from '@/api/queryKeys';
import type {
  ClientRefusal,
  NodePanelClientPage,
  NodePanelConflict,
  NodePanelView,
} from '@/generated/types';
import { HttpUtil } from '@/utils';

async function fetchObj<T>(path: string): Promise<T> {
  const msg = await HttpUtil.get<T>(path, undefined, { silent: true });
  if (!msg?.success) throw new Error(msg?.msg || 'request failed');
  return msg.obj as T;
}

async function fetchList<T>(path: string): Promise<T[]> {
  const obj = await fetchObj<unknown>(path);
  return Array.isArray(obj) ? (obj as T[]) : [];
}

const noPanels: NodePanelView[] = [];

// The panels that use this server as their node.
export function useNodePanels() {
  const query = useQuery({
    queryKey: keys.nodePanels.list(),
    queryFn: () => fetchList<NodePanelView>('/panel/api/nodes/panels'),
    refetchInterval: 5_000,
  });
  return {
    panels: query.data ?? noPanels,
    updatedAt: query.dataUpdatedAt,
    fetched: query.data !== undefined || query.isError,
    error: query.isLoadingError ? query.error.message : '',
    refetch: query.refetch,
  };
}

export function usePanelClients(id: number, page: number, search: string) {
  return useQuery({
    queryKey: keys.nodePanels.clients(id, page, search),
    queryFn: () => {
      const params = new URLSearchParams({
        page: String(page),
        pageSize: '10',
        search,
      });
      return fetchObj<NodePanelClientPage>(`/panel/api/nodes/panels/clients/${id}?${params}`);
    },
    placeholderData: keepPreviousData,
    refetchInterval: 10_000,
  });
}

export function usePanelConflicts(id: number) {
  return useQuery({
    queryKey: keys.nodePanels.conflicts(id),
    queryFn: () => fetchList<NodePanelConflict>(`/panel/api/nodes/panels/conflicts/${id}`),
  });
}

const noRefusals: ClientRefusal[] = [];

// The clients of this panel that one of its nodes did not add.
export function useClientRefusals() {
  const query = useQuery({
    queryKey: keys.nodePanels.refusals(),
    queryFn: () => fetchList<ClientRefusal>('/panel/api/nodes/refusals'),
    refetchInterval: 10_000,
  });
  return query.data ?? noRefusals;
}

export function useNodePanelInvalidation() {
  const queryClient = useQueryClient();
  return () =>
    Promise.all([
      queryClient.invalidateQueries({ queryKey: keys.nodePanels.root() }),
      queryClient.invalidateQueries({ queryKey: keys.nodes.root() }),
      queryClient.invalidateQueries({ queryKey: keys.clients.root() }),
    ]);
}
