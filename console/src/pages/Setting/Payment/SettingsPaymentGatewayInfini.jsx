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

export default function SettingsPaymentGatewayInfini(props) {
  const { t } = useTranslation();
  const [loading, setLoading] = useState(false);
  const [hasStoredSecrets, setHasStoredSecrets] = useState({
    keyId: false,
    secretKey: false,
    webhookSecret: false,
  });
  const [inputs, setInputs] = useState({
    InfiniEnabled: false,
    InfiniBaseURL: '',
    InfiniKeyId: '',
    InfiniSecretKey: '',
    InfiniWebhookSecret: '',
    InfiniUnitPrice: 1.0,
    InfiniDiscount: 1.0,
    InfiniUSDExchangeRate: 0,
    InfiniMinTopUp: 1,
    InfiniNotifyURL: '',
    InfiniReturnURL: '',
    InfiniBFShopWebhookURL: '',
  });
  const formApiRef = useRef(null);
  const inferStoredSecret = (optionValue, currentInput) => {
    if (optionValue === '') {
      return true;
    }
    return !!(currentInput && currentInput !== '');
  };

  useEffect(() => {
    if (props.options && formApiRef.current) {
      setHasStoredSecrets({
        keyId: inferStoredSecret(props.options.InfiniKeyId, inputs.InfiniKeyId),
        secretKey: inferStoredSecret(
          props.options.InfiniSecretKey,
          inputs.InfiniSecretKey,
        ),
        webhookSecret: inferStoredSecret(
          props.options.InfiniWebhookSecret,
          inputs.InfiniWebhookSecret,
        ),
      });
      const currentInputs = {
        InfiniEnabled:
          props.options.InfiniEnabled === true ||
          props.options.InfiniEnabled === 'true',
        InfiniBaseURL: props.options.InfiniBaseURL || '',
        InfiniKeyId:
          props.options.InfiniKeyId === ''
            ? inputs.InfiniKeyId || ''
            : props.options.InfiniKeyId || '',
        InfiniSecretKey:
          props.options.InfiniSecretKey === ''
            ? inputs.InfiniSecretKey || ''
            : props.options.InfiniSecretKey || '',
        InfiniWebhookSecret:
          props.options.InfiniWebhookSecret === ''
            ? inputs.InfiniWebhookSecret || ''
            : props.options.InfiniWebhookSecret || '',
        InfiniUnitPrice:
          props.options.InfiniUnitPrice !== undefined
            ? parseFloat(props.options.InfiniUnitPrice)
            : 1.0,
        InfiniDiscount:
          props.options.InfiniDiscount !== undefined
            ? parseFloat(props.options.InfiniDiscount)
            : 1.0,
        InfiniUSDExchangeRate:
          props.options.InfiniUSDExchangeRate !== undefined
            ? parseFloat(props.options.InfiniUSDExchangeRate)
            : 0,
        InfiniMinTopUp:
          props.options.InfiniMinTopUp !== undefined
            ? parseFloat(props.options.InfiniMinTopUp)
            : 1,
        InfiniNotifyURL: props.options.InfiniNotifyURL || '',
        InfiniReturnURL: props.options.InfiniReturnURL || '',
        InfiniBFShopWebhookURL: props.options.InfiniBFShopWebhookURL || '',
      };
      setInputs(currentInputs);
      formApiRef.current.setValues(currentInputs);
    }
  }, [props.options]);

  const handleFormChange = (values) => {
    setInputs(values);
  };

  const submitInfiniSetting = async () => {
    if (props.options.ServerAddress === '') {
      showError(t('请先填写服务器地址'));
      return;
    }

    setLoading(true);
    try {
      const options = [
        {
          key: 'InfiniEnabled',
          value: inputs.InfiniEnabled ? 'true' : 'false',
        },
        { key: 'InfiniBaseURL', value: inputs.InfiniBaseURL || '' },
        {
          key: 'InfiniUnitPrice',
          value: String(inputs.InfiniUnitPrice || 1.0),
        },
        { key: 'InfiniDiscount', value: String(inputs.InfiniDiscount || 1.0) },
        {
          key: 'InfiniUSDExchangeRate',
          value: String(inputs.InfiniUSDExchangeRate ?? 0),
        },
        { key: 'InfiniMinTopUp', value: String(inputs.InfiniMinTopUp || 1) },
        { key: 'InfiniNotifyURL', value: inputs.InfiniNotifyURL || '' },
        { key: 'InfiniReturnURL', value: inputs.InfiniReturnURL || '' },
        {
          key: 'InfiniBFShopWebhookURL',
          value: inputs.InfiniBFShopWebhookURL || '',
        },
      ];

      if (inputs.InfiniKeyId && inputs.InfiniKeyId !== '') {
        options.push({ key: 'InfiniKeyId', value: inputs.InfiniKeyId });
      }
      if (inputs.InfiniSecretKey && inputs.InfiniSecretKey !== '') {
        options.push({ key: 'InfiniSecretKey', value: inputs.InfiniSecretKey });
      }
      if (inputs.InfiniWebhookSecret && inputs.InfiniWebhookSecret !== '') {
        options.push({
          key: 'InfiniWebhookSecret',
          value: inputs.InfiniWebhookSecret,
        });
      }

      const results = await Promise.all(
        options.map((opt) =>
          API.put('/api/option/', {
            key: opt.key,
            value: opt.value,
          }),
        ),
      );

      const errorResults = results.filter((res) => !res.data.success);
      if (errorResults.length > 0) {
        errorResults.forEach((res) => {
          showError(res.data.message);
        });
      } else {
        showSuccess(t('更新成功'));
        props.refresh?.();
      }
    } catch (error) {
      showError(t('更新失败'));
    }
    setLoading(false);
  };

  const defaultWebhook = `${props.options.ServerAddress ? removeTrailingSlash(props.options.ServerAddress) : t('网站地址')}/api/infini/webhook`;

  return (
    <Spin spinning={loading}>
      <Form
        initValues={inputs}
        onValueChange={handleFormChange}
        getFormApi={(api) => (formApiRef.current = api)}
      >
        <Form.Section text={t('Infini 设置')}>
          <Text>
            {t('Infini 托管收银台配置请参考官方文档：')}
            <a
              href='https://developer.infini.money/docs/zh/1-overview'
              target='_blank'
              rel='noreferrer'
            >
              {t('Infini Docs')}
            </a>
          </Text>
          <Banner
            type='info'
            description={`${t('Webhook 地址')}：${inputs.InfiniNotifyURL || defaultWebhook}`}
          />
          <Banner
            type='warning'
            description={t(
              '请确认 Infini 后台配置的 webhook secret 与此处保持一致，并确保服务可被公网访问。',
            )}
          />

          <Row gutter={{ xs: 8, sm: 16, md: 24, lg: 24, xl: 24, xxl: 24 }}>
            <Col xs={24} sm={24} md={8} lg={8} xl={8}>
              <Form.Switch
                field='InfiniEnabled'
                label={t('启用 Infini')}
                checkedText={t('开')}
                uncheckedText={t('关')}
              />
            </Col>
            <Col xs={24} sm={24} md={8} lg={8} xl={8}>
              <Form.Input
                field='InfiniBaseURL'
                label={t('API Base URL')}
                placeholder='https://openapi.infini.money'
              />
            </Col>
            <Col xs={24} sm={24} md={8} lg={8} xl={8}>
              <Form.Input
                field='InfiniKeyId'
                label={t('Key ID')}
                placeholder={
                  hasStoredSecrets.keyId
                    ? t('已保存，留空则保持原值')
                    : t('Infini key id')
                }
                type='password'
              />
            </Col>
          </Row>

          <Row gutter={{ xs: 8, sm: 16, md: 24, lg: 24, xl: 24, xxl: 24 }}>
            <Col xs={24} sm={24} md={8} lg={8} xl={8}>
              <Form.Input
                field='InfiniSecretKey'
                label={t('Secret Key')}
                placeholder={
                  hasStoredSecrets.secretKey
                    ? t('已保存，留空则保持原值')
                    : t('Infini secret key')
                }
                type='password'
              />
            </Col>
            <Col xs={24} sm={24} md={8} lg={8} xl={8}>
              <Form.Input
                field='InfiniWebhookSecret'
                label={t('Webhook Secret')}
                placeholder={
                  hasStoredSecrets.webhookSecret
                    ? t('已保存，留空则保持原值')
                    : t('Webhook secret')
                }
                type='password'
              />
            </Col>
            <Col xs={24} sm={24} md={8} lg={8} xl={8}>
              <Form.InputNumber
                field='InfiniUnitPrice'
                label={t('单价 (USD)')}
                min={0.01}
                precision={2}
              />
            </Col>
          </Row>

          <Row gutter={{ xs: 8, sm: 16, md: 24, lg: 24, xl: 24, xxl: 24 }}>
            <Col xs={24} sm={24} md={8} lg={8} xl={8}>
              <Form.InputNumber
                field='InfiniDiscount'
                label={t('Infini 折扣率（0~1，0.98 = 9.8 折）')}
                min={0.01}
                max={1}
                step={0.01}
                precision={2}
                placeholder='1.0'
              />
            </Col>
            <Col xs={24} sm={24} md={8} lg={8} xl={8}>
              <Form.InputNumber
                field='InfiniUSDExchangeRate'
                label={t('自定义 USD/CNY 汇率')}
                min={0}
                step={0.01}
                precision={4}
                placeholder={t('0 = 沿用全局自动同步')}
              />
            </Col>
            <Col xs={24} sm={24} md={8} lg={8} xl={8}>
              <Form.InputNumber
                field='InfiniMinTopUp'
                label={t('最低充值数量')}
                min={1}
                precision={0}
              />
            </Col>
            <Col xs={24} sm={24} md={8} lg={8} xl={8}>
              <Form.Input
                field='InfiniNotifyURL'
                label={t('Webhook 地址')}
                placeholder={defaultWebhook}
              />
            </Col>
            <Col xs={24} sm={24} md={8} lg={8} xl={8}>
              <Form.Input
                field='InfiniReturnURL'
                label={t('支付完成返回地址')}
                placeholder={`${removeTrailingSlash(props.options.ServerAddress || '')}/console/topup?show_history=true`}
              />
            </Col>
            <Col xs={24} sm={24} md={8} lg={8} xl={8}>
              <Form.Input
                field='InfiniBFShopWebhookURL'
                label={t('其它站点的回调地址')}
                placeholder='https://example.com/api/v1/payments/webhook/infini'
                extraText={t(
                  '同一个商户号还替其它站点收款时填这里：本店充值记录和订阅记录都查不到的回调，会原样转给这个地址，由对方自己验签和处理；留空则不转发。',
                )}
              />
            </Col>
          </Row>

          <Button onClick={submitInfiniSetting}>{t('更新 Infini 设置')}</Button>
        </Form.Section>
      </Form>
    </Spin>
  );
}
