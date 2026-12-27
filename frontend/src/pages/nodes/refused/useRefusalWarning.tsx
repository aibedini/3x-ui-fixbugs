import { useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useQueryClient } from '@tanstack/react-query';
import { Button, notification } from 'antd';

import { keys } from '@/api/queryKeys';
import type { ClientRefusal } from '@/generated/types';
import { refusalTextKey } from '@/lib/nodePanels';
import { HttpUtil } from '@/utils';
import RefusedModal from './RefusedModal';

// A large attach reaches the node with the next sync, so one look is not enough.
const LOOK_AGAIN_MS = [0, 8_000, 15_000];

// Tells the admin at once that a node did not take what they just saved or attached.
export function useRefusalWarning() {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const [api, contextHolder] = notification.useNotification();
  const [show, setShow] = useState<ClientRefusal>();
  const turn = useRef(0);

  async function check(emails: string[]) {
    const wanted = new Set(emails.map((email) => email.toLowerCase()));
    const mine = ++turn.current;
    for (const delay of LOOK_AGAIN_MS) {
      if (delay) await new Promise((resolve) => setTimeout(resolve, delay));
      if (mine !== turn.current) return;
      const msg = await HttpUtil.get<ClientRefusal[]>('/panel/api/nodes/refusals', undefined, {
        silent: true,
      });
      const rows = (msg?.obj ?? []).filter((row) => wanted.has(row.email.toLowerCase()));
      if (rows.length === 0) continue;
      queryClient.setQueryData(keys.nodePanels.refusals(), msg.obj);
      const [first] = rows;
      const refused = new Set(rows.map((row) => row.email)).size;
      api.warning({
        key: 'client-refused',
        duration: 0,
        title: t('pages.nodes.refused.notAddedTitle'),
        description:
          emails.length === 1
            ? t(refusalTextKey(first.reason), {
                client: first.email,
                name: first.nodeName,
              })
            : t('pages.nodes.refused.bulkResult', {
                added: wanted.size - refused,
                refused,
              }),
        actions: (
          <Button type="primary" size="small" onClick={() => setShow(first)}>
            {t('pages.nodes.refused.show')}
          </Button>
        ),
      });
      return;
    }
  }

  const holder = (
    <>
      {contextHolder}
      {show && (
        <RefusedModal
          node={{ id: show.nodeId, name: show.nodeName }}
          onClose={() => setShow(undefined)}
        />
      )}
    </>
  );

  return { check, holder };
}
