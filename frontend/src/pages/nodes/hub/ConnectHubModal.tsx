import { useId, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Alert,
  Button,
  Checkbox,
  Flex,
  Form,
  Input,
  Modal,
  Switch,
  Typography,
  message,
} from 'antd';

import { useHubInvalidation } from '@/api/queries/useHub';
import type { HubPreview } from '@/generated/types';
import { parseHubCode } from '@/lib/hub';
import { formatInboundLabel } from '@/lib/inbounds/label';
import { HttpUtil } from '@/utils';

const JSON_HEADERS = { headers: { 'Content-Type': 'application/json' } };

interface ConnectHubModalProps {
  open: boolean;
  onClose: () => void;
}

export default function ConnectHubModal({ open, onClose }: ConnectHubModalProps) {
  if (!open) return null;
  return <ConnectHubSession onClose={onClose} />;
}

function ConnectHubSession({ onClose }: { onClose: () => void }) {
  const { t } = useTranslation();
  const invalidate = useHubInvalidation();
  const [messageApi, contextHolder] = message.useMessage();
  const [code, setCode] = useState('');
  const [name, setName] = useState('');
  const [allowPrivate, setAllowPrivate] = useState(false);
  const [preview, setPreview] = useState<HubPreview | null>(null);
  const [selected, setSelected] = useState<string[]>([]);
  const [attachAll, setAttachAll] = useState(true);
  const [busy, setBusy] = useState(false);
  const id = useId();

  const parsed = parseHubCode(code);
  const request = { code: code.trim(), name: name.trim(), allowPrivateAddress: allowPrivate };

  async function test() {
    setBusy(true);
    try {
      const msg = await HttpUtil.post<HubPreview>(
        '/panel/api/nodes/hub/preview',
        request,
        JSON_HEADERS,
      );
      if (msg?.success && msg.obj) {
        setPreview(msg.obj);
        setSelected(msg.obj.inbounds.map((inbound) => inbound.tag));
      }
    } finally {
      setBusy(false);
    }
  }

  async function connect() {
    setBusy(true);
    try {
      const msg = await HttpUtil.post(
        '/panel/api/nodes/hub/connect',
        { ...request, attachAllClients: attachAll, inboundTags: selected },
        JSON_HEADERS,
      );
      if (msg?.success) {
        await invalidate();
        messageApi.success(t('pages.nodes.hub.connectedToast'));
        onClose();
      }
    } finally {
      setBusy(false);
    }
  }

  return (
    <Modal
      open
      title={t('pages.nodes.hub.connectHub')}
      mask={{ closable: false }}
      onCancel={onClose}
      footer={
        <Flex justify="end" gap={8}>
          <Button onClick={onClose}>{t('cancel')}</Button>
          {preview ? (
            <Button type="primary" loading={busy} disabled={!selected.length} onClick={connect}>
              {t('pages.nodes.hub.connect')}
            </Button>
          ) : (
            <Button type="primary" loading={busy} disabled={!parsed} onClick={test}>
              {t('pages.nodes.hub.testCode')}
            </Button>
          )}
        </Flex>
      }
    >
      {contextHolder}
      <Form layout="vertical">
        <Form.Item
          label={t('pages.nodes.hub.code')}
          htmlFor={`${id}-code`}
          extra={t('pages.nodes.hub.codeHint')}
          validateStatus={code.trim() && !parsed ? 'error' : undefined}
          help={code.trim() && !parsed ? t('pages.nodes.hub.codeInvalid') : undefined}
          required
        >
          <Input.TextArea
            id={`${id}-code`}
            dir="ltr"
            autoFocus
            autoSize={{ minRows: 2, maxRows: 5 }}
            value={code}
            style={{ fontFamily: 'monospace' }}
            onChange={(event) => {
              setCode(event.target.value);
              setPreview(null);
            }}
          />
        </Form.Item>
        {parsed && (
          <Typography.Paragraph type="secondary">
            {t('pages.nodes.hub.leadsTo')} <bdi>{parsed.host}</bdi>
          </Typography.Paragraph>
        )}
        <Form.Item label={t('pages.nodes.hub.hubName')} htmlFor={`${id}-name`}>
          <Input
            id={`${id}-name`}
            value={name}
            placeholder={parsed?.host}
            onChange={(event) => setName(event.target.value)}
          />
        </Form.Item>
        <Checkbox
          checked={allowPrivate}
          onChange={(event) => {
            setAllowPrivate(event.target.checked);
            setPreview(null);
          }}
        >
          {t('pages.nodes.allowPrivateAddress')}
        </Checkbox>
        {preview && (
          <>
            <Alert
              type="success"
              showIcon
              title={t('pages.nodes.hub.codeWorks')}
              style={{ marginBlock: 12 }}
            />
            {preview.inbounds.length === 0 ? (
              <Alert type="warning" showIcon title={t('pages.nodes.hub.noInbounds')} />
            ) : (
              <div role="group" aria-labelledby={`${id}-inbounds`} style={{ marginBlockEnd: 16 }}>
                <div id={`${id}-inbounds`}>{t('pages.nodes.hub.hubInbounds')}</div>
                <Checkbox.Group
                  value={selected}
                  onChange={(values) => setSelected(values as string[])}
                  options={preview.inbounds.map((inbound) => ({
                    value: inbound.tag,
                    label: formatInboundLabel(inbound.tag, inbound.remark),
                  }))}
                />
              </div>
            )}
            <Flex gap={8} align="start">
              <Switch
                checked={attachAll}
                onChange={setAttachAll}
                aria-label={t('pages.nodes.hub.attachAll')}
              />
              <div>
                <div>{t('pages.nodes.hub.attachAll')}</div>
                <Typography.Text type="secondary">
                  {t('pages.nodes.hub.attachAllHint')}
                </Typography.Text>
              </div>
            </Flex>
          </>
        )}
      </Form>
    </Modal>
  );
}
