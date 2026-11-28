/*
Copyright (C) 2025 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/

import React, { useEffect, useState, useRef } from 'react';
import { Button, Col, Form, Row, Spin } from '@douyinfe/semi-ui';
import { useTranslation } from 'react-i18next';
import {
  compareObjects,
  API,
  showError,
  showSuccess,
  showWarning,
  renderQuotaWithPrompt,
} from '../../../helpers';

export default function SettingsCreditLimit(props) {
  const { t } = useTranslation();
  const [loading, setLoading] = useState(false);
  const artifactStorageLimitKey = 'quota_setting.artifact_storage_limit_bytes';
  const [inputs, setInputs] = useState({
    QuotaForNewUser: '',
    PreConsumedQuota: '',
    QuotaForInviter: '',
    QuotaForInvitee: '',
    QuotaForInviterRate: '',
    QuotaForInviterRateGlobal: '',
    QuotaForInviterRateEnterprise: '',
    'quota_setting.enable_free_model_pre_consume': true,
    [artifactStorageLimitKey]: '1024',
    'quota_setting.enable_subscription_wallet_fallback': false,
  });
  const refForm = useRef();
  const [inputsRow, setInputsRow] = useState(inputs);

  function onSubmit() {
    const updateArray = compareObjects(inputs, inputsRow);
    if (!updateArray.length) return showWarning(t('你似乎并没有修改什么'));
    const requestQueue = updateArray.map((item) => {
      let value = '';
      if (typeof inputs[item.key] === 'boolean') {
        value = String(inputs[item.key]);
      } else if (item.key === artifactStorageLimitKey) {
        value = String(
          Math.max(0, Number(inputs[item.key] || 0)) * 1024 * 1024,
        );
      } else {
        value = inputs[item.key];
      }
      return API.put('/api/option/', {
        key: item.key,
        value,
      });
    });
    setLoading(true);
    Promise.all(requestQueue)
      .then((res) => {
        if (requestQueue.length === 1) {
          if (res.includes(undefined)) return;
        } else if (requestQueue.length > 1) {
          if (res.includes(undefined))
            return showError(t('部分保存失败，请重试'));
        }
        showSuccess(t('保存成功'));
        props.refresh();
      })
      .catch(() => {
        showError(t('保存失败，请重试'));
      })
      .finally(() => {
        setLoading(false);
      });
  }

  useEffect(() => {
    const currentInputs = {};
    for (let key in props.options) {
      if (Object.keys(inputs).includes(key)) {
        if (key === artifactStorageLimitKey) {
          currentInputs[key] = String(
            Math.floor(Number(props.options[key] || 0) / 1024 / 1024),
          );
        } else {
          currentInputs[key] = props.options[key];
        }
      }
    }
    setInputs(currentInputs);
    setInputsRow(structuredClone(currentInputs));
    refForm.current.setValues(currentInputs);
  }, [props.options]);
  return (
    <>
      <Spin spinning={loading}>
        <Form
          values={inputs}
          getFormApi={(formAPI) => (refForm.current = formAPI)}
          style={{ marginBottom: 15 }}
        >
          <Form.Section text={t('额度设置')}>
            <Row gutter={16}>
              <Col xs={24} sm={12} md={8} lg={8} xl={8}>
                <Form.InputNumber
                  label={t('新用户初始额度')}
                  field={'QuotaForNewUser'}
                  step={1}
                  min={0}
                  suffix={'Token'}
                  extraText={renderQuotaWithPrompt(
                    Number(inputs.QuotaForNewUser || 0),
                  )}
                  placeholder={''}
                  onChange={(value) =>
                    setInputs({
                      ...inputs,
                      QuotaForNewUser: String(value),
                    })
                  }
                />
              </Col>
              <Col xs={24} sm={12} md={8} lg={8} xl={8}>
                <Form.InputNumber
                  label={t('请求预扣费额度')}
                  field={'PreConsumedQuota'}
                  step={1}
                  min={0}
                  suffix={'Token'}
                  extraText={
                    (renderQuotaWithPrompt(
                      Number(inputs.PreConsumedQuota || 0),
                    ) || '') +
                    (renderQuotaWithPrompt(Number(inputs.PreConsumedQuota || 0))
                      ? '  '
                      : '') +
                    t('请求结束后多退少补')
                  }
                  placeholder={''}
                  onChange={(value) =>
                    setInputs({
                      ...inputs,
                      PreConsumedQuota: String(value),
                    })
                  }
                />
              </Col>
              <Col xs={24} sm={12} md={8} lg={8} xl={8}>
                <Form.InputNumber
                  label={t('邀请新用户奖励额度')}
                  field={'QuotaForInviter'}
                  step={1}
                  min={0}
                  suffix={'Token'}
                  extraText={renderQuotaWithPrompt(
                    Number(inputs.QuotaForInviter || 0),
                  )}
                  placeholder={t('例如：2000')}
                  onChange={(value) =>
                    setInputs({
                      ...inputs,
                      QuotaForInviter: String(value),
                    })
                  }
                />
              </Col>
            </Row>
            <Row gutter={16}>
              <Col xs={24} sm={12} md={8} lg={8} xl={6}>
                <Form.InputNumber
                  label={t('新用户使用邀请码奖励额度')}
                  field={'QuotaForInvitee'}
                  step={1}
                  min={0}
                  suffix={'Token'}
                  extraText={renderQuotaWithPrompt(
                    Number(inputs.QuotaForInvitee || 0),
                  )}
                  placeholder={t('例如：1000')}
                  onChange={(value) =>
                    setInputs({
                      ...inputs,
                      QuotaForInvitee: String(value),
                    })
                  }
                />
              </Col>
              <Col xs={24} sm={12} md={8} lg={8} xl={8}>
                <Form.InputNumber
                  label={t('邀请充值返佣比例')}
                  field={'QuotaForInviterRate'}
                  step={0.01}
                  min={0}
                  max={1}
                  precision={4}
                  suffix={''}
                  extraText={t(
                    '国内站：被邀请人每次充值，邀请人按此比例获得返佣（0.10 = 10%）。填 0 关闭。',
                  )}
                  placeholder={t('例如：0.10')}
                  onChange={(value) =>
                    setInputs({
                      ...inputs,
                      QuotaForInviterRate: String(value),
                    })
                  }
                />
              </Col>
              <Col xs={24} sm={12} md={8} lg={8} xl={8}>
                <Form.InputNumber
                  label={t('海外站邀请返佣比例')}
                  field={'QuotaForInviterRateGlobal'}
                  step={0.01}
                  min={0}
                  max={1}
                  precision={4}
                  extraText={t(
                    '海外站按对方实际支付金额计算。默认 0.10。填 0 关闭。',
                  )}
                  placeholder={t('例如：0.10')}
                  onChange={(value) =>
                    setInputs({
                      ...inputs,
                      QuotaForInviterRateGlobal: String(value),
                    })
                  }
                />
              </Col>
              <Col xs={24} sm={12} md={8} lg={8} xl={8}>
                <Form.InputNumber
                  label={t('企业站邀请返佣比例')}
                  field={'QuotaForInviterRateEnterprise'}
                  step={0.01}
                  min={0}
                  max={1}
                  precision={4}
                  extraText={t(
                    '企业站按对方实际支付金额计算。默认 0.10。填 0 关闭。',
                  )}
                  placeholder={t('例如：0.10')}
                  onChange={(value) =>
                    setInputs({
                      ...inputs,
                      QuotaForInviterRateEnterprise: String(value),
                    })
                  }
                />
              </Col>
            </Row>
            <Row>
              <Col>
                <Form.Switch
                  label={t('对免费模型启用预消耗')}
                  field={'quota_setting.enable_free_model_pre_consume'}
                  extraText={t(
                    '开启后，对免费模型（倍率为0，或者价格为0）的模型也会预消耗额度',
                  )}
                  onChange={(value) =>
                    setInputs({
                      ...inputs,
                      'quota_setting.enable_free_model_pre_consume': value,
                    })
                  }
                />
              </Col>
            </Row>
            <Row gutter={16}>
              <Col xs={24} sm={12} md={8} lg={8} xl={8}>
                <Form.InputNumber
                  label={t('用户产物存储上限')}
                  field={artifactStorageLimitKey}
                  step={100}
                  min={0}
                  precision={0}
                  suffix={'MB'}
                  extraText={t(
                    '限制普通用户在线生成的图片、PPT 等产物的存储总大小，单位为 MB。填 0 表示不限制。',
                  )}
                  placeholder={t('例如：1024')}
                  onChange={(value) =>
                    setInputs({
                      ...inputs,
                      [artifactStorageLimitKey]: String(value),
                    })
                  }
                />
              </Col>
            </Row>
            <Row>
              <Col>
                <Form.Switch
                  label={t('月卡额度优先消耗（用尽后扣账户余额）')}
                  field={'quota_setting.enable_subscription_wallet_fallback'}
                  extraText={t(
                    '开启后，计费偏好为「订阅优先」的用户每次请求会先消耗订阅（月卡）当日剩余额度，不足部分自动从账户余额扣除；关闭时维持原有的二选一行为',
                  )}
                  onChange={(value) =>
                    setInputs({
                      ...inputs,
                      'quota_setting.enable_subscription_wallet_fallback':
                        value,
                    })
                  }
                />
              </Col>
            </Row>

            <Row>
              <Button size='default' onClick={onSubmit}>
                {t('保存额度设置')}
              </Button>
            </Row>
          </Form.Section>
        </Form>
      </Spin>
    </>
  );
}
