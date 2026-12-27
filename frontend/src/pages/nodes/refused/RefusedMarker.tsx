import { useTranslation } from 'react-i18next';
import { Button, Tooltip } from 'antd';
import { WarningOutlined } from '@ant-design/icons';

import type { ClientRefusal } from '@/generated/types';
import { refusalTextKey } from '@/lib/nodePanels';

// The warning beside a client a node did not accept; reachable by keyboard and touch.
export default function RefusedMarker({ refusal }: { refusal?: ClientRefusal }) {
  const { t } = useTranslation();
  if (!refusal) return null;
  return (
    <Tooltip
      trigger={['hover', 'focus', 'click']}
      title={t(refusalTextKey(refusal.reason), {
        client: refusal.email,
        name: refusal.nodeName,
      })}
    >
      <Button
        type="text"
        size="small"
        aria-label={t('pages.nodes.refused.notAddedTitle')}
        icon={<WarningOutlined aria-hidden style={{ color: 'var(--ant-color-warning)' }} />}
        onClick={(event) => event.stopPropagation()}
      />
    </Tooltip>
  );
}
