import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Badge, Flex, Input, List, Pagination, Table, Typography } from 'antd';
import type { TableColumnsType } from 'antd';
import { SearchOutlined } from '@ant-design/icons';
import { Link } from 'react-router';

import { usePanelClients } from '@/api/queries/useNodePanels';
import type { NodePanelClientView, NodePanelView } from '@/generated/types';
import { useMediaQuery } from '@/hooks/useMediaQuery';
import { relativeSince } from '@/lib/nodePanels';
import { SizeFormatter } from '@/utils';

interface PanelClientsProps {
  panel: NodePanelView;
}

// One panel's clients on this server, loaded only once its row is opened.
export default function PanelClients({ panel }: PanelClientsProps) {
  const { t, i18n } = useTranslation();
  const { isMobile } = useMediaQuery();
  const [page, setPage] = useState(1);
  const [search, setSearch] = useState('');
  const { data, isPending, isError, dataUpdatedAt } = usePanelClients(panel.id, page, search);
  const rows = data?.items ?? [];

  const status = (row: NodePanelClientView) => {
    if (!row.enable) return <Badge status="default" text={t('disabled')} />;
    return row.online ? (
      <Badge status="success" text={t('online')} />
    ) : (
      <Badge status="processing" text={t('enabled')} />
    );
  };
  const lastOnline = (row: NodePanelClientView) =>
    row.lastOnline
      ? relativeSince(row.lastOnline, dataUpdatedAt, i18n.language)
      : t('pages.nodes.never');

  const columns: TableColumnsType<NodePanelClientView> = [
    {
      title: t('pages.nodes.name'),
      key: 'email',
      render: (_v, row) => <bdi>{row.email}</bdi>,
    },
    {
      title: t('pages.nodes.status'),
      key: 'status',
      render: (_v, row) => status(row),
    },
    {
      title: t('pages.nodes.panels.inbounds'),
      key: 'inbounds',
      render: (_v, row) => <bdi>{(row.inbounds ?? []).join(', ')}</bdi>,
    },
    {
      title: t('usage'),
      key: 'usage',
      render: (_v, row) => <bdi>{SizeFormatter.sizeFormat(row.usage)}</bdi>,
    },
    {
      title: t('pages.nodes.panels.lastOnline'),
      key: 'lastOnline',
      render: (_v, row) => <bdi>{lastOnline(row)}</bdi>,
    },
  ];

  if (isError) {
    return <Typography.Text type="danger">{t('somethingWentWrong')}</Typography.Text>;
  }

  return (
    <Flex vertical gap={8}>
      <Flex justify="space-between" align="center" wrap gap={8}>
        <Input
          type="search"
          allowClear
          style={{ maxWidth: 260 }}
          prefix={<SearchOutlined aria-hidden />}
          aria-label={t('pages.nodes.panels.searchClients')}
          placeholder={t('pages.nodes.panels.searchClients')}
          value={search}
          onChange={(event) => {
            setSearch(event.target.value);
            setPage(1);
          }}
        />
        <Link to={`/clients?panel=${panel.id}`}>{t('pages.nodes.panels.showInClients')}</Link>
      </Flex>
      {isMobile ? (
        <List
          size="small"
          loading={isPending}
          dataSource={rows}
          locale={{ emptyText: t('pages.nodes.panels.noClients') }}
          renderItem={(row) => (
            <List.Item key={row.email}>
              <Flex vertical>
                <bdi>{row.email}</bdi>
                {status(row)}
                <Typography.Text type="secondary">
                  <bdi>{(row.inbounds ?? []).join(', ')}</bdi> ·{' '}
                  <bdi>{SizeFormatter.sizeFormat(row.usage)}</bdi> · <bdi>{lastOnline(row)}</bdi>
                </Typography.Text>
              </Flex>
            </List.Item>
          )}
        />
      ) : (
        <Table
          rowKey="email"
          size="small"
          loading={isPending}
          pagination={false}
          scroll={{ x: 'max-content' }}
          columns={columns}
          dataSource={rows}
          locale={{ emptyText: t('pages.nodes.panels.noClients') }}
        />
      )}
      {(data?.total ?? 0) > 10 && (
        <Pagination
          size="small"
          align="end"
          current={page}
          pageSize={10}
          total={data?.total ?? 0}
          showSizeChanger={false}
          onChange={setPage}
        />
      )}
    </Flex>
  );
}
