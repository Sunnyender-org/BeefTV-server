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
  Banner,
  Button,
  Col,
  Form,
  InputNumber,
  Row,
  Spin,
  Progress,
  Descriptions,
  Tag,
  Popconfirm,
  RadioGroup,
  Radio,
  Typography,
} from '@douyinfe/semi-ui';
import {
  compareObjects,
  API,
  showError,
  showSuccess,
  showWarning,
} from '../../../helpers';
import { useTranslation } from 'react-i18next';

const { Text } = Typography;

// 格式化字节大小
function formatBytes(bytes, decimals = 2) {
  if (bytes === null || bytes === undefined || isNaN(bytes)) return '0 Bytes';
  if (bytes === 0) return '0 Bytes';
  if (bytes < 0) return '-' + formatBytes(-bytes, decimals);
  const k = 1024;
  const dm = decimals < 0 ? 0 : decimals;
  const sizes = ['Bytes', 'KB', 'MB', 'GB', 'TB'];
  const i = Math.floor(Math.log(bytes) / Math.log(k));
  if (i < 0 || i >= sizes.length) return bytes + ' Bytes';
  return parseFloat((bytes / Math.pow(k, i)).toFixed(dm)) + ' ' + sizes[i];
}

export default function SettingsPerformance(props) {
  const { t } = useTranslation();
  const [loading, setLoading] = useState(false);
  const [statsLoading, setStatsLoading] = useState(false);
  const [stats, setStats] = useState(null);
  const [inputs, setInputs] = useState({
    'performance_setting.disk_cache_enabled': false,
    'performance_setting.disk_cache_threshold_mb': 10,
    'performance_setting.disk_cache_max_size_mb': 1024,
    'performance_setting.disk_cache_path': '',
    'performance_setting.relay_ingress_limit_enabled': true,
    'performance_setting.relay_ingress_rate_per_second': 200,
    'performance_setting.relay_ingress_burst': 600,
    'performance_setting.relay_ingress_max_concurrent_per_ip': 1000,
    'performance_setting.relay_user_concurrency_enabled': true,
    'performance_setting.relay_default_max_concurrent_per_user': 50,
    'performance_setting.managed_image_async_concurrency': 500,
    'performance_setting.image_receipt_spool_slots': 500,
    'performance_setting.video_inflight_global_limit': 300,
    'performance_setting.video_inflight_per_user_limit': 0,
    'performance_setting.relay_global_concurrency_shadow_limit': 0,
    'performance_setting.relay_media_limit_enabled': true,
    'performance_setting.relay_media_soft_image_limit': 32,
    'performance_setting.relay_media_hard_image_limit': 64,
    'performance_setting.relay_media_soft_size_mb': 48,
    'performance_setting.relay_media_hard_size_mb': 96,
    'performance_setting.relay_media_max_inflight_mb': 192,
    'performance_setting.monitor_enabled': false,
    'performance_setting.monitor_cpu_threshold': 90,
    'performance_setting.monitor_memory_threshold': 90,
    'performance_setting.monitor_disk_threshold': 95,
  });
  const refForm = useRef();
  const [inputsRow, setInputsRow] = useState(inputs);
  const [logInfo, setLogInfo] = useState(null);
  const [logCleanupMode, setLogCleanupMode] = useState('by_count');
  const [logCleanupValue, setLogCleanupValue] = useState(10);
  const [logCleanupLoading, setLogCleanupLoading] = useState(false);

  function handleFieldChange(fieldName) {
    return (value) => {
      setInputs((inputs) => ({ ...inputs, [fieldName]: value }));
    };
  }

  function onSubmit() {
    const updateArray = compareObjects(inputs, inputsRow);
    if (!updateArray.length) return showWarning(t('你似乎并没有修改什么'));
    const requestQueue = updateArray.map((item) => {
      let value = '';
      if (typeof inputs[item.key] === 'boolean') {
        value = String(inputs[item.key]);
      } else {
        value = String(inputs[item.key]);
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
        fetchStats();
      })
      .catch(() => {
        showError(t('保存失败，请重试'));
      })
      .finally(() => {
        setLoading(false);
      });
  }

  async function fetchStats() {
    setStatsLoading(true);
    try {
      const res = await API.get('/api/performance/stats');
      if (res.data.success) {
        setStats(res.data.data);
      }
    } catch (error) {
      console.error('Failed to fetch performance stats:', error);
    } finally {
      setStatsLoading(false);
    }
  }

  async function clearDiskCache() {
    try {
      const res = await API.delete('/api/performance/disk_cache');
      if (res.data.success) {
        showSuccess(t('磁盘缓存已清理'));
        fetchStats();
      } else {
        showError(res.data.message || t('清理失败'));
      }
    } catch (error) {
      showError(t('清理失败'));
    }
  }

  async function resetStats() {
    try {
      const res = await API.post('/api/performance/reset_stats');
      if (res.data.success) {
        showSuccess(t('统计已重置'));
        fetchStats();
      }
    } catch (error) {
      showError(t('重置失败'));
    }
  }

  async function forceGC() {
    try {
      const res = await API.post('/api/performance/gc');
      if (res.data.success) {
        showSuccess(t('GC 已执行'));
        fetchStats();
      }
    } catch (error) {
      showError(t('GC 执行失败'));
    }
  }

  async function fetchLogInfo() {
    try {
      const res = await API.get('/api/performance/logs');
      if (res.data.success) {
        setLogInfo(res.data.data);
      }
    } catch (error) {
      console.error('Failed to fetch log info:', error);
    }
  }

  async function cleanupLogFiles() {
    if (
      logCleanupValue == null ||
      isNaN(logCleanupValue) ||
      logCleanupValue < 1
    ) {
      showError(t('请输入有效的数值'));
      return;
    }
    setLogCleanupLoading(true);
    try {
      const res = await API.delete(
        `/api/performance/logs?mode=${logCleanupMode}&value=${logCleanupValue}`,
      );
      if (res.data.success) {
        const { deleted_count, freed_bytes } = res.data.data;
        showSuccess(
          t('已清理 {{count}} 个日志文件，释放 {{size}}', {
            count: deleted_count,
            size: formatBytes(freed_bytes),
          }),
        );
      } else {
        showError(res.data.message || t('清理失败'));
      }
      fetchLogInfo();
    } catch (error) {
      showError(t('清理失败'));
    } finally {
      setLogCleanupLoading(false);
    }
  }

  useEffect(() => {
    const currentInputs = {};
    for (let key in props.options) {
      if (Object.keys(inputs).includes(key)) {
        if (typeof inputs[key] === 'boolean') {
          currentInputs[key] =
            props.options[key] === 'true' || props.options[key] === true;
        } else if (typeof inputs[key] === 'number') {
          const parsedValue = parseInt(props.options[key]);
          currentInputs[key] = Number.isNaN(parsedValue)
            ? inputs[key]
            : parsedValue;
        } else {
          currentInputs[key] = props.options[key];
        }
      }
    }
    setInputs({ ...inputs, ...currentInputs });
    setInputsRow({ ...inputs, ...currentInputs });
    if (refForm.current) {
      refForm.current.setValues({ ...inputs, ...currentInputs });
    }
    fetchStats();
    fetchLogInfo();
  }, [props.options]);

  const diskCacheUsagePercent =
    stats?.cache_stats?.disk_cache_max_bytes > 0
      ? (
          (stats.cache_stats.current_disk_usage_bytes /
            stats.cache_stats.disk_cache_max_bytes) *
          100
        ).toFixed(1)
      : 0;

  return (
    <>
      <Spin spinning={loading}>
        <Form
          values={inputs}
          getFormApi={(formAPI) => (refForm.current = formAPI)}
          style={{ marginBottom: 15 }}
        >
          <Form.Section text={t('磁盘缓存设置（磁盘换内存）')}>
            <Banner
              type='info'
              description={t(
                '启用磁盘缓存后，大请求体将临时存储到磁盘而非内存，可显著降低内存占用，适用于处理包含大量图片/文件的请求。建议在 SSD 环境下使用。',
              )}
              style={{ marginBottom: 16 }}
            />
            <Row gutter={16}>
              <Col xs={24} sm={12} md={8} lg={8} xl={8}>
                <Form.Switch
                  field={'performance_setting.disk_cache_enabled'}
                  label={t('启用磁盘缓存')}
                  extraText={t('将大请求体临时存储到磁盘')}
                  size='default'
                  checkedText={'｜'}
                  uncheckedText={'〇'}
                  onChange={handleFieldChange(
                    'performance_setting.disk_cache_enabled',
                  )}
                />
              </Col>
              <Col xs={24} sm={12} md={8} lg={8} xl={8}>
                <Form.InputNumber
                  field={'performance_setting.disk_cache_threshold_mb'}
                  label={t('磁盘缓存阈值 (MB)')}
                  extraText={t('请求体超过此大小时使用磁盘缓存')}
                  min={1}
                  max={1024}
                  onChange={handleFieldChange(
                    'performance_setting.disk_cache_threshold_mb',
                  )}
                  disabled={!inputs['performance_setting.disk_cache_enabled']}
                />
              </Col>
              <Col xs={24} sm={12} md={8} lg={8} xl={8}>
                <Form.InputNumber
                  field={'performance_setting.disk_cache_max_size_mb'}
                  label={t('磁盘缓存最大总量 (MB)')}
                  extraText={
                    stats?.disk_space_info?.total > 0
                      ? t('可用空间: {{free}} / 总空间: {{total}}', {
                          free: formatBytes(stats.disk_space_info.free),
                          total: formatBytes(stats.disk_space_info.total),
                        })
                      : t('磁盘缓存占用的最大空间')
                  }
                  min={100}
                  max={102400}
                  onChange={handleFieldChange(
                    'performance_setting.disk_cache_max_size_mb',
                  )}
                  disabled={!inputs['performance_setting.disk_cache_enabled']}
                />
              </Col>
              {/* 只在非容器环境显示缓存目录配置 */}
              {!stats?.config?.is_running_in_container && (
                <Col xs={24} sm={12} md={8} lg={8} xl={8}>
                  <Form.Input
                    field={'performance_setting.disk_cache_path'}
                    label={t('缓存目录')}
                    extraText={t('留空使用系统临时目录')}
                    placeholder={t('例如 /var/cache/new-api')}
                    onChange={handleFieldChange(
                      'performance_setting.disk_cache_path',
                    )}
                    showClear
                    disabled={!inputs['performance_setting.disk_cache_enabled']}
                  />
                </Col>
              )}
            </Row>
          </Form.Section>

          <Form.Section text={t('用户并发配额（主门禁）')}>
            <Banner
              type='info'
              description={t(
                '鉴权后按用户账号统一计算同时在途并发，同步请求与异步 /v1/media/tasks 生图共用同一额度（异步任务在后台生成结束后才释放）。单用户可在「用户管理 → 编辑」中单独覆盖，保存后实时生效。',
              )}
              style={{ marginBottom: 16 }}
            />
            <Row gutter={16}>
              <Col xs={24} sm={12} md={8} lg={8} xl={8}>
                <Form.Switch
                  field={'performance_setting.relay_user_concurrency_enabled'}
                  label={t('启用按用户并发控制')}
                  extraText={t('同步与异步生图共用每个用户的并发上限')}
                  size='default'
                  checkedText={'｜'}
                  uncheckedText={'〇'}
                  onChange={handleFieldChange(
                    'performance_setting.relay_user_concurrency_enabled',
                  )}
                />
              </Col>
              <Col xs={24} sm={12} md={8} lg={8} xl={8}>
                <Form.InputNumber
                  field={
                    'performance_setting.relay_default_max_concurrent_per_user'
                  }
                  label={t('默认每用户最大并发')}
                  extraText={t(
                    '未单独配置的用户使用此默认值（默认 50），0 表示默认不限',
                  )}
                  min={0}
                  max={10000}
                  onChange={handleFieldChange(
                    'performance_setting.relay_default_max_concurrent_per_user',
                  )}
                  disabled={
                    !inputs['performance_setting.relay_user_concurrency_enabled']
                  }
                />
              </Col>
            </Row>
          </Form.Section>

          <Form.Section text={t('Relay API 入口与全站安全网')}>
            <Banner
              type='info'
              description={t(
                '单 IP 限流与全站异步/回执上限仅作为防洪与防宕机安全网；只作用于模型 Relay 路径（/v1、/v1beta、Codex 别名、MJ、Suno），不影响首页、管理 API 和签名图片代理。',
              )}
              style={{ marginBottom: 12 }}
            />
            <Banner
              type='warning'
              description={t(
                'Nginx 仍是主机硬上限，最终生效值取应用设置与 Nginx 中较小的一项。达到限制会立即返回 429 和 Retry-After，不会占住同步连接排队。',
              )}
              style={{ marginBottom: 16 }}
            />
            <Row gutter={16}>
              <Col xs={24} sm={12} md={6} lg={6} xl={6}>
                <Form.Switch
                  field={'performance_setting.relay_ingress_limit_enabled'}
                  label={t('启用 Relay 入口保护')}
                  extraText={t('鉴权前按客户端 IP 防洪')}
                  size='default'
                  checkedText={'｜'}
                  uncheckedText={'〇'}
                  onChange={handleFieldChange(
                    'performance_setting.relay_ingress_limit_enabled',
                  )}
                />
              </Col>
              <Col xs={24} sm={12} md={6} lg={6} xl={6}>
                <Form.InputNumber
                  field={'performance_setting.relay_ingress_rate_per_second'}
                  label={t('持续速率（请求/秒/IP）')}
                  extraText={t('令牌桶每秒恢复的请求数')}
                  min={1}
                  max={10000}
                  onChange={handleFieldChange(
                    'performance_setting.relay_ingress_rate_per_second',
                  )}
                  disabled={
                    !inputs['performance_setting.relay_ingress_limit_enabled']
                  }
                />
              </Col>
              <Col xs={24} sm={12} md={6} lg={6} xl={6}>
                <Form.InputNumber
                  field={'performance_setting.relay_ingress_burst'}
                  label={t('突发容量（请求/IP）')}
                  extraText={t('短时间内可立即通过的最大突发量')}
                  min={1}
                  max={50000}
                  onChange={handleFieldChange(
                    'performance_setting.relay_ingress_burst',
                  )}
                  disabled={
                    !inputs['performance_setting.relay_ingress_limit_enabled']
                  }
                />
              </Col>
              <Col xs={24} sm={12} md={6} lg={6} xl={6}>
                <Form.InputNumber
                  field={
                    'performance_setting.relay_ingress_max_concurrent_per_ip'
                  }
                  label={t('单 IP 最大并发（安全网）')}
                  extraText={t('同一 IP 同时进行中的 Relay 请求上限，默认 1000')}
                  min={1}
                  max={10000}
                  onChange={handleFieldChange(
                    'performance_setting.relay_ingress_max_concurrent_per_ip',
                  )}
                  disabled={
                    !inputs['performance_setting.relay_ingress_limit_enabled']
                  }
                />
              </Col>
            </Row>
            <Row gutter={16}>
              <Col xs={24} sm={12} md={6} lg={6} xl={6}>
                <Form.InputNumber
                  field={'performance_setting.managed_image_async_concurrency'}
                  label={t('异步生图全局并发上限')}
                  extraText={t('全站 /v1/media/tasks 后台生图保护上限，默认 500')}
                  min={1}
                  max={10000}
                  onChange={handleFieldChange(
                    'performance_setting.managed_image_async_concurrency',
                  )}
                />
              </Col>
              <Col xs={24} sm={12} md={6} lg={6} xl={6}>
                <Form.InputNumber
                  field={'performance_setting.image_receipt_spool_slots'}
                  label={t('图片幂等回执槽上限')}
                  extraText={t(
                    '带幂等键同步与异步生图的本地回执槽上限（实际不小于异步生图并发，同时受 4 GiB 磁盘总占用安全上限保护）',
                  )}
                  min={1}
                  max={10000}
                  onChange={handleFieldChange(
                    'performance_setting.image_receipt_spool_slots',
                  )}
                />
              </Col>
              <Col xs={24} sm={12} md={6} lg={6} xl={6}>
                <Form.InputNumber
                  field={'performance_setting.video_inflight_global_limit'}
                  label={t('视频异步全局在途上限')}
                  extraText={t('全站同时在途的视频/音频/超分任务上限，0 表示不限')}
                  min={0}
                  max={10000}
                  onChange={handleFieldChange(
                    'performance_setting.video_inflight_global_limit',
                  )}
                />
              </Col>
              <Col xs={24} sm={12} md={6} lg={6} xl={6}>
                <Form.InputNumber
                  field={'performance_setting.video_inflight_per_user_limit'}
                  label={t('视频异步单用户在途上限')}
                  extraText={t('单用户同时在途的视频异步任务上限，0 表示不单独限制')}
                  min={0}
                  max={10000}
                  onChange={handleFieldChange(
                    'performance_setting.video_inflight_per_user_limit',
                  )}
                />
              </Col>
              <Col xs={24} sm={12} md={6} lg={6} xl={6}>
                <Form.InputNumber
                  field={
                    'performance_setting.relay_global_concurrency_shadow_limit'
                  }
                  label={t('全局并发 Shadow（观察）')}
                  extraText={t(
                    '跨实例观察进行中的 Relay 请求数。0 为关闭。只计数，永不返回 429/5xx。',
                  )}
                  min={0}
                  max={1000000}
                  onChange={handleFieldChange(
                    'performance_setting.relay_global_concurrency_shadow_limit',
                  )}
                />
              </Col>
            </Row>
            <Banner
              type='warning'
              description={t(
                '全局并发 Shadow 不是硬限流。它只把 current/peak/would_exceed 写进管理员性能统计，用于判断 4G 宿主是否叠了过多长流。',
              )}
              style={{ marginBottom: 16 }}
            />
            <Banner
              type='warning'
              description={t(
                '媒体上下文保护会在计费和上游重试前检查图片数量与内嵌媒体大小。达到建议阈值时提示新建会话；超过硬上限时返回 413 且不扣费；超过在途总预算时返回可重试的 429。所有数值设为 0 可分别关闭对应限制。',
              )}
              style={{ marginTop: 8, marginBottom: 16 }}
            />
            <Row gutter={16}>
              <Col xs={24} sm={12} md={8} lg={8} xl={8}>
                <Form.Switch
                  field={'performance_setting.relay_media_limit_enabled'}
                  label={t('启用媒体上下文保护')}
                  extraText={t('防止大量历史图片耗尽服务器内存')}
                  size='default'
                  checkedText={'｜'}
                  uncheckedText={'〇'}
                  onChange={handleFieldChange(
                    'performance_setting.relay_media_limit_enabled',
                  )}
                />
              </Col>
              <Col xs={24} sm={12} md={8} lg={8} xl={8}>
                <Form.InputNumber
                  field={'performance_setting.relay_media_soft_image_limit'}
                  label={t('建议新会话图片数')}
                  extraText={t('达到该数量时返回新会话建议，0 表示关闭')}
                  min={0}
                  max={10000}
                  onChange={handleFieldChange(
                    'performance_setting.relay_media_soft_image_limit',
                  )}
                  disabled={
                    !inputs['performance_setting.relay_media_limit_enabled']
                  }
                />
              </Col>
              <Col xs={24} sm={12} md={8} lg={8} xl={8}>
                <Form.InputNumber
                  field={'performance_setting.relay_media_hard_image_limit'}
                  label={t('图片硬上限')}
                  extraText={t('超过后返回 413 且不扣费，0 表示关闭')}
                  min={0}
                  max={10000}
                  onChange={handleFieldChange(
                    'performance_setting.relay_media_hard_image_limit',
                  )}
                  disabled={
                    !inputs['performance_setting.relay_media_limit_enabled']
                  }
                />
              </Col>
            </Row>
            <Row gutter={16}>
              <Col xs={24} sm={12} md={8} lg={8} xl={8}>
                <Form.InputNumber
                  field={'performance_setting.relay_media_soft_size_mb'}
                  label={t('建议新会话媒体大小（MB）')}
                  extraText={t('达到该大小时返回新会话建议，0 表示关闭')}
                  min={0}
                  max={32768}
                  onChange={handleFieldChange(
                    'performance_setting.relay_media_soft_size_mb',
                  )}
                  disabled={
                    !inputs['performance_setting.relay_media_limit_enabled']
                  }
                />
              </Col>
              <Col xs={24} sm={12} md={8} lg={8} xl={8}>
                <Form.InputNumber
                  field={'performance_setting.relay_media_hard_size_mb'}
                  label={t('媒体大小硬上限（MB）')}
                  extraText={t('超过后返回 413 且不扣费，0 表示关闭')}
                  min={0}
                  max={32768}
                  onChange={handleFieldChange(
                    'performance_setting.relay_media_hard_size_mb',
                  )}
                  disabled={
                    !inputs['performance_setting.relay_media_limit_enabled']
                  }
                />
              </Col>
              <Col xs={24} sm={12} md={8} lg={8} xl={8}>
                <Form.InputNumber
                  field={'performance_setting.relay_media_max_inflight_mb'}
                  label={t('媒体在途总预算（MB）')}
                  extraText={t(
                    '单进程同时处理的媒体上限，超过返回 429，0 表示关闭',
                  )}
                  min={0}
                  max={65536}
                  onChange={handleFieldChange(
                    'performance_setting.relay_media_max_inflight_mb',
                  )}
                  disabled={
                    !inputs['performance_setting.relay_media_limit_enabled']
                  }
                />
              </Col>
            </Row>
          </Form.Section>

          <Form.Section text={t('系统性能监控')}>
            <Banner
              type='info'
              description={t(
                '启用性能监控后，当系统资源使用率超过设定阈值时，将拒绝新的 Relay 请求 (/v1, /v1beta 等)，以保护系统稳定性。',
              )}
              style={{ marginBottom: 16 }}
            />
            <Row gutter={16}>
              <Col xs={24} sm={12} md={6} lg={6} xl={6}>
                <Form.Switch
                  field={'performance_setting.monitor_enabled'}
                  label={t('启用性能监控')}
                  extraText={t('超过阈值时拒绝新请求')}
                  size='default'
                  checkedText={'｜'}
                  uncheckedText={'〇'}
                  onChange={handleFieldChange(
                    'performance_setting.monitor_enabled',
                  )}
                />
              </Col>
              <Col xs={24} sm={12} md={6} lg={6} xl={6}>
                <Form.InputNumber
                  field={'performance_setting.monitor_cpu_threshold'}
                  label={t('CPU 阈值 (%)')}
                  extraText={t('CPU 使用率超过此值时拒绝请求')}
                  min={0}
                  onChange={handleFieldChange(
                    'performance_setting.monitor_cpu_threshold',
                  )}
                  disabled={!inputs['performance_setting.monitor_enabled']}
                />
              </Col>
              <Col xs={24} sm={12} md={6} lg={6} xl={6}>
                <Form.InputNumber
                  field={'performance_setting.monitor_memory_threshold'}
                  label={t('内存 阈值 (%)')}
                  extraText={t('内存使用率超过此值时拒绝请求')}
                  min={0}
                  max={100}
                  onChange={handleFieldChange(
                    'performance_setting.monitor_memory_threshold',
                  )}
                  disabled={!inputs['performance_setting.monitor_enabled']}
                />
              </Col>
              <Col xs={24} sm={12} md={6} lg={6} xl={6}>
                <Form.InputNumber
                  field={'performance_setting.monitor_disk_threshold'}
                  label={t('磁盘 阈值 (%)')}
                  extraText={t('磁盘使用率超过此值时拒绝请求')}
                  min={0}
                  max={100}
                  onChange={handleFieldChange(
                    'performance_setting.monitor_disk_threshold',
                  )}
                  disabled={!inputs['performance_setting.monitor_enabled']}
                />
              </Col>
            </Row>
            <Row>
              <Button size='default' onClick={onSubmit}>
                {t('保存性能设置')}
              </Button>
            </Row>
          </Form.Section>
        </Form>
      </Spin>

      {/* 服务器日志管理 */}
      <Form.Section text={t('服务器日志管理')}>
        <Banner
          type='info'
          description={t(
            '管理服务器运行日志文件。日志文件会随运行时间不断累积，建议定期清理以释放磁盘空间。',
          )}
          style={{ marginBottom: 16 }}
        />
        {logInfo === null ? null : logInfo.enabled ? (
          <>
            <Descriptions
              data={[
                { key: t('日志目录'), value: logInfo.log_dir },
                {
                  key: t('日志文件数'),
                  value: logInfo.file_count,
                },
                {
                  key: t('日志总大小'),
                  value: formatBytes(logInfo.total_size),
                },
                ...(logInfo.oldest_time && logInfo.newest_time
                  ? [
                      {
                        key: t('日志时间范围'),
                        value: `${new Date(logInfo.oldest_time).toLocaleDateString()} ~ ${new Date(logInfo.newest_time).toLocaleDateString()}`,
                      },
                    ]
                  : []),
              ]}
              style={{ marginBottom: 16 }}
            />
            <Row gutter={16} style={{ marginBottom: 16 }}>
              <Col xs={24} sm={12} md={8}>
                <div style={{ marginBottom: 12 }}>
                  <Text strong style={{ display: 'block', marginBottom: 8 }}>
                    {t('清理方式')}
                  </Text>
                  <RadioGroup
                    value={logCleanupMode}
                    onChange={(e) => setLogCleanupMode(e.target.value)}
                  >
                    <Radio value='by_count'>{t('保留最近N个文件')}</Radio>
                    <Radio value='by_days'>{t('保留最近N天')}</Radio>
                  </RadioGroup>
                </div>
              </Col>
              <Col xs={24} sm={12} md={8}>
                <div style={{ marginBottom: 12 }}>
                  <Text strong style={{ display: 'block', marginBottom: 8 }}>
                    {logCleanupMode === 'by_count'
                      ? t('保留文件数')
                      : t('保留天数')}
                  </Text>
                  <InputNumber
                    value={logCleanupValue}
                    min={1}
                    max={logCleanupMode === 'by_count' ? 1000 : 3650}
                    onChange={(value) => setLogCleanupValue(value)}
                    style={{ width: '100%' }}
                  />
                </div>
              </Col>
              <Col xs={24} sm={12} md={8}>
                <div style={{ marginBottom: 12 }}>
                  <Text
                    strong
                    style={{
                      display: 'block',
                      marginBottom: 8,
                      visibility: 'hidden',
                    }}
                  >
                    &nbsp;
                  </Text>
                  <Popconfirm
                    title={t('确认清理日志文件？')}
                    content={
                      logCleanupMode === 'by_count'
                        ? t(
                            '将只保留最近 {{value}} 个日志文件，其余将被删除。',
                            { value: logCleanupValue },
                          )
                        : t('将删除 {{value}} 天前的日志文件。', {
                            value: logCleanupValue,
                          })
                    }
                    onConfirm={cleanupLogFiles}
                  >
                    <Button type='danger' loading={logCleanupLoading}>
                      {t('清理日志文件')}
                    </Button>
                  </Popconfirm>
                </div>
              </Col>
            </Row>
          </>
        ) : (
          <Banner
            type='warning'
            description={t('服务器日志功能未启用（未配置日志目录）')}
          />
        )}
      </Form.Section>

      {/* 性能统计 */}
      <Spin spinning={statsLoading}>
        <Form.Section text={t('性能监控')}>
          <Row gutter={16} style={{ marginBottom: 16 }}>
            <Col span={24}>
              <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
                <Button onClick={fetchStats}>{t('刷新统计')}</Button>
                <Popconfirm
                  title={t('确认清理不活跃的磁盘缓存？')}
                  content={t('这将删除超过 10 分钟未使用的临时缓存文件')}
                  onConfirm={clearDiskCache}
                >
                  <Button type='warning'>{t('清理不活跃缓存')}</Button>
                </Popconfirm>
                <Button onClick={resetStats}>{t('重置统计')}</Button>
                <Button onClick={forceGC}>{t('执行 GC')}</Button>
              </div>
            </Col>
          </Row>

          {stats && (
            <>
              {/* 缓存使用情况 */}
              <Row
                gutter={16}
                style={{
                  marginBottom: 16,
                  display: 'flex',
                  alignItems: 'stretch',
                }}
              >
                <Col xs={24} md={12} style={{ display: 'flex' }}>
                  <div
                    style={{
                      padding: 16,
                      background: 'var(--semi-color-fill-0)',
                      borderRadius: 8,
                      flex: 1,
                      display: 'flex',
                      flexDirection: 'column',
                    }}
                  >
                    <Text strong style={{ marginBottom: 8, display: 'block' }}>
                      {t('请求体磁盘缓存')}
                    </Text>
                    <Progress
                      percent={parseFloat(diskCacheUsagePercent)}
                      showInfo
                      style={{ marginBottom: 8 }}
                      stroke={
                        parseFloat(diskCacheUsagePercent) > 80
                          ? 'var(--semi-color-danger)'
                          : 'var(--semi-color-primary)'
                      }
                    />
                    <div
                      style={{
                        display: 'flex',
                        justifyContent: 'space-between',
                        marginBottom: 8,
                      }}
                    >
                      <Text type='tertiary'>
                        {formatBytes(
                          stats.cache_stats.current_disk_usage_bytes,
                        )}{' '}
                        / {formatBytes(stats.cache_stats.disk_cache_max_bytes)}
                      </Text>
                      <Text type='tertiary'>
                        {t('活跃文件')}: {stats.cache_stats.active_disk_files}
                      </Text>
                    </div>
                    <div style={{ marginTop: 'auto' }}>
                      <Tag color='blue'>
                        {t('磁盘命中')}: {stats.cache_stats.disk_cache_hits}
                      </Tag>
                    </div>
                  </div>
                </Col>
                <Col xs={24} md={12} style={{ display: 'flex' }}>
                  <div
                    style={{
                      padding: 16,
                      background: 'var(--semi-color-fill-0)',
                      borderRadius: 8,
                      flex: 1,
                      display: 'flex',
                      flexDirection: 'column',
                    }}
                  >
                    <Text strong style={{ marginBottom: 8, display: 'block' }}>
                      {t('请求体内存缓存')}
                    </Text>
                    <div
                      style={{
                        display: 'flex',
                        justifyContent: 'space-between',
                        marginBottom: 8,
                      }}
                    >
                      <Text>
                        {t('当前缓存大小')}:{' '}
                        {formatBytes(
                          stats.cache_stats.current_memory_usage_bytes,
                        )}
                      </Text>
                      <Text>
                        {t('活跃缓存数')}:{' '}
                        {stats.cache_stats.active_memory_buffers}
                      </Text>
                    </div>
                    <div style={{ marginTop: 'auto' }}>
                      <Tag color='green'>
                        {t('内存命中')}: {stats.cache_stats.memory_cache_hits}
                      </Tag>
                    </div>
                  </div>
                </Col>
              </Row>

              {/* 缓存目录磁盘空间 */}
              {stats.disk_space_info?.total > 0 && (
                <Row gutter={16} style={{ marginBottom: 16 }}>
                  <Col span={24}>
                    <div
                      style={{
                        padding: 16,
                        background: 'var(--semi-color-fill-0)',
                        borderRadius: 8,
                      }}
                    >
                      <Text
                        strong
                        style={{ marginBottom: 8, display: 'block' }}
                      >
                        {t('缓存目录磁盘空间')}
                      </Text>
                      <Progress
                        percent={parseFloat(
                          stats.disk_space_info.used_percent.toFixed(1),
                        )}
                        showInfo
                        style={{ marginBottom: 8 }}
                        stroke={
                          stats.disk_space_info.used_percent > 90
                            ? 'var(--semi-color-danger)'
                            : stats.disk_space_info.used_percent > 70
                              ? 'var(--semi-color-warning)'
                              : 'var(--semi-color-primary)'
                        }
                      />
                      <div
                        style={{
                          display: 'flex',
                          justifyContent: 'space-between',
                          flexWrap: 'wrap',
                          gap: 8,
                        }}
                      >
                        <Text type='tertiary'>
                          {t('已用')}: {formatBytes(stats.disk_space_info.used)}
                        </Text>
                        <Text type='tertiary'>
                          {t('可用')}: {formatBytes(stats.disk_space_info.free)}
                        </Text>
                        <Text type='tertiary'>
                          {t('总计')}:{' '}
                          {formatBytes(stats.disk_space_info.total)}
                        </Text>
                      </div>
                      {stats.disk_space_info.free <
                        inputs['performance_setting.disk_cache_max_size_mb'] *
                          1024 *
                          1024 && (
                        <Banner
                          type='warning'
                          description={t('磁盘可用空间小于缓存最大总量设置')}
                          style={{ marginTop: 8 }}
                        />
                      )}
                    </div>
                  </Col>
                </Row>
              )}

              {/* 系统内存统计 */}
              <Row gutter={16}>
                <Col span={24}>
                  <Descriptions
                    data={[
                      {
                        key: t('已分配内存'),
                        value: formatBytes(stats.memory_stats.alloc),
                      },
                      {
                        key: t('总分配内存'),
                        value: formatBytes(stats.memory_stats.total_alloc),
                      },
                      {
                        key: t('系统内存'),
                        value: formatBytes(stats.memory_stats.sys),
                      },
                      { key: t('GC 次数'), value: stats.memory_stats.num_gc },
                      {
                        key: t('Goroutine 数'),
                        value: stats.memory_stats.num_goroutine,
                      },
                      ...(stats.host_resources?.readable
                        ? [
                            {
                              key: t('进程 RSS'),
                              value: formatBytes(
                                stats.host_resources.process_rss_bytes,
                              ),
                            },
                            {
                              key: t('进程 Swap'),
                              value: formatBytes(
                                stats.host_resources.process_swap_bytes,
                              ),
                            },
                            {
                              key: t('宿主可用内存'),
                              value: formatBytes(
                                stats.host_resources.host_mem_available_bytes,
                              ),
                            },
                            {
                              key: t('宿主 Swap 已用'),
                              value: formatBytes(
                                stats.host_resources.host_swap_used_bytes,
                              ),
                            },
                          ]
                        : []),
                      ...(stats.global_concurrency_shadow?.enabled
                        ? [
                            {
                              key: t('全局并发 Shadow'),
                              value: `${stats.global_concurrency_shadow.current}/${stats.global_concurrency_shadow.limit} peak ${stats.global_concurrency_shadow.peak} would_exceed ${stats.global_concurrency_shadow.would_exceed} (${stats.global_concurrency_shadow.backend})`,
                            },
                          ]
                        : []),
                      {
                        key: t('缓存目录'),
                        value: stats.disk_cache_info.path,
                      },
                      {
                        key: t('目录文件数'),
                        value: stats.disk_cache_info.file_count,
                      },
                      {
                        key: t('目录总大小'),
                        value: formatBytes(stats.disk_cache_info.total_size),
                      },
                    ]}
                  />
                </Col>
              </Row>
            </>
          )}
        </Form.Section>
      </Spin>
    </>
  );
}
