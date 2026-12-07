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

import React, { useState } from 'react';
import { Modal, Radio, RadioGroup } from '@douyinfe/semi-ui';
import { useTranslation } from 'react-i18next';
import ModelPricingEditor from './components/ModelPricingEditor';
import ModelRatioSettings from './ModelRatioSettings';
import OfficialModelPriceSettings from './OfficialModelPriceSettings';
import EnterprisePricingDisplaySettings from './EnterprisePricingDisplaySettings';
import GlobalUSDPricebookSettings from './GlobalUSDPricebookSettings';
import EnterpriseCNYPricebookSettings from './EnterpriseCNYPricebookSettings';
import VideoPriceLadderSettings from './VideoPriceLadderSettings';
import LongContextTierSettings from './LongContextTierSettings';

export default function ModelPricingCombined({ options, refresh }) {
  const { t } = useTranslation();
  const [editMode, setEditMode] = useState('visual');
  const [enterpriseDirty, setEnterpriseDirty] = useState(false);
  const [enterpriseJump, setEnterpriseJump] = useState(null);
  const openEnterpriseVideo = () => {
    setEnterpriseJump({ category: 'video', nonce: Date.now() });
    setEditMode('enterprise-cny');
  };
  const changeMode = (next) => {
    if (next === editMode) return;
    if (editMode === 'enterprise-cny' && enterpriseDirty) {
      Modal.confirm({
        title: t('放弃未保存的价格修改？'),
        content: t('切换编辑页会丢弃当前未保存的企业价格。'),
        okText: t('放弃修改'),
        cancelText: t('取消'),
        onOk: () => {
          setEnterpriseDirty(false);
          setEnterpriseJump(null);
          setEditMode(next);
        },
      });
    } else {
      setEnterpriseJump(null);
      setEditMode(next);
    }
  };

  return (
    <div>
      <div style={{ marginTop: 12, marginBottom: 16 }}>
        <RadioGroup
          type='button'
          size='small'
          value={editMode}
          onChange={(e) => changeMode(e.target.value)}
        >
          <Radio value='visual'>{t('可视化编辑')}</Radio>
          <Radio value='manual'>{t('手动编辑')}</Radio>
          <Radio value='official'>{t('官方价对比')}</Radio>
          <Radio value='pricing-display'>{t('价格页分类与排序')}</Radio>
          <Radio value='global-usd'>海外站价格</Radio>
          <Radio value='enterprise-cny'>{t('企业站价格')}</Radio>
          <Radio value='video'>{t('视频模型价格')}</Radio>
          <Radio value='long-context'>{t('长上下文加价')}</Radio>
        </RadioGroup>
      </div>
      {editMode === 'visual' ? (
        <ModelPricingEditor options={options} refresh={refresh} />
      ) : editMode === 'manual' ? (
        <ModelRatioSettings options={options} refresh={refresh} />
      ) : editMode === 'official' ? (
        <OfficialModelPriceSettings options={options} refresh={refresh} />
      ) : editMode === 'pricing-display' ? (
        <EnterprisePricingDisplaySettings options={options} refresh={refresh} />
      ) : editMode === 'global-usd' ? (
        <GlobalUSDPricebookSettings options={options} refresh={refresh} />
      ) : editMode === 'enterprise-cny' ? (
        <EnterpriseCNYPricebookSettings
          onDirtyChange={setEnterpriseDirty}
          categoryJump={enterpriseJump}
        />
      ) : editMode === 'long-context' ? (
        <LongContextTierSettings options={options} refresh={refresh} />
      ) : (
        <VideoPriceLadderSettings
          options={options}
          refresh={refresh}
          onOpenEnterpriseVideo={openEnterpriseVideo}
        />
      )}
    </div>
  );
}
