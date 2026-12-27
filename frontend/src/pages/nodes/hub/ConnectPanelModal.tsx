import { useId, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Alert,
  Badge,
  Button,
  Flex,
  Form,
  Input,
  Modal,
  Spin,
  Steps,
  Typography,
  message,
} from 'antd';
import { CopyOutlined } from '@ant-design/icons';

import { useHubInvalidation, useHubLinks } from '@/api/queries/useHub';
import type { HubLinkCode } from '@/generated/types';
import { hubLinkStatus } from '@/lib/hub';
import { ClipboardManager, HttpUtil } from '@/utils';

interface ConnectPanelModalProps {
  open: boolean;
  // Set to replace the code of a panel that already exists.
  renew?: { id: number; name: string };
  onClose: () => void;
}

function panelAddress(): string {
  const base = window.X_UI_BASE_PATH || '/';
  return `${window.location.origin}${base.startsWith('/') ? base : `/${base}`}`;
}

export default function ConnectPanelModal({ open, renew, onClose }: ConnectPanelModalProps) {
  if (!open) return null;
  return <ConnectPanelSession renew={renew} onClose={onClose} />;
}

function ConnectPanelSession({ renew, onClose }: Omit<ConnectPanelModalProps, 'open'>) {
  const { t } = useTranslation();
  const [messageApi, contextHolder] = message.useMessage();
  const invalidate = useHubInvalidation();
  const { links, updatedAt } = useHubLinks();
  const [name, setName] = useState(renew?.name ?? '');
  const [url, setUrl] = useState(panelAddress);
  const [created, setCreated] = useState<HubLinkCode | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const id = useId();

  const link = created && links.find((item) => item.id === created.id);
  const connected = !!link && hubLinkStatus(link, updatedAt) === 'connected';

  async function submit() {
    setSubmitting(true);
    try {
      const msg = await HttpUtil.post<HubLinkCode>(
        renew ? `/panel/api/hub/links/newCode/${renew.id}` : '/panel/api/hub/links/add',
        { name: name.trim(), url: url.trim() },
      );
      if (msg?.success && msg.obj) {
        setCreated(msg.obj);
        await invalidate();
      }
    } finally {
      setSubmitting(false);
    }
  }

  async function copy() {
    if (created && (await ClipboardManager.copyText(created.code))) {
      messageApi.success(t('copied'));
    }
  }

  return (
    <Modal
      open
      title={
        renew
          ? t('pages.nodes.hub.newCodeTitle', { name: renew.name })
          : t('pages.nodes.hub.connectPanel')
      }
      mask={{ closable: false }}
      onCancel={onClose}
      footer={
        created ? (
          <Button type="primary" onClick={onClose}>
            {t('done')}
          </Button>
        ) : (
          <Flex justify="end" gap={8}>
            <Button onClick={onClose}>{t('cancel')}</Button>
            <Button type="primary" loading={submitting} disabled={!name.trim()} onClick={submit}>
              {t('pages.nodes.hub.createCode')}
            </Button>
          </Flex>
        )
      }
    >
      {contextHolder}
      {created ? (
        <>
          <Alert type="warning" showIcon title={t('pages.nodes.hub.codeOnce')} />
          <Input.TextArea
            dir="ltr"
            readOnly
            autoSize
            value={created.code}
            aria-label={t('pages.nodes.hub.code')}
            style={{ marginBlock: 12, fontFamily: 'monospace' }}
          />
          <Button icon={<CopyOutlined aria-hidden />} onClick={copy}>
            {t('copy')}
          </Button>
          <Steps
            orientation="vertical"
            size="small"
            current={1}
            style={{ marginBlockStart: 16 }}
            items={[
              { title: t('pages.nodes.hub.stepCreate') },
              { title: t('pages.nodes.hub.stepPaste') },
              { title: t('pages.nodes.hub.stepUse') },
            ]}
          />
          <div role="status">
            {connected ? (
              <Badge status="success" text={t('pages.nodes.hub.status.connected')} />
            ) : (
              <>
                <Spin size="small" />{' '}
                <Typography.Text type="secondary">{t('pages.nodes.hub.waiting')}</Typography.Text>
              </>
            )}
          </div>
        </>
      ) : (
        <Form layout="vertical" onFinish={submit}>
          {!renew && (
            <Form.Item label={t('pages.nodes.hub.panelName')} htmlFor={`${id}-name`} required>
              <Input
                id={`${id}-name`}
                autoFocus
                value={name}
                onChange={(event) => setName(event.target.value)}
              />
            </Form.Item>
          )}
          <Form.Item
            label={t('pages.nodes.hub.address')}
            htmlFor={`${id}-url`}
            extra={t('pages.nodes.hub.addressHint')}
            required
          >
            <Input
              id={`${id}-url`}
              dir="ltr"
              value={url}
              onChange={(event) => setUrl(event.target.value)}
            />
          </Form.Item>
        </Form>
      )}
    </Modal>
  );
}
