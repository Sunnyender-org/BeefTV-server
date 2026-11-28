import React, { useEffect, useRef, useState } from 'react';
import {
  Banner,
  Button,
  Col,
  Form,
  Row,
  Spin,
  Typography,
} from '@douyinfe/semi-ui';
import {
  API,
  removeTrailingSlash,
  showError,
  showSuccess,
} from '../../../helpers';
import { useTranslation } from 'react-i18next';

const { Text } = Typography;

export default function SettingsPaymentGatewayPayPal(props) {
  const { t } = useTranslation();
  const [loading, setLoading] = useState(false);
  const [inputs, setInputs] = useState({
    PayPalEnabled: false,
    PayPalClientID: '',
    PayPalClientSecret: '',
    PayPalWebhookID: '',
    PayPalSandbox: true,
    PayPalUnitPrice: 1,
    PayPalMinTopUp: 1,
    GlobalPayPalEnabled: false,
    GlobalPayPalClientID: '',
    GlobalPayPalClientSecret: '',
    GlobalPayPalWebhookID: '',
    GlobalPayPalSandbox: true,
  });
  const formApiRef = useRef(null);

  useEffect(() => {
    if (!props.options || !formApiRef.current) return;
    const next = {
      PayPalEnabled: props.options.PayPalEnabled === true,
      PayPalClientID: props.options.PayPalClientID || '',
      PayPalClientSecret: '',
      PayPalWebhookID: props.options.PayPalWebhookID || '',
      PayPalSandbox: props.options.PayPalSandbox !== false,
      PayPalUnitPrice: Number(props.options.PayPalUnitPrice) || 1,
      PayPalMinTopUp: Number(props.options.PayPalMinTopUp) || 1,
      GlobalPayPalEnabled: props.options.GlobalPayPalEnabled === true,
      GlobalPayPalClientID: props.options.GlobalPayPalClientID || '',
      GlobalPayPalClientSecret: '',
      GlobalPayPalWebhookID: props.options.GlobalPayPalWebhookID || '',
      GlobalPayPalSandbox: props.options.GlobalPayPalSandbox !== false,
    };
    setInputs(next);
    formApiRef.current.setValues(next);
  }, [props.options]);

  const submit = async () => {
    if (!props.options.ServerAddress) {
      showError(t('请先填写服务器地址'));
      return;
    }
    setLoading(true);
    try {
      const options = [
        {
          key: 'PayPalEnabled',
          value: inputs.PayPalEnabled ? 'true' : 'false',
        },
        { key: 'PayPalClientID', value: inputs.PayPalClientID || '' },
        { key: 'PayPalWebhookID', value: inputs.PayPalWebhookID || '' },
        {
          key: 'PayPalSandbox',
          value: inputs.PayPalSandbox ? 'true' : 'false',
        },
        { key: 'PayPalUnitPrice', value: String(inputs.PayPalUnitPrice || 1) },
        { key: 'PayPalMinTopUp', value: String(inputs.PayPalMinTopUp || 1) },
        {
          key: 'GlobalPayPalEnabled',
          value: inputs.GlobalPayPalEnabled ? 'true' : 'false',
        },
        {
          key: 'GlobalPayPalClientID',
          value: inputs.GlobalPayPalClientID || '',
        },
        {
          key: 'GlobalPayPalWebhookID',
          value: inputs.GlobalPayPalWebhookID || '',
        },
        {
          key: 'GlobalPayPalSandbox',
          value: inputs.GlobalPayPalSandbox ? 'true' : 'false',
        },
      ];
      if (inputs.PayPalClientSecret) {
        options.push({
          key: 'PayPalClientSecret',
          value: inputs.PayPalClientSecret,
        });
      }
      if (inputs.GlobalPayPalClientSecret) {
        options.push({
          key: 'GlobalPayPalClientSecret',
          value: inputs.GlobalPayPalClientSecret,
        });
      }
      const results = await Promise.all(
        options.map((option) => API.put('/api/option/', option)),
      );
      const failed = results.find((result) => !result.data.success);
      if (failed) {
        showError(failed.data.message || t('更新失败'));
      } else {
        showSuccess(t('更新成功'));
        setInputs((current) => ({
          ...current,
          PayPalClientSecret: '',
          GlobalPayPalClientSecret: '',
        }));
        props.refresh?.();
      }
    } catch (error) {
      showError(t('更新失败'));
    } finally {
      setLoading(false);
    }
  };

  const webhookURL = `${props.options.ServerAddress ? removeTrailingSlash(props.options.ServerAddress) : t('网站地址')}/api/paypal/webhook`;

  return (
    <Spin spinning={loading}>
      <Form
        initValues={inputs}
        onValueChange={setInputs}
        getFormApi={(api) => (formApiRef.current = api)}
      >
        <Form.Section text={t('PayPal 设置')}>
          <Text>
            {t(
              '支持普通余额充值和会员订阅，固定使用 USD；请先在 Sandbox 验证完整支付与回调。',
            )}
          </Text>
          <Banner
            type='info'
            description={`${t('Webhook 填')}：${webhookURL}`}
          />
          <Banner
            type='warning'
            description={t('Webhook 需要订阅 PAYMENT.CAPTURE.COMPLETED 事件。')}
          />
          <Row gutter={16}>
            <Col xs={24} md={8}>
              <Form.Input field='PayPalClientID' label={t('Client ID')} />
            </Col>
            <Col xs={24} md={8}>
              <Form.Input
                field='PayPalClientSecret'
                label={t('Client Secret')}
                type='password'
                placeholder={t('敏感信息不显示；留空表示不修改')}
              />
            </Col>
            <Col xs={24} md={8}>
              <Form.Input field='PayPalWebhookID' label={t('Webhook ID')} />
            </Col>
          </Row>
          <Row gutter={16} style={{ marginTop: 16 }}>
            <Col xs={24} md={6}>
              <Form.InputNumber
                field='PayPalUnitPrice'
                precision={2}
                label={t('USD 调价倍率')}
              />
            </Col>
            <Col xs={24} md={6}>
              <Form.InputNumber
                field='PayPalMinTopUp'
                min={1}
                label={t('最低充值数量')}
              />
            </Col>
            <Col xs={24} md={6}>
              <Form.Switch
                field='PayPalSandbox'
                label={t('Sandbox 测试模式')}
              />
            </Col>
            <Col xs={24} md={6}>
              <Form.Switch
                field='PayPalEnabled'
                label={t('启用 PayPal 支付')}
              />
            </Col>
          </Row>
          <Button onClick={submit}>{t('更新 PayPal 设置')}</Button>
        </Form.Section>
        <Form.Section text={`${t('PayPal 设置')} · /en/`}>
          <Banner
            type='info'
            description={`Webhook: ${webhookURL}. This account and environment are isolated from the existing domestic PayPal configuration.`}
          />
          <Row gutter={16}>
            <Col xs={24} md={8}>
              <Form.Input field='GlobalPayPalClientID' label={t('Client ID')} />
            </Col>
            <Col xs={24} md={8}>
              <Form.Input
                field='GlobalPayPalClientSecret'
                label={t('Client Secret')}
                type='password'
                placeholder={t('敏感信息不显示；留空表示不修改')}
              />
            </Col>
            <Col xs={24} md={8}>
              <Form.Input field='GlobalPayPalWebhookID' label={t('Webhook ID')} />
            </Col>
          </Row>
          <Row gutter={16} style={{ marginTop: 16 }}>
            <Col xs={24} md={8}>
              <Form.Switch
                field='GlobalPayPalSandbox'
                label={t('Sandbox 测试模式')}
              />
            </Col>
            <Col xs={24} md={8}>
              <Form.Switch
                field='GlobalPayPalEnabled'
                label={t('启用 PayPal 支付')}
              />
            </Col>
          </Row>
          <Button onClick={submit}>{t('更新 PayPal 设置')}</Button>
        </Form.Section>
      </Form>
    </Spin>
  );
}
