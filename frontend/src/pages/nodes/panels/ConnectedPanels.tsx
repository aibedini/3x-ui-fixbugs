import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Badge,
  Button,
  Card,
  Flex,
  Input,
  Modal,
  Result,
  Spin,
  Steps,
  Switch,
  Table,
  Tooltip,
  Typography,
  message,
} from 'antd';
import type { TableColumnsType } from 'antd';
import { DeleteOutlined, EditOutlined, LinkOutlined, WarningOutlined } from '@ant-design/icons';
import { useNavigate } from 'react-router';

import { useNodePanelInvalidation, useNodePanels } from '@/api/queries/useNodePanels';
import type { NodePanelView } from '@/generated/types';
import { useMediaQuery } from '@/hooks/useMediaQuery';
import { PANEL_STATUS_BADGE, panelStatus, relativeSince } from '@/lib/nodePanels';
import { HttpUtil, SizeFormatter } from '@/utils';
import NotAddedModal from './NotAddedModal';
import PanelClients from './PanelClients';

const JSON_HEADERS = { headers: { 'Content-Type': 'application/json' } };
// Read by screen readers only: the expand column needs a header name.
const HIDDEN_TEXT: React.CSSProperties = {
  position: 'absolute',
  width: 1,
  height: 1,
  overflow: 'hidden',
  clipPath: 'inset(50%)',
};

export default function ConnectedPanels() {
  const { t, i18n } = useTranslation();
  const { isMobile } = useMediaQuery();
  const navigate = useNavigate();
  const { panels, updatedAt, fetched, error, refetch } = useNodePanels();
  const invalidate = useNodePanelInvalidation();
  const [modal, modalHolder] = Modal.useModal();
  const [messageApi, messageHolder] = message.useMessage();
  const [renaming, setRenaming] = useState<NodePanelView>();
  const [newName, setNewName] = useState('');
  const [notAdded, setNotAdded] = useState<NodePanelView>();
  const [opened, setOpened] = useState<number[]>([]);

  async function post<T>(path: string, body?: unknown) {
    const msg = await HttpUtil.post<T>(path, body, JSON_HEADERS);
    await invalidate();
    return msg;
  }

  function setEnabled(panel: NodePanelView, enable: boolean) {
    const path = `/panel/api/nodes/panels/setEnable/${panel.id}`;
    if (enable) {
      void post(path, { enable: true });
      return;
    }
    modal.confirm({
      title: t('pages.nodes.panels.offTitle', { name: panel.name }),
      content: t('pages.nodes.panels.offBody', { count: panel.exclusiveCount }),
      okText: t('pages.nodes.panels.offConfirm'),
      okButtonProps: { danger: true },
      cancelText: t('cancel'),
      onOk: async () => {
        const msg = await post<{ removed: number }>(path, { enable: false });
        if (msg?.success) {
          messageApi.success(
            t('pages.nodes.panels.switchedOff', {
              name: panel.name,
              count: msg.obj?.removed ?? 0,
            }),
          );
        }
      },
    });
  }

  function remove(panel: NodePanelView) {
    modal.confirm({
      title: t('pages.nodes.panels.deleteTitle', { name: panel.name }),
      content: t('pages.nodes.panels.deleteBody'),
      okText: t('delete'),
      okButtonProps: { danger: true },
      cancelText: t('cancel'),
      onOk: () => post(`/panel/api/nodes/panels/del/${panel.id}`),
    });
  }

  const wanted = newName.trim();
  const nameTaken = panels.some(
    (panel) => panel.id !== renaming?.id && panel.name.toLowerCase() === wanted.toLowerCase(),
  );

  async function rename() {
    if (!renaming || !wanted || nameTaken) return;
    const msg = await post(`/panel/api/nodes/panels/rename/${renaming.id}`, {
      name: wanted,
    });
    if (msg?.success) setRenaming(undefined);
  }

  const status = (panel: NodePanelView) => {
    const value = panelStatus(panel, updatedAt);
    return (
      <Badge status={PANEL_STATUS_BADGE[value]} text={t(`pages.nodes.panels.status.${value}`)} />
    );
  };
  const lastSeen = (panel: NodePanelView) =>
    panel.lastSeenAt
      ? relativeSince(panel.lastSeenAt, updatedAt, i18n.language)
      : t('pages.nodes.never');
  const warning = (panel: NodePanelView) =>
    panel.conflictCount > 0 && (
      <Button
        size="small"
        style={{ alignSelf: 'flex-start' }}
        icon={<WarningOutlined aria-hidden style={{ color: 'var(--ant-color-warning)' }} />}
        onClick={(event) => {
          event.stopPropagation();
          setNotAdded(panel);
        }}
      >
        {t('pages.nodes.panels.notAdded', { count: panel.conflictCount })}
      </Button>
    );
  const action = (label: string, icon: React.ReactNode, onClick: () => void, danger = false) => (
    <Tooltip title={label}>
      <Button
        type="text"
        size="small"
        danger={danger}
        aria-label={label}
        icon={icon}
        onClick={onClick}
      />
    </Tooltip>
  );
  const actions = (panel: NodePanelView) => (
    <Flex gap={4} align="center">
      {action(t('pages.nodes.panels.rename'), <EditOutlined aria-hidden />, () => {
        setNewName(panel.name);
        setRenaming(panel);
      })}
      {panel.state === 'disconnected' &&
        action(t('delete'), <DeleteOutlined aria-hidden />, () => remove(panel), true)}
    </Flex>
  );
  const enabled = (panel: NodePanelView) => (
    <Switch
      size="small"
      checked={panel.state === 'active'}
      aria-label={`${t('pages.nodes.enable')} · ${panel.name}`}
      onChange={(next) => setEnabled(panel, next)}
    />
  );
  const name = (panel: NodePanelView) => (
    <Flex vertical gap={2}>
      <bdi>{panel.name}</bdi>
      <Typography.Text type="secondary">
        <bdi>{panel.address}</bdi>
      </Typography.Text>
      {warning(panel)}
    </Flex>
  );

  const columns: TableColumnsType<NodePanelView> = [
    {
      title: t('pages.nodes.actions'),
      key: 'actions',
      render: (_v, panel) => actions(panel),
    },
    {
      title: t('pages.nodes.enable'),
      key: 'enabled',
      render: (_v, panel) => enabled(panel),
    },
    {
      title: t('pages.nodes.name'),
      key: 'name',
      render: (_v, panel) => name(panel),
    },
    {
      title: t('pages.nodes.status'),
      key: 'status',
      render: (_v, panel) => status(panel),
    },
    { title: t('clients'), dataIndex: 'clientCount', key: 'clients' },
    { title: t('online'), dataIndex: 'onlineCount', key: 'online' },
    {
      title: t('usage'),
      key: 'usage',
      render: (_v, panel) => <bdi>{SizeFormatter.sizeFormat(panel.usage)}</bdi>,
    },
    {
      title: t('pages.nodes.panels.lastSeen'),
      key: 'lastSeen',
      render: (_v, panel) => <bdi>{lastSeen(panel)}</bdi>,
    },
  ];

  const toggle = (id: number) =>
    setOpened((ids) => (ids.includes(id) ? ids.filter((other) => other !== id) : [...ids, id]));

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
  } else if (panels.length === 0) {
    body = (
      <Flex vertical align="center" gap={16} style={{ paddingBlock: 24, textAlign: 'center' }}>
        <LinkOutlined aria-hidden style={{ fontSize: 40 }} />
        <Typography.Text>{t('pages.nodes.panels.empty')}</Typography.Text>
        <Steps
          orientation="vertical"
          size="small"
          current={-1}
          style={{ maxWidth: 440, textAlign: 'start' }}
          items={[
            { title: <div dir="auto">{t('pages.nodes.panels.stepToken')}</div> },
            { title: <div dir="auto">{t('pages.nodes.panels.stepAdd')}</div> },
          ]}
        />
        <Button type="primary" onClick={() => navigate('/settings#security')}>
          {t('pages.nodes.panels.openTokens')}
        </Button>
      </Flex>
    );
  } else if (isMobile) {
    body = (
      <Flex vertical gap={8}>
        {panels.map((panel) => (
          <Card key={panel.id} size="small" title={<bdi>{panel.name}</bdi>} extra={status(panel)}>
            <Typography.Text type="secondary">
              <bdi>{panel.address}</bdi>
            </Typography.Text>
            <div>
              {t('clients')}: {panel.clientCount} · {t('online')}: {panel.onlineCount}
            </div>
            <div>
              {t('usage')}: <bdi>{SizeFormatter.sizeFormat(panel.usage)}</bdi>
            </div>
            <div>
              {t('pages.nodes.panels.lastSeen')}: <bdi>{lastSeen(panel)}</bdi>
            </div>
            <Flex justify="space-between" align="center" wrap gap={8} style={{ marginTop: 8 }}>
              <Flex gap={8} align="center">
                {enabled(panel)}
                {actions(panel)}
              </Flex>
              {warning(panel)}
            </Flex>
            <Button
              type="link"
              aria-expanded={opened.includes(panel.id)}
              onClick={() => toggle(panel.id)}
              style={{ paddingInline: 0 }}
            >
              {t('pages.nodes.panels.showClients')}
            </Button>
            {opened.includes(panel.id) && <PanelClients panel={panel} />}
          </Card>
        ))}
      </Flex>
    );
  } else {
    body = (
      <>
        <Typography.Paragraph type="secondary" dir="auto">
          {t('pages.nodes.panels.intro')}
        </Typography.Paragraph>
        <Table
          rowKey="id"
          size="small"
          pagination={false}
          scroll={{ x: 'max-content' }}
          columns={columns}
          dataSource={panels}
          expandable={{
            columnTitle: <span style={HIDDEN_TEXT}>{t('pages.nodes.panels.showClients')}</span>,
            expandedRowKeys: opened,
            onExpand: (_expanded, panel) => toggle(panel.id),
            expandedRowRender: (panel) => <PanelClients panel={panel} />,
          }}
        />
      </>
    );
  }

  return (
    <Card size="small">
      {messageHolder}
      {modalHolder}
      {body}
      {notAdded && <NotAddedModal panel={notAdded} onClose={() => setNotAdded(undefined)} />}
      <Modal
        open={!!renaming}
        title={t('pages.nodes.panels.rename')}
        okText={t('save')}
        cancelText={t('cancel')}
        okButtonProps={{ disabled: !wanted || nameTaken }}
        onOk={() => void rename()}
        onCancel={() => setRenaming(undefined)}
      >
        <Typography.Paragraph type="secondary">
          {t('pages.nodes.panels.renameHint')}
        </Typography.Paragraph>
        <Input
          autoFocus
          maxLength={64}
          status={nameTaken ? 'error' : undefined}
          aria-label={t('pages.nodes.panels.panelName')}
          aria-invalid={nameTaken}
          value={newName}
          onChange={(event) => setNewName(event.target.value)}
          onPressEnter={() => void rename()}
        />
        {nameTaken && (
          <Typography.Text type="danger" role="alert">
            {t('pages.nodes.panels.nameTaken')}
          </Typography.Text>
        )}
      </Modal>
    </Card>
  );
}
