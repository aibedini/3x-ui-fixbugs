import { useId, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useQueryClient } from '@tanstack/react-query';
import { Form, Modal, Select, Typography } from 'antd';

import { keys } from '@/api/queryKeys';
import { HttpUtil } from '@/utils';

interface SetPanelModalProps {
  emails: string[];
  panels: { id: number; name: string; state: string }[];
  onClose: () => void;
  onDone: () => void;
}

export default function SetPanelModal({ emails, panels, onClose, onDone }: SetPanelModalProps) {
  const { t } = useTranslation();
  const uid = useId();
  const queryClient = useQueryClient();
  const [panelId, setPanelId] = useState<number>();
  const [saving, setSaving] = useState(false);

  async function save() {
    if (panelId === undefined) return;
    setSaving(true);
    try {
      const msg = await HttpUtil.post(
        '/panel/api/nodes/panels/assign',
        { emails, panelId },
        { headers: { 'Content-Type': 'application/json' } },
      );
      if (!msg?.success) return;
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: keys.clients.root() }),
        queryClient.invalidateQueries({ queryKey: keys.nodePanels.root() }),
      ]);
      onDone();
    } finally {
      setSaving(false);
    }
  }

  return (
    <Modal
      open
      title={t('pages.clients.setPanelTitle', { count: emails.length })}
      okText={t('save')}
      cancelText={t('cancel')}
      okButtonProps={{ disabled: panelId === undefined, loading: saving }}
      onOk={() => void save()}
      onCancel={onClose}
    >
      <Typography.Paragraph type="secondary">
        {t('pages.clients.setPanelHint')}
      </Typography.Paragraph>
      <Form layout="vertical">
        <Form.Item label={t('pages.clients.panel')} htmlFor={uid}>
          <Select
            id={uid}
            value={panelId}
            placeholder={t('pages.clients.panel')}
            onChange={setPanelId}
            options={[
              { value: 0, label: t('pages.clients.noPanel') },
              ...panels
                .filter((panel) => panel.state === 'active')
                .map((panel) => ({ value: panel.id, label: panel.name })),
            ]}
          />
        </Form.Item>
      </Form>
    </Modal>
  );
}
