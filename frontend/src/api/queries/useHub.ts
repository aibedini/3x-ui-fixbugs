import { useQuery, useQueryClient } from '@tanstack/react-query';

import { keys } from '@/api/queryKeys';
import type { HubLinkView, HubRefusal } from '@/generated/types';
import { HttpUtil } from '@/utils';

async function fetchList<T>(path: string): Promise<T[]> {
  const msg = await HttpUtil.get<T[]>(path, undefined, { silent: true });
  if (!msg?.success) throw new Error(msg?.msg || 'request failed');
  return Array.isArray(msg.obj) ? msg.obj : [];
}

export function useHubLinks() {
  const query = useQuery({
    queryKey: keys.hub.links(),
    queryFn: () => fetchList<HubLinkView>('/panel/api/hub/links'),
    refetchInterval: 5_000,
  });
  return {
    links: query.data ?? [],
    updatedAt: query.dataUpdatedAt,
    fetched: query.data !== undefined || query.isError,
    error: query.isLoadingError ? query.error.message : '',
    refetch: query.refetch,
  };
}

const noRefusals: HubRefusal[] = [];

// The clients of this panel that a hub did not accept.
export function useHubRefusals() {
  const query = useQuery({
    queryKey: keys.hub.refusals(),
    queryFn: () => fetchList<HubRefusal>('/panel/api/nodes/hub/refusals'),
    refetchInterval: 10_000,
  });
  return query.data ?? noRefusals;
}

export function useHubInvalidation() {
  const queryClient = useQueryClient();
  return () =>
    Promise.all([
      queryClient.invalidateQueries({ queryKey: keys.hub.root() }),
      queryClient.invalidateQueries({ queryKey: keys.nodes.root() }),
    ]);
}
