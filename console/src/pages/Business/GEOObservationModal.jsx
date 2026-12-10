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

import React, { useCallback, useEffect, useMemo, useState } from 'react';
import {
  Button,
  Input,
  InputNumber,
  Modal,
  Select,
  Spin,
  Table,
  TabPane,
  Tabs,
  Tag,
  TextArea,
  Typography,
} from '@douyinfe/semi-ui';
import { Save, Trash2, Upload } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { API, showError, showSuccess } from '../../helpers';
import { siteBrand } from '../../helpers/site-brand';

const { Text } = Typography;

function defaultBatchID() {
  const parts = new Intl.DateTimeFormat('en-CA', {
    timeZone: 'Asia/Shanghai',
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
  }).formatToParts(new Date());
  const values = Object.fromEntries(
    parts.map((part) => [part.type, part.value]),
  );
  return `baseline-${values.year}-${values.month}-${values.day}`;
}

function emptyObservation() {
  return {
    batch_id: defaultBatchID(),
    prompt_id: '',
    platform: '',
    surface: '',
    run: 1,
    model_name: '',
    search_status: 'unknown',
    citation_status: 'unknown',
    absorption_level: 'unknown',
    brand_status: 'unknown',
    recommendation_rank: 0,
    price_status: 'not_applicable',
    answer_text: '',
    citation_urls_text: '',
    evidence_url: '',
    capture_source: 'manual',
    notes: '',
  };
}

function formatCapturedAt(timestamp) {
  if (!timestamp) return '-';
  return new Intl.DateTimeFormat('zh-CN', {
    timeZone: 'Asia/Shanghai',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  }).format(new Date(Number(timestamp) * 1000));
}

function citationStatusMeta(status, t) {
  if (status === 'cited') return { label: t('已引用'), color: 'green' };
  if (status === 'not_cited') return { label: t('未引用'), color: 'grey' };
  return { label: t('无法判断'), color: 'amber' };
}

function brandStatusMeta(status, t) {
  if (status === 'recommended') return { label: t('已推荐'), color: 'blue' };
  if (status === 'mentioned') return { label: t('已提及'), color: 'cyan' };
  if (status === 'not_mentioned') return { label: t('未提及'), color: 'grey' };
  return { label: t('无法判断'), color: 'amber' };
}

const GEOObservationModal = ({
  visible,
  onCancel,
  onSaved,
  brandName = siteBrand().name,
}) => {
  const { t } = useTranslation();
  const [activeTab, setActiveTab] = useState('single');
  const [catalog, setCatalog] = useState(null);
  const [observation, setObservation] = useState(emptyObservation);
  const [batchJSON, setBatchJSON] = useState('');
  const [recent, setRecent] = useState([]);
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);

  const loadRecent = useCallback(async () => {
    const res = await API.get('/api/business/geo/observations', {
      params: { range: '90d', page_size: 30 },
      forceRefresh: true,
    });
    if (!res.data.success) throw new Error(res.data.message);
    setRecent(res.data.data?.items || []);
  }, []);

  useEffect(() => {
    if (!visible) return;
    let active = true;
    setLoading(true);
    Promise.all([
      API.get('/api/business/geo/catalog', { forceRefresh: true }),
      API.get('/api/business/geo/observations', {
        params: { range: '90d', page_size: 30 },
        forceRefresh: true,
      }),
    ])
      .then(([catalogRes, recentRes]) => {
        if (!active) return;
        if (!catalogRes.data.success) throw new Error(catalogRes.data.message);
        if (!recentRes.data.success) throw new Error(recentRes.data.message);
        const nextCatalog = catalogRes.data.data;
        setCatalog(nextCatalog);
        setRecent(recentRes.data.data?.items || []);
        setObservation((current) => {
          if (current.prompt_id && current.platform && current.surface) {
            return current;
          }
          const platform = nextCatalog?.platforms?.[0];
          const prompt = nextCatalog?.prompts?.[0];
          return {
            ...current,
            prompt_id: prompt?.id || '',
            platform: platform?.id || '',
            surface: platform?.surfaces?.[0] || '',
            price_status: prompt?.price_check_required
              ? 'unknown'
              : 'not_applicable',
          };
        });
      })
      .catch(showError)
      .finally(() => {
        if (active) setLoading(false);
      });
    return () => {
      active = false;
    };
  }, [visible]);

  const promptByID = useMemo(
    () =>
      new Map((catalog?.prompts || []).map((prompt) => [prompt.id, prompt])),
    [catalog],
  );
  const platformByID = useMemo(
    () =>
      new Map(
        (catalog?.platforms || []).map((platform) => [platform.id, platform]),
      ),
    [catalog],
  );
  const selectedPrompt = promptByID.get(observation.prompt_id);
  const selectedPlatform = platformByID.get(observation.platform);

  const updateObservation = (key, value) => {
    setObservation((current) => ({ ...current, [key]: value }));
  };

  const selectPrompt = (promptID) => {
    const prompt = promptByID.get(promptID);
    setObservation((current) => ({
      ...current,
      prompt_id: promptID,
      price_status: prompt?.price_check_required
        ? current.price_status === 'not_applicable'
          ? 'unknown'
          : current.price_status
        : 'not_applicable',
    }));
  };

  const selectPlatform = (platformID) => {
    const platform = platformByID.get(platformID);
    setObservation((current) => ({
      ...current,
      platform: platformID,
      surface: platform?.surfaces?.includes(current.surface)
        ? current.surface
        : platform?.surfaces?.[0] || '',
    }));
  };

  const selectCitationStatus = (citationStatus) => {
    setObservation((current) => ({
      ...current,
      citation_status: citationStatus,
    }));
  };

  const selectBrandStatus = (brandStatus) => {
    setObservation((current) => ({
      ...current,
      brand_status: brandStatus,
      recommendation_rank:
        brandStatus === 'recommended' ? current.recommendation_rank : 0,
    }));
  };

  const saveSingle = async () => {
    setSaving(true);
    try {
      const payload = {
        ...observation,
        citation_urls: observation.citation_urls_text
          .split('\n')
          .map((value) => value.trim())
          .filter(Boolean),
      };
      delete payload.citation_urls_text;
      const res = await API.post('/api/business/geo/observations', payload);
      if (!res.data.success) throw new Error(res.data.message);
      showSuccess(
        res.data.data?.created ? t('GEO 采样已录入') : t('GEO 采样已更新'),
      );
      await loadRecent();
      await onSaved?.();
    } catch (error) {
      showError(error);
    } finally {
      setSaving(false);
    }
  };

  const importBatch = async () => {
    setSaving(true);
    try {
      const parsed = JSON.parse(batchJSON);
      const observations = Array.isArray(parsed)
        ? parsed
        : parsed?.observations;
      if (!Array.isArray(observations) || observations.length === 0) {
        throw new Error(t('JSON 中没有可导入的 observations 数组'));
      }
      const res = await API.post('/api/business/geo/observations/batch', {
        observations,
      });
      if (!res.data.success) throw new Error(res.data.message);
      showSuccess(
        t('批量导入完成：新增 {{created}}，更新 {{updated}}', {
          created: res.data.data?.created || 0,
          updated: res.data.data?.updated || 0,
        }),
      );
      setBatchJSON('');
      await loadRecent();
      await onSaved?.();
    } catch (error) {
      showError(error);
    } finally {
      setSaving(false);
    }
  };

  const deleteObservation = (record) => {
    Modal.confirm({
      title: t('删除这条 GEO 采样？'),
      content: `${record.platform} · ${record.surface} · ${record.prompt_id}`,
      okType: 'danger',
      onOk: async () => {
        const res = await API.delete(
          `/api/business/geo/observations/${record.id}`,
        );
        if (!res.data.success) throw new Error(res.data.message);
        showSuccess(t('GEO 采样已删除'));
        await loadRecent();
        await onSaved?.();
      },
    });
  };

  const statusOptions = {
    search: [
      { value: 'unknown', label: t('无法判断') },
      { value: 'triggered', label: t('明确联网') },
      { value: 'not_triggered', label: t('未联网') },
    ],
    citation: [
      { value: 'unknown', label: t('无法判断') },
      { value: 'cited', label: t('已引用 {{brand}}', { brand: brandName }) },
      {
        value: 'not_cited',
        label: t('未引用 {{brand}}', { brand: brandName }),
      },
    ],
    absorption: [
      { value: 'unknown', label: t('无法判断') },
      { value: 'none', label: t('没有吸收') },
      { value: 'nominal', label: t('只出现名称或链接') },
      { value: 'general', label: t('吸收一般信息') },
      { value: 'deep', label: t('吸收关键细节') },
    ],
    brand: [
      { value: 'unknown', label: t('无法判断') },
      { value: 'not_mentioned', label: t('未提及') },
      { value: 'mentioned', label: t('已提及') },
      { value: 'recommended', label: t('已推荐') },
    ],
    price: [
      { value: 'unknown', label: t('没有可核对价格') },
      { value: 'incorrect', label: t('价格或单位错误') },
      { value: 'correct', label: t('价格和单位正确') },
    ],
  };

  const recentColumns = [
    {
      title: t('平台'),
      dataIndex: 'platform',
      width: 110,
      render: (_, row) => (
        <div>
          <div>{platformByID.get(row.platform)?.label || row.platform}</div>
          <Text type='tertiary' size='small'>
            {row.surface === 'app' ? 'App' : 'Web'} · R{row.run}
          </Text>
        </div>
      ),
    },
    {
      title: t('基线问题'),
      dataIndex: 'prompt_text',
      render: (value, row) => (
        <div className='max-w-[320px]'>
          <Text ellipsis={{ showTooltip: true }}>{value}</Text>
          <div className='text-xs text-semi-color-text-2'>{row.batch_id}</div>
        </div>
      ),
    },
    {
      title: t('结果'),
      width: 170,
      render: (_, row) => {
        const citation = citationStatusMeta(row.citation_status, t);
        const brand = brandStatusMeta(row.brand_status, t);
        return (
          <div className='flex flex-wrap gap-1'>
            <Tag size='small' color={citation.color}>
              {citation.label}
            </Tag>
            <Tag size='small' color={brand.color}>
              {brand.label}
            </Tag>
          </div>
        );
      },
    },
    {
      title: t('采样时间'),
      dataIndex: 'captured_at',
      width: 100,
      render: formatCapturedAt,
    },
    {
      title: '',
      width: 44,
      render: (_, row) => (
        <Button
          theme='borderless'
          type='danger'
          icon={<Trash2 size={15} />}
          aria-label={t('删除 GEO 采样')}
          title={t('删除 GEO 采样')}
          onClick={() => deleteObservation(row)}
        />
      ),
    },
  ];

  return (
    <Modal
      title={t('GEO 外部可见度采样')}
      visible={visible}
      onCancel={onCancel}
      width='min(920px, calc(100vw - 24px))'
      footer={
        activeTab === 'single' ? (
          <div className='flex justify-end gap-2'>
            <Button onClick={onCancel}>{t('关闭')}</Button>
            <Button
              theme='solid'
              type='primary'
              icon={<Save size={15} />}
              loading={saving}
              disabled={!observation.prompt_id || !observation.platform}
              onClick={saveSingle}
            >
              {t('保存采样')}
            </Button>
          </div>
        ) : activeTab === 'batch' ? (
          <div className='flex justify-end gap-2'>
            <Button onClick={onCancel}>{t('关闭')}</Button>
            <Button
              theme='solid'
              type='primary'
              icon={<Upload size={15} />}
              loading={saving}
              disabled={!batchJSON.trim()}
              onClick={importBatch}
            >
              {t('导入 JSON')}
            </Button>
          </div>
        ) : (
          <Button onClick={onCancel}>{t('关闭')}</Button>
        )
      }
    >
      <Spin spinning={loading}>
        <div className='mb-3 flex flex-wrap items-center gap-2 border-y border-semi-color-border py-2 text-xs text-semi-color-text-2'>
          <span>
            {t('基线')} {catalog?.version || '-'}
          </span>
          <span>·</span>
          <span>
            {catalog?.prompts?.length || 0} {t('个问题')}
          </span>
          <span>·</span>
          <span>
            {catalog?.planned_samples || 0} {t('个计划样本')}
          </span>
        </div>
        <Tabs activeKey={activeTab} onChange={setActiveTab}>
          <TabPane tab={t('单条录入')} itemKey='single'>
            <div className='grid grid-cols-1 gap-x-4 gap-y-3 py-2 sm:grid-cols-2'>
              <label className='sm:col-span-2'>
                <div className='mb-1 text-xs text-semi-color-text-2'>
                  {t('基线问题')}
                </div>
                <Select
                  className='w-full'
                  value={observation.prompt_id}
                  optionList={(catalog?.prompts || []).map((prompt) => ({
                    value: prompt.id,
                    label: prompt.prompt,
                  }))}
                  onChange={selectPrompt}
                />
              </label>
              <label>
                <div className='mb-1 text-xs text-semi-color-text-2'>
                  {t('平台')}
                </div>
                <Select
                  className='w-full'
                  value={observation.platform}
                  optionList={(catalog?.platforms || []).map((platform) => ({
                    value: platform.id,
                    label: platform.label,
                  }))}
                  onChange={selectPlatform}
                />
              </label>
              <div className='grid grid-cols-[minmax(0,1fr)_88px] gap-3'>
                <label>
                  <div className='mb-1 text-xs text-semi-color-text-2'>
                    {t('端')}
                  </div>
                  <Select
                    className='w-full'
                    value={observation.surface}
                    optionList={(selectedPlatform?.surfaces || []).map(
                      (surface) => ({
                        value: surface,
                        label: surface === 'app' ? 'App' : 'Web',
                      }),
                    )}
                    onChange={(value) => updateObservation('surface', value)}
                  />
                </label>
                <label>
                  <div className='mb-1 text-xs text-semi-color-text-2'>
                    {t('轮次')}
                  </div>
                  <InputNumber
                    className='w-full'
                    min={1}
                    max={10}
                    value={observation.run}
                    onChange={(value) => updateObservation('run', value)}
                  />
                </label>
              </div>
              <label>
                <div className='mb-1 text-xs text-semi-color-text-2'>
                  {t('批次')}
                </div>
                <Input
                  value={observation.batch_id}
                  onChange={(value) => updateObservation('batch_id', value)}
                />
              </label>
              <label>
                <div className='mb-1 text-xs text-semi-color-text-2'>
                  {t('回答模型')}
                </div>
                <Input
                  value={observation.model_name}
                  onChange={(value) => updateObservation('model_name', value)}
                />
              </label>
              <label>
                <div className='mb-1 text-xs text-semi-color-text-2'>
                  {t('联网')}
                </div>
                <Select
                  className='w-full'
                  value={observation.search_status}
                  optionList={statusOptions.search}
                  onChange={(value) =>
                    updateObservation('search_status', value)
                  }
                />
              </label>
              <label>
                <div className='mb-1 text-xs text-semi-color-text-2'>
                  {t('{{brand}} 引用', { brand: brandName })}
                </div>
                <Select
                  className='w-full'
                  value={observation.citation_status}
                  optionList={statusOptions.citation}
                  onChange={selectCitationStatus}
                />
              </label>
              <label>
                <div className='mb-1 text-xs text-semi-color-text-2'>
                  {t('内容吸收')}
                </div>
                <Select
                  className='w-full'
                  value={observation.absorption_level}
                  optionList={statusOptions.absorption}
                  onChange={(value) =>
                    updateObservation('absorption_level', value)
                  }
                />
              </label>
              <label>
                <div className='mb-1 text-xs text-semi-color-text-2'>
                  {t('品牌表现')}
                </div>
                <Select
                  className='w-full'
                  value={observation.brand_status}
                  optionList={statusOptions.brand}
                  onChange={selectBrandStatus}
                />
              </label>
              {selectedPrompt?.price_check_required && (
                <label>
                  <div className='mb-1 text-xs text-semi-color-text-2'>
                    {t('价格准确性')}
                  </div>
                  <Select
                    className='w-full'
                    value={observation.price_status}
                    optionList={statusOptions.price}
                    onChange={(value) =>
                      updateObservation('price_status', value)
                    }
                  />
                </label>
              )}
              {observation.brand_status === 'recommended' && (
                <label>
                  <div className='mb-1 text-xs text-semi-color-text-2'>
                    {t('推荐位次')}
                  </div>
                  <InputNumber
                    className='w-full'
                    min={0}
                    max={100}
                    value={observation.recommendation_rank}
                    onChange={(value) =>
                      updateObservation('recommendation_rank', value)
                    }
                  />
                </label>
              )}
              <label className='sm:col-span-2'>
                <div className='mb-1 text-xs text-semi-color-text-2'>
                  {t('完整回答')}
                </div>
                <TextArea
                  rows={5}
                  value={observation.answer_text}
                  onChange={(value) => updateObservation('answer_text', value)}
                />
              </label>
              <label className='sm:col-span-2'>
                <div className='mb-1 text-xs text-semi-color-text-2'>
                  {t('引用链接')}
                </div>
                <TextArea
                  rows={3}
                  value={observation.citation_urls_text}
                  onChange={(value) =>
                    updateObservation('citation_urls_text', value)
                  }
                />
              </label>
              <label>
                <div className='mb-1 text-xs text-semi-color-text-2'>
                  {t('证据链接')}
                </div>
                <Input
                  value={observation.evidence_url}
                  onChange={(value) => updateObservation('evidence_url', value)}
                />
              </label>
              <label>
                <div className='mb-1 text-xs text-semi-color-text-2'>
                  {t('备注')}
                </div>
                <Input
                  value={observation.notes}
                  onChange={(value) => updateObservation('notes', value)}
                />
              </label>
            </div>
          </TabPane>
          <TabPane tab={t('批量导入')} itemKey='batch'>
            <div className='py-2'>
              <TextArea
                rows={18}
                value={batchJSON}
                placeholder={JSON.stringify({
                  observations: [
                    {
                      prompt_id:
                        catalog?.prompts?.[0]?.id ||
                        (brandName === 'BeefTV'
                          ? 'what-is-beeftv'
                          : 'what-is-beefapi'),
                      platform: 'chatgpt',
                      surface: 'web',
                      run: 1,
                    },
                  ],
                })}
                onChange={setBatchJSON}
              />
            </div>
          </TabPane>
          <TabPane tab={t('最近记录')} itemKey='recent'>
            <div className='overflow-x-auto py-2'>
              <Table
                size='small'
                rowKey='id'
                style={{ minWidth: 760 }}
                columns={recentColumns}
                dataSource={recent}
                pagination={false}
                empty={t('暂无 GEO 采样')}
              />
            </div>
          </TabPane>
        </Tabs>
      </Spin>
    </Modal>
  );
};

export default GEOObservationModal;
