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

import React, { useEffect, useState } from 'react';
import { Card, Spin } from '@douyinfe/semi-ui';
import SettingsPerformance from '../../pages/Setting/Performance/SettingsPerformance';
import { API, showError, toBoolean } from '../../helpers';

const PerformanceSetting = () => {
  let [inputs, setInputs] = useState({
    'performance_setting.disk_cache_enabled': false,
    'performance_setting.disk_cache_threshold_mb': 10,
    'performance_setting.disk_cache_max_size_mb': 1024,
    'performance_setting.disk_cache_path': '',
    'performance_setting.relay_ingress_limit_enabled': true,
    'performance_setting.relay_ingress_rate_per_second': 60,
    'performance_setting.relay_ingress_burst': 180,
    'performance_setting.relay_ingress_max_concurrent_per_ip': 500,
    'performance_setting.relay_user_concurrency_enabled': true,
    'performance_setting.relay_default_max_concurrent_per_user': 50,
    'performance_setting.managed_image_async_concurrency': 500,
    'performance_setting.image_receipt_spool_slots': 500,
    'performance_setting.video_inflight_global_limit': 300,
    'performance_setting.video_inflight_per_user_limit': 0,
    'performance_setting.relay_media_limit_enabled': true,
    'performance_setting.relay_media_soft_image_limit': 32,
    'performance_setting.relay_media_hard_image_limit': 64,
    'performance_setting.relay_media_soft_size_mb': 48,
    'performance_setting.relay_media_hard_size_mb': 96,
    'performance_setting.relay_media_max_inflight_mb': 192,
  });

  let [loading, setLoading] = useState(false);

  const getOptions = async () => {
    const res = await API.get('/api/option/');
    const { success, message, data } = res.data;
    if (success) {
      let newInputs = {};
      data.forEach((item) => {
        if (typeof inputs[item.key] === 'boolean') {
          newInputs[item.key] = toBoolean(item.value);
        } else {
          newInputs[item.key] = item.value;
        }
      });
      setInputs(newInputs);
    } else {
      showError(message);
    }
  };

  async function onRefresh() {
    try {
      setLoading(true);
      await getOptions();
    } catch (error) {
      showError('刷新失败');
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    onRefresh();
  }, []);

  return (
    <>
      <Spin spinning={loading} size='large'>
        {/* 性能设置 */}
        <Card style={{ marginTop: '10px' }}>
          <SettingsPerformance options={inputs} refresh={onRefresh} />
        </Card>
      </Spin>
    </>
  );
};

export default PerformanceSetting;
