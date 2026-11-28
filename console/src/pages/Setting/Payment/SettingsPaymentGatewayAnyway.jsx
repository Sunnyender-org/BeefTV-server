import React, { useEffect, useRef, useState } from 'react';
import {
  Banner,
  Button,
  Col,
  Form,
  Row,
  Space,
  Spin,
  Tag,
  Typography,
} from '@douyinfe/semi-ui';
import { ExternalLink } from 'lucide-react';
import { API, showError, showSuccess } from '../../../helpers';
import { useTranslation } from 'react-i18next';

const { Text } = Typography;
const ANYWAY_WEBHOOK_URL =
  'https://global.beefapi.com/api/payments/anyway/webhook';

export default function SettingsPaymentGatewayAnyway(props) {
  const { t } = useTranslation();
  const [loading, setLoading] = useState(false);
  const [inputs, setInputs] = useState({
    GlobalAnywayEnabled: false,
    GlobalAnywayFlexibleAmount: false,
    GlobalAnywayMerchantAPIKey: '',
    GlobalAnywayCredit10ProductID: '',
    GlobalAnywayCredit10PaymentLinkID: '',
    GlobalAnywayCredit10PaymentLink: '',
    GlobalAnywayCryptoEnabled: false,
    GlobalAnywayCryptoFlexibleAmount: false,
    GlobalAnywayCryptoProvider: '',
    GlobalAnywayCryptoPaymentLinkID: '',
    GlobalAnywayCryptoPaymentLink: '',
  });
  const formApiRef = useRef(null);
  const merchantKeyConfigured =
    props.options?.GlobalAnywayMerchantAPIKeyConfigured === true ||
    props.options?.GlobalAnywayMerchantAPIKeyConfigured === 'true';
  const storedEnabled =
    props.options?.GlobalAnywayEnabled === true ||
    props.options?.GlobalAnywayEnabled === 'true';

  useEffect(() => {
    if (!props.options || !formApiRef.current) return;
    const next = {
      GlobalAnywayEnabled:
        props.options.GlobalAnywayEnabled === true ||
        props.options.GlobalAnywayEnabled === 'true',
      GlobalAnywayFlexibleAmount:
        props.options.GlobalAnywayFlexibleAmount === true ||
        props.options.GlobalAnywayFlexibleAmount === 'true',
      GlobalAnywayMerchantAPIKey: '',
      GlobalAnywayCredit10ProductID:
        props.options.GlobalAnywayCredit10ProductID || '',
      GlobalAnywayCredit10PaymentLinkID:
        props.options.GlobalAnywayCredit10PaymentLinkID || '',
      GlobalAnywayCredit10PaymentLink:
        props.options.GlobalAnywayCredit10PaymentLink || '',
      GlobalAnywayCryptoEnabled:
        props.options.GlobalAnywayCryptoEnabled === true ||
        props.options.GlobalAnywayCryptoEnabled === 'true',
      GlobalAnywayCryptoFlexibleAmount:
        props.options.GlobalAnywayCryptoFlexibleAmount === true ||
        props.options.GlobalAnywayCryptoFlexibleAmount === 'true',
      GlobalAnywayCryptoProvider:
        props.options.GlobalAnywayCryptoProvider || '',
      GlobalAnywayCryptoPaymentLinkID:
        props.options.GlobalAnywayCryptoPaymentLinkID || '',
      GlobalAnywayCryptoPaymentLink:
        props.options.GlobalAnywayCryptoPaymentLink || '',
    };
    setInputs(next);
    formApiRef.current.setValues(next);
  }, [props.options]);

  const submit = async () => {
    if (
      inputs.GlobalAnywayEnabled &&
      !merchantKeyConfigured &&
      !inputs.GlobalAnywayMerchantAPIKey
    ) {
      showError(t('请先填写 Merchant API Key'));
      return;
    }

    setLoading(true);
    try {
      const payload =
        storedEnabled && !inputs.GlobalAnywayEnabled
          ? { enabled: false }
          : {
              enabled: inputs.GlobalAnywayEnabled,
              flexible_amount: inputs.GlobalAnywayFlexibleAmount,
              merchant_api_key: inputs.GlobalAnywayMerchantAPIKey || '',
              product_id: inputs.GlobalAnywayCredit10ProductID || '',
              payment_link_id: inputs.GlobalAnywayCredit10PaymentLinkID || '',
              payment_link: inputs.GlobalAnywayCredit10PaymentLink || '',
              crypto_enabled: inputs.GlobalAnywayCryptoEnabled,
              crypto_flexible_amount:
                inputs.GlobalAnywayCryptoFlexibleAmount,
              crypto_provider: inputs.GlobalAnywayCryptoProvider || '',
              crypto_payment_link_id:
                inputs.GlobalAnywayCryptoPaymentLinkID || '',
              crypto_payment_link:
                inputs.GlobalAnywayCryptoPaymentLink || '',
            };
      const response = await API.put('/api/option/anyway', payload);
      if (!response.data?.success) {
        throw new Error(response.data?.message || t('更新失败'));
      }
      showSuccess(t('更新成功'));
      setInputs((current) => ({
        ...current,
        GlobalAnywayMerchantAPIKey: '',
      }));
      props.refresh?.();
    } catch (error) {
      showError(error?.message || t('更新失败'));
    } finally {
      setLoading(false);
    }
  };

  return (
    <Spin spinning={loading}>
      <Form
        initValues={inputs}
        onValueChange={setInputs}
        getFormApi={(api) => (formApiRef.current = api)}
      >
        <Form.Section text='Anyway · Global checkout'>
          <Space vertical align='start' spacing='tight'>
            <Space spacing='tight'>
              <Tag color={inputs.GlobalAnywayEnabled ? 'green' : 'grey'}>
                {inputs.GlobalAnywayEnabled ? t('已启用') : t('未启用')}
              </Tag>
              <Tag color={merchantKeyConfigured ? 'blue' : 'orange'}>
                {merchantKeyConfigured
                  ? t('Merchant API Key 已保存')
                  : t('Merchant API Key 未配置')}
              </Tag>
            </Space>
            <Text>
              {t(
                '海外站使用 Anyway USD 收银台。到账金额、币种、产品和付款链接由服务端回读核验。',
              )}
            </Text>
            <Text>
              {inputs.GlobalAnywayCryptoEnabled
                ? t('加密货币付款链接已配置为可选支付方式')
                : t('加密货币付款链接未启用')}
            </Text>
            <Text>
              {inputs.GlobalAnywayFlexibleAmount
                ? t('当前模式：用户在收银台选择 USD 金额')
                : t('当前模式：固定收取 10 USD')}
            </Text>
            <a href='https://app.anyway.sh' target='_blank' rel='noreferrer'>
              <Space spacing='tight'>
                <span>{t('打开 Anyway Business 后台')}</span>
                <ExternalLink size={14} />
              </Space>
            </a>
          </Space>

          <Banner
            type='info'
            description={`${t('Webhook 地址')}：${ANYWAY_WEBHOOK_URL}`}
          />
          <Banner
            type='warning'
            description={t(
              '启用后会向用户开放真实 Anyway 托管收银台。请先保存上述 Webhook，并确认付款链接模式与下方设置一致。更换 Key、产品、付款链接或金额模式时，必须先关闭支付并处理完待支付订单。',
            )}
          />

          <Row gutter={16}>
            <Col xs={24} md={8}>
              <Form.Input
                field='GlobalAnywayMerchantAPIKey'
                label='Merchant API Key'
                type='password'
                placeholder={
                  merchantKeyConfigured
                    ? t('敏感信息不显示；留空表示不修改')
                    : 'ak_...'
                }
              />
            </Col>
            <Col xs={24} md={8}>
              <Form.Input
                field='GlobalAnywayCredit10ProductID'
                label={t('产品 ID')}
                placeholder='PRD...'
              />
            </Col>
            <Col xs={24} md={8}>
              <Form.Input
                field='GlobalAnywayCredit10PaymentLinkID'
                label={t('Card 付款链接 ID')}
                placeholder='PL...'
              />
            </Col>
          </Row>
          <Row gutter={16} style={{ marginTop: 16 }}>
            <Col xs={24} md={16}>
              <Form.Input
                field='GlobalAnywayCredit10PaymentLink'
                label={t('Card 付款链接')}
                placeholder='https://app.anyway.sh/pay/PL...'
              />
            </Col>
            <Col xs={24} md={8}>
              <Form.Switch
                field='GlobalAnywayFlexibleAmount'
                label={t('Card Flexible Amount')}
                checkedText={t('开')}
                uncheckedText={t('关')}
              />
            </Col>
            <Col xs={24} md={8}>
              <Form.Switch
                field='GlobalAnywayEnabled'
                label={t('启用 Anyway 海外支付')}
                checkedText={t('开')}
                uncheckedText={t('关')}
              />
            </Col>
          </Row>
          <Banner
            type='info'
            description={t(
              'Crypto 使用同一 Product、Merchant API Key 和 Webhook，但必须配置独立付款链接。支付成功后仍只记入海外 USD 钱包。',
            )}
          />
          <Row gutter={16} style={{ marginTop: 16 }}>
            <Col xs={24} md={8}>
              <Form.Input
                field='GlobalAnywayCryptoProvider'
                label={t('Crypto Provider')}
                placeholder='Provider returned by Anyway'
              />
            </Col>
            <Col xs={24} md={8}>
              <Form.Input
                field='GlobalAnywayCryptoPaymentLinkID'
                label={t('Crypto 付款链接 ID')}
                placeholder='PL...'
              />
            </Col>
            <Col xs={24} md={8}>
              <Form.Switch
                field='GlobalAnywayCryptoFlexibleAmount'
                label={t('Crypto Flexible Amount')}
                checkedText={t('开')}
                uncheckedText={t('关')}
              />
            </Col>
          </Row>
          <Row gutter={16} style={{ marginTop: 16 }}>
            <Col xs={24} md={16}>
              <Form.Input
                field='GlobalAnywayCryptoPaymentLink'
                label={t('Crypto 付款链接')}
                placeholder='https://app.anyway.sh/pay/PL...'
              />
            </Col>
            <Col xs={24} md={8}>
              <Form.Switch
                field='GlobalAnywayCryptoEnabled'
                label={t('启用 Crypto 支付方式')}
                checkedText={t('开')}
                uncheckedText={t('关')}
              />
            </Col>
          </Row>
          <Button onClick={submit}>{t('更新 Anyway 设置')}</Button>
        </Form.Section>
      </Form>
    </Spin>
  );
}
