import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Alert, Button, Flex, Input, List, Modal, Typography, message } from 'antd';

import { useHubInvalidation, useHubRefusals } from '@/api/queries/useHub';
import { hubReasonKey } from '@/lib/hub';
import { HttpUtil } from '@/utils';

const JSON_HEADERS = { headers: { 'Content-Type': 'application/json' } };

interface HubRefusedModalProps {
  node: { id: number; name?: string };
  onClose: () => void;
}

export default function HubRefusedModal({ node, onClose }: HubRefusedModalProps) {
  const { t } = useTranslation();
  const invalidate = useHubInvalidation();
  const [messageApi, contextHolder] = message.useMessage();
  const rows = useHubRefusals().filter((row) => row.nodeId === node.id);
  // A new name does not free a tunnel address, so those clients are not renamed here.
  const renamable = rows.filter((row) => row.reason !== 'address_in_use');
  const [edited, setEdited] = useState<Record<string, string>>({});
  const [busy, setBusy] = useState('');

  const valueOf = (email: string, suggestion: string) => edited[email] ?? suggestion;

  async function rename(key: string, items: { email: string; newEmail: string }[]) {
    setBusy(key);
    try {
      const msg = await HttpUtil.post<string[] | null>(
        '/panel/api/nodes/hub/rename',
        { nodeId: node.id, items },
        JSON_HEADERS,
      );
      const failed = msg?.obj ?? [];
      if (failed.length > 0) messageApi.error(failed.join('\n'));
      await invalidate();
    } finally {
      setBusy('');
    }
  }

  async function retry() {
    setBusy('retry');
    try {
      await HttpUtil.post(`/panel/api/nodes/hub/retry/${node.id}`);
      await invalidate();
    } finally {
      setBusy('');
    }
  }

  return (
    <Modal
      open
      width={640}
      title={t('pages.nodes.hub.refusedTitle', { name: node.name ?? '' })}
      onCancel={onClose}
      footer={
        <Flex justify="space-between" wrap gap={8}>
          <Button disabled={!rows.length} loading={busy === 'retry'} onClick={retry}>
            {t('pages.nodes.hub.retry')}
          </Button>
          <Flex gap={8}>
            <Button onClick={onClose}>{t('close')}</Button>
            <Button
              type="primary"
              loading={busy === 'all'}
              disabled={!renamable.length}
              onClick={() =>
                rename(
                  'all',
                  renamable.map((row) => ({
                    email: row.email,
                    newEmail: valueOf(row.email, row.suggestion),
                  })),
                )
              }
            >
              {t('pages.nodes.hub.renameAll')}
            </Button>
          </Flex>
        </Flex>
      }
    >
      {contextHolder}
      <Typography.Paragraph>
        {t('pages.nodes.hub.refusedIntro', { name: node.name ?? '' })}
      </Typography.Paragraph>
      <Alert type="info" showIcon title={t('pages.nodes.hub.renameKeeps')} />
      <List
        dataSource={rows}
        locale={{ emptyText: t('pages.nodes.hub.allAdded') }}
        renderItem={(row) => (
          <List.Item key={row.email}>
            <Flex vertical gap={4} style={{ width: '100%' }}>
              <Typography.Text strong>
                <bdi>{row.email}</bdi>
              </Typography.Text>
              <Typography.Text type="secondary">
                {renamable.includes(row)
                  ? t(hubReasonKey(row.reason))
                  : t('pages.nodes.hub.savedAddress', {
                      client: row.email,
                      name: node.name ?? '',
                    })}
              </Typography.Text>
              {renamable.includes(row) && (
                <Flex gap={8} wrap>
                  <Input
                    style={{ flex: '1 1 200px' }}
                    aria-label={t('pages.nodes.hub.newName', {
                      name: row.email,
                    })}
                    value={valueOf(row.email, row.suggestion)}
                    onChange={(event) =>
                      setEdited((prev) => ({
                        ...prev,
                        [row.email]: event.target.value,
                      }))
                    }
                  />
                  <Button
                    loading={busy === row.email}
                    disabled={!valueOf(row.email, row.suggestion).trim()}
                    onClick={() =>
                      rename(row.email, [
                        {
                          email: row.email,
                          newEmail: valueOf(row.email, row.suggestion),
                        },
                      ])
                    }
                  >
                    {t('pages.nodes.hub.renameAndAdd')}
                  </Button>
                </Flex>
              )}
            </Flex>
          </List.Item>
        )}
      />
    </Modal>
  );
}
