import { useTranslation } from 'react-i18next';
import { List, Modal, Typography } from 'antd';

import { usePanelConflicts } from '@/api/queries/useNodePanels';
import type { NodePanelView } from '@/generated/types';
import { conflictReasonKey } from '@/lib/nodePanels';

interface NotAddedModalProps {
  panel: NodePanelView;
  onClose: () => void;
}

export default function NotAddedModal({ panel, onClose }: NotAddedModalProps) {
  const { t } = useTranslation();
  const { data = [], isPending } = usePanelConflicts(panel.id);
  return (
    <Modal
      open
      title={t('pages.nodes.panels.notAddedTitle', { name: panel.name })}
      footer={null}
      onCancel={onClose}
    >
      <Typography.Paragraph type="secondary">
        {t('pages.nodes.panels.notAddedIntro', { name: panel.name })}
      </Typography.Paragraph>
      <List
        size="small"
        loading={isPending}
        dataSource={data}
        renderItem={(row) => (
          <List.Item key={row.email}>
            <List.Item.Meta
              title={<bdi>{row.email}</bdi>}
              description={t(conflictReasonKey(row.reason))}
            />
          </List.Item>
        )}
      />
    </Modal>
  );
}
