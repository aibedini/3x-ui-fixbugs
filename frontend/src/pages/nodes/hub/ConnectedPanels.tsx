import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useQuery } from '@tanstack/react-query';
import {
  Alert,
  Badge,
  Button,
  Card,
  Dropdown,
  Flex,
  Input,
  List,
  Modal,
  Result,
  Spin,
  Steps,
  Table,
  Typography,
  message,
} from 'antd';
import type { TableColumnsType } from 'antd';
import { LinkOutlined, MoreOutlined, PlusOutlined, WarningOutlined } from '@ant-design/icons';

import { keys } from '@/api/queryKeys';
import { useHubInvalidation, useHubLinks } from '@/api/queries/useHub';
import type { HubLinkConflict, HubLinkView } from '@/generated/types';
import { useMediaQuery } from '@/hooks/useMediaQuery';
import { HUB_STATUS_BADGE, hubLinkStatus, hubReasonKey, relativeSince } from '@/lib/hub';
import { HttpUtil, SizeFormatter } from '@/utils';
import ConnectPanelModal from './ConnectPanelModal';

function ConflictsModal({ link, onClose }: { link: HubLinkView; onClose: () => void }) {
  const { t } = useTranslation();
  const { data = [], isPending } = useQuery({
    queryKey: keys.hub.conflicts(link.id),
    queryFn: async () => {
      const msg = await HttpUtil.get<HubLinkConflict[]>(
        `/panel/api/hub/links/${link.id}/conflicts`,
      );
      return msg?.obj ?? [];
    },
  });
  return (
    <Modal
      open
      title={t('pages.nodes.hub.conflictTitle', { name: link.name })}
      footer={null}
      onCancel={onClose}
    >
      <Typography.Paragraph type="secondary">
        {t('pages.nodes.hub.conflictIntro', { name: link.name })}
      </Typography.Paragraph>
      <List
        loading={isPending}
        size="small"
        dataSource={data}
        renderItem={(row) => (
          <List.Item key={row.email}>
            <List.Item.Meta
              title={<bdi>{row.email}</bdi>}
              description={t(hubReasonKey(row.reason))}
            />
          </List.Item>
        )}
      />
    </Modal>
  );
}

export default function ConnectedPanels() {
  const { t, i18n } = useTranslation();
  const { isMobile } = useMediaQuery();
  const { links, updatedAt, fetched, error, refetch } = useHubLinks();
  const invalidate = useHubInvalidation();
  const [modal, modalHolder] = Modal.useModal();
  const [messageApi, messageHolder] = message.useMessage();
  const [adding, setAdding] = useState(false);
  const [renew, setRenew] = useState<HubLinkView>();
  const [renaming, setRenaming] = useState<HubLinkView>();
  const [newName, setNewName] = useState('');
  const [conflicts, setConflicts] = useState<HubLinkView>();

  async function post(path: string, body?: unknown) {
    const msg = await HttpUtil.post(path, body);
    await invalidate();
    return msg;
  }

  function disconnect(link: HubLinkView) {
    modal.confirm({
      title: t('pages.nodes.hub.disconnectTitle', { name: link.name }),
      content: t('pages.nodes.hub.disconnectBody', { count: link.clientCount }),
      okText: t('pages.nodes.hub.disconnect'),
      okButtonProps: { danger: true },
      cancelText: t('cancel'),
      onOk: async () => {
        const msg = await post(`/panel/api/hub/links/disconnect/${link.id}`);
        if (msg?.success) {
          const removed = (msg.obj as { removed?: number } | null)?.removed ?? 0;
          messageApi.success(
            t('pages.nodes.hub.disconnected', { name: link.name, count: removed }),
          );
        }
      },
    });
  }

  function remove(link: HubLinkView) {
    modal.confirm({
      title: t('pages.nodes.hub.deleteTitle', { name: link.name }),
      content: t('pages.nodes.hub.deleteBody', { count: link.clientCount }),
      okText: t('delete'),
      okButtonProps: { danger: true },
      cancelText: t('cancel'),
      onOk: () => post(`/panel/api/hub/links/del/${link.id}`),
    });
  }

  async function rename() {
    if (!renaming || !newName.trim()) return;
    const msg = await post(`/panel/api/hub/links/rename/${renaming.id}`, { name: newName.trim() });
    if (msg?.success) setRenaming(undefined);
  }

  const status = (link: HubLinkView) => {
    const value = hubLinkStatus(link, updatedAt);
    return <Badge status={HUB_STATUS_BADGE[value]} text={t(`pages.nodes.hub.status.${value}`)} />;
  };
  const warningIcon = <WarningOutlined aria-hidden style={{ color: 'var(--ant-color-warning)' }} />;
  const conflictTag = (link: HubLinkView) =>
    link.conflictCount > 0 && (
      <Button size="small" icon={warningIcon} onClick={() => setConflicts(link)}>
        {t('pages.nodes.hub.notAdded', { count: link.conflictCount })}
      </Button>
    );
  const lastSeen = (link: HubLinkView) =>
    link.lastSeenAt
      ? relativeSince(link.lastSeenAt, updatedAt, i18n.language)
      : t('pages.nodes.never');
  const actions = (link: HubLinkView) => (
    <Flex gap={4} align="center">
      {link.state === 'disconnected' ? (
        <Button size="small" onClick={() => void post(`/panel/api/hub/links/connect/${link.id}`)}>
          {t('pages.nodes.hub.connectAgain')}
        </Button>
      ) : (
        <Button size="small" danger onClick={() => disconnect(link)}>
          {t('pages.nodes.hub.disconnect')}
        </Button>
      )}
      <Dropdown
        trigger={['click']}
        menu={{
          items: [
            {
              key: 'rename',
              label: t('pages.nodes.hub.rename'),
              onClick: () => {
                setNewName(link.name);
                setRenaming(link);
              },
            },
            { key: 'code', label: t('pages.nodes.hub.newCode'), onClick: () => setRenew(link) },
            { key: 'delete', label: t('delete'), danger: true, onClick: () => remove(link) },
          ],
        }}
      >
        <Button
          type="text"
          size="small"
          aria-label={t('more')}
          icon={<MoreOutlined aria-hidden />}
        />
      </Dropdown>
    </Flex>
  );

  const columns: TableColumnsType<HubLinkView> = [
    {
      title: t('pages.nodes.name'),
      key: 'name',
      render: (_v, link) => (
        <Flex gap={8} align="center" wrap>
          <bdi>{link.name}</bdi>
          {conflictTag(link)}
        </Flex>
      ),
    },
    { title: t('pages.nodes.status'), key: 'status', render: (_v, link) => status(link) },
    { title: t('clients'), dataIndex: 'clientCount', key: 'clients' },
    { title: t('pages.nodes.hub.onlineNow'), dataIndex: 'onlineCount', key: 'online' },
    {
      title: t('usage'),
      key: 'usage',
      render: (_v, link) => <bdi>{SizeFormatter.sizeFormat(link.usage)}</bdi>,
    },
    {
      title: t('pages.nodes.hub.lastSeen'),
      key: 'lastSeen',
      render: (_v, link) => <bdi>{lastSeen(link)}</bdi>,
    },
    { title: t('pages.nodes.actions'), key: 'actions', render: (_v, link) => actions(link) },
  ];

  const connectButton = (
    <Button type="primary" icon={<PlusOutlined aria-hidden />} onClick={() => setAdding(true)}>
      {t('pages.nodes.hub.connectPanel')}
    </Button>
  );

  let body;
  if (!fetched) {
    body = <Spin />;
  } else if (error) {
    body = (
      <Result
        status="error"
        title={t('somethingWentWrong')}
        subTitle={error}
        extra={<Button onClick={() => void refetch()}>{t('refresh')}</Button>}
      />
    );
  } else if (links.length === 0) {
    body = (
      <Flex vertical align="center" gap={16} style={{ paddingBlock: 24, textAlign: 'center' }}>
        <LinkOutlined aria-hidden style={{ fontSize: 40 }} />
        <Typography.Text>{t('pages.nodes.hub.intro')}</Typography.Text>
        <Steps
          orientation="vertical"
          size="small"
          current={-1}
          style={{ maxWidth: 440, textAlign: 'start' }}
          items={[
            { title: t('pages.nodes.hub.stepCreate') },
            { title: t('pages.nodes.hub.stepPaste') },
            { title: t('pages.nodes.hub.stepUse') },
          ]}
        />
        {connectButton}
      </Flex>
    );
  } else {
    body = (
      <>
        <Flex vertical align="start" gap={12} style={{ marginBottom: 12 }}>
          <Typography.Text type="secondary" dir="auto">
            {t('pages.nodes.hub.intro')}
          </Typography.Text>
          {connectButton}
        </Flex>
        {isMobile ? (
          <Flex vertical gap={8}>
            {links.map((link) => (
              <Card key={link.id} size="small" title={<bdi>{link.name}</bdi>} extra={status(link)}>
                <div>
                  {t('clients')}: {link.clientCount} · {t('pages.nodes.hub.onlineNow')}:{' '}
                  {link.onlineCount}
                </div>
                <div>
                  {t('usage')}: <bdi>{SizeFormatter.sizeFormat(link.usage)}</bdi>
                </div>
                <div>
                  {t('pages.nodes.hub.lastSeen')}: <bdi>{lastSeen(link)}</bdi>
                </div>
                <Flex justify="space-between" align="center" wrap gap={8} style={{ marginTop: 8 }}>
                  {actions(link)}
                  {conflictTag(link)}
                </Flex>
              </Card>
            ))}
          </Flex>
        ) : (
          <Table
            rowKey="id"
            size="small"
            pagination={false}
            scroll={{ x: 'max-content' }}
            columns={columns}
            dataSource={links}
          />
        )}
      </>
    );
  }

  return (
    <Card size="small">
      {messageHolder}
      {modalHolder}
      {body}
      <ConnectPanelModal open={adding} onClose={() => setAdding(false)} />
      <ConnectPanelModal open={!!renew} renew={renew} onClose={() => setRenew(undefined)} />
      {conflicts && <ConflictsModal link={conflicts} onClose={() => setConflicts(undefined)} />}
      <Modal
        open={!!renaming}
        title={t('pages.nodes.hub.rename')}
        okText={t('save')}
        cancelText={t('cancel')}
        okButtonProps={{ disabled: !newName.trim() }}
        onOk={() => void rename()}
        onCancel={() => setRenaming(undefined)}
      >
        <Alert
          type="info"
          showIcon
          title={t('pages.nodes.hub.renameHint')}
          style={{ marginBottom: 12 }}
        />
        <Input
          autoFocus
          aria-label={t('pages.nodes.hub.panelName')}
          value={newName}
          onChange={(event) => setNewName(event.target.value)}
          onPressEnter={() => void rename()}
        />
      </Modal>
    </Card>
  );
}
