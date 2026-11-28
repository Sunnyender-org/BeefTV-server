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
import {
  Button,
  Col,
  Form,
  Row,
  Select,
  Spin,
  Space,
  TextArea,
} from '@douyinfe/semi-ui';
import {
  compareObjects,
  API,
  showError,
  showSuccess,
  showWarning,
} from '../../../helpers';
import { useTranslation } from 'react-i18next';

const roleOptions = [
  { label: '普通用户', value: '1' },
  { label: '高级用户', value: '2' },
  { label: '管理员', value: '10' },
  { label: '超级管理员', value: '100' },
];

function parseSensitiveWordsByRole(value) {
  if (!value) return {};
  try {
    const parsed = JSON.parse(value);
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed))
      return {};
    return Object.fromEntries(
      Object.entries(parsed).map(([role, words]) => [
        role,
        typeof words === 'string' ? words : '',
      ]),
    );
  } catch {
    return {};
  }
}

function stringifySensitiveWordsByRole(value) {
  return JSON.stringify(value || {});
}

export default function SettingsSensitiveWords(props) {
  const { t } = useTranslation();
  const [loading, setLoading] = useState(false);
  const [selectedRole, setSelectedRole] = useState('2');
  const [inputs, setInputs] = useState({
    CheckSensitiveEnabled: false,
    CheckSensitiveOnPromptEnabled: false,
    SensitiveWords: '',
    SensitiveWordsByRole: '',
    SensitiveSystemPromptEnabled: false,
    SensitiveSystemPromptOverrideEnabled: true,
    SensitiveSystemPromptGroups: '',
    SensitiveSystemPrompt: '',
  });
  const refForm = useRef();
  const [inputsRow, setInputsRow] = useState(inputs);
  const roleWordsMap = parseSensitiveWordsByRole(inputs.SensitiveWordsByRole);
  const selectedRoleHasOverride =
    selectedRole &&
    Object.prototype.hasOwnProperty.call(roleWordsMap, selectedRole);
  const selectedRoleWords = selectedRoleHasOverride
    ? roleWordsMap[selectedRole]
    : '';

  function onSubmit() {
    const updateArray = compareObjects(inputs, inputsRow);
    if (!updateArray.length) return showWarning(t('你似乎并没有修改什么'));
    const requestQueue = updateArray.map((item) => {
      let value = '';
      if (typeof inputs[item.key] === 'boolean') {
        value = String(inputs[item.key]);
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
        currentInputs[key] = props.options[key];
      }
    }
    setInputs(currentInputs);
    setInputsRow(structuredClone(currentInputs));
    refForm.current.setValues(currentInputs);
  }, [props.options]);

  function updateSelectedRoleWords(value) {
    if (!selectedRole) return;
    const nextRoleWords = {
      ...roleWordsMap,
      [selectedRole]: value,
    };
    setInputs({
      ...inputs,
      SensitiveWordsByRole: stringifySensitiveWordsByRole(nextRoleWords),
    });
  }

  function deleteSelectedRoleOverride() {
    if (!selectedRole) return;
    const nextRoleWords = { ...roleWordsMap };
    delete nextRoleWords[selectedRole];
    setInputs({
      ...inputs,
      SensitiveWordsByRole: stringifySensitiveWordsByRole(nextRoleWords),
    });
  }

  return (
    <>
      <Spin spinning={loading}>
        <Form
          values={inputs}
          getFormApi={(formAPI) => (refForm.current = formAPI)}
          style={{ marginBottom: 15 }}
        >
          <Form.Section text={t('屏蔽词过滤设置')}>
            <Row gutter={16}>
              <Col xs={24} sm={12} md={8} lg={8} xl={8}>
                <Form.Switch
                  field={'CheckSensitiveEnabled'}
                  label={t('启用屏蔽词过滤功能')}
                  size='default'
                  checkedText={'｜'}
                  uncheckedText={'〇'}
                  onChange={(value) => {
                    setInputs({
                      ...inputs,
                      CheckSensitiveEnabled: value,
                    });
                  }}
                />
              </Col>
              <Col xs={24} sm={12} md={8} lg={8} xl={8}>
                <Form.Switch
                  field={'CheckSensitiveOnPromptEnabled'}
                  label={t('启用 Prompt 检查')}
                  size='default'
                  checkedText={'｜'}
                  uncheckedText={'〇'}
                  onChange={(value) =>
                    setInputs({
                      ...inputs,
                      CheckSensitiveOnPromptEnabled: value,
                    })
                  }
                />
              </Col>
            </Row>
            <Row>
              <Col xs={24} sm={12} md={8} lg={8} xl={8}>
                <Form.TextArea
                  label={t('全局屏蔽词列表')}
                  extraText={t('一行一个屏蔽词，不需要符号分割')}
                  placeholder={t('一行一个屏蔽词，不需要符号分割')}
                  field={'SensitiveWords'}
                  onChange={(value) =>
                    setInputs({
                      ...inputs,
                      SensitiveWords: value,
                    })
                  }
                  style={{ fontFamily: 'JetBrains Mono, Consolas' }}
                  autosize={{ minRows: 6, maxRows: 12 }}
                />
              </Col>
            </Row>
            <Row gutter={16}>
              <Col xs={24} sm={12} md={8} lg={8} xl={8}>
                <div style={{ marginBottom: 4, fontWeight: 600 }}>
                  {t('角色覆盖')}
                </div>
                <Space align='center' wrap>
                  <Select
                    value={selectedRole}
                    optionList={roleOptions.map((role) => ({
                      ...role,
                      label: t(role.label),
                    }))}
                    placeholder={t('选择角色')}
                    onChange={(value) => setSelectedRole(value)}
                    style={{ minWidth: 220 }}
                  />
                  <Button
                    type='tertiary'
                    disabled={!selectedRole || !selectedRoleHasOverride}
                    onClick={deleteSelectedRoleOverride}
                  >
                    {t('删除覆盖')}
                  </Button>
                  <Button
                    type='tertiary'
                    disabled={
                      !selectedRole ||
                      (selectedRoleHasOverride && selectedRoleWords === '')
                    }
                    onClick={() => updateSelectedRoleWords('')}
                  >
                    {t('设为空覆盖')}
                  </Button>
                </Space>
              </Col>
              <Col xs={24} sm={24} md={16} lg={16} xl={16}>
                <div style={{ marginBottom: 4, fontWeight: 600 }}>
                  {selectedRole
                    ? `${t(roleOptions.find((role) => role.value === selectedRole)?.label || '角色')} ${t('屏蔽词列表')}`
                    : t('角色屏蔽词列表')}
                </div>
                <TextArea
                  value={selectedRoleWords}
                  disabled={!selectedRole}
                  placeholder={t('一行一个屏蔽词，不需要符号分割')}
                  onChange={updateSelectedRoleWords}
                  style={{ fontFamily: 'JetBrains Mono, Consolas' }}
                  autosize={{ minRows: 4, maxRows: 10 }}
                />
                <div
                  style={{
                    color: 'var(--semi-color-text-2)',
                    fontSize: 12,
                    marginTop: 4,
                  }}
                >
                  {t(
                    '配置后该角色使用这里的词表覆盖全局；留空保存表示该角色不使用屏蔽词',
                  )}
                </div>
              </Col>
            </Row>
            <Row gutter={16}>
              <Col xs={24} sm={12} md={8} lg={8} xl={8}>
                <Form.Switch
                  field={'SensitiveSystemPromptEnabled'}
                  label={t('启用安全系统提示词注入')}
                  size='default'
                  checkedText={'｜'}
                  uncheckedText={'〇'}
                  onChange={(value) => {
                    setInputs({
                      ...inputs,
                      SensitiveSystemPromptEnabled: value,
                    });
                  }}
                />
              </Col>
              <Col xs={24} sm={12} md={8} lg={8} xl={8}>
                <Form.Switch
                  field={'SensitiveSystemPromptOverrideEnabled'}
                  label={t('前置合并已有系统提示词')}
                  extraText={t(
                    '开启后会把安全提示词放在已有 system prompt 前面，不删除原提示词',
                  )}
                  size='default'
                  checkedText={'｜'}
                  uncheckedText={'〇'}
                  onChange={(value) => {
                    setInputs({
                      ...inputs,
                      SensitiveSystemPromptOverrideEnabled: value,
                    });
                  }}
                />
              </Col>
            </Row>
            <Row gutter={16}>
              <Col xs={24} sm={12} md={8} lg={8} xl={8}>
                <Form.TextArea
                  label={t('注入分组')}
                  extraText={t(
                    '一行一个分组，支持逗号分隔；填写 * 表示全部分组',
                  )}
                  placeholder={'gpt-vip\ncodex'}
                  field={'SensitiveSystemPromptGroups'}
                  onChange={(value) =>
                    setInputs({
                      ...inputs,
                      SensitiveSystemPromptGroups: value,
                    })
                  }
                  style={{ fontFamily: 'JetBrains Mono, Consolas' }}
                  autosize={{ minRows: 3, maxRows: 8 }}
                />
              </Col>
              <Col xs={24} sm={24} md={16} lg={16} xl={16}>
                <Form.TextArea
                  label={t('安全系统提示词')}
                  extraText={t(
                    '只在匹配分组的 relay 请求中注入；不会写入用户原始请求',
                  )}
                  field={'SensitiveSystemPrompt'}
                  onChange={(value) =>
                    setInputs({
                      ...inputs,
                      SensitiveSystemPrompt: value,
                    })
                  }
                  style={{ fontFamily: 'JetBrains Mono, Consolas' }}
                  autosize={{ minRows: 6, maxRows: 14 }}
                />
              </Col>
            </Row>
            <Row>
              <Button size='default' onClick={onSubmit}>
                {t('保存屏蔽词过滤设置')}
              </Button>
            </Row>
          </Form.Section>
        </Form>
      </Spin>
    </>
  );
}
