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

import React from 'react';
import { Button, Form } from '@douyinfe/semi-ui';
import { IconSearch } from '@douyinfe/semi-icons';

import { DATE_RANGE_PRESETS } from '../../../constants/console.constants';

const TaskLogsFilters = ({
  formInitValues,
  setFormApi,
  refresh,
  setShowColumnSelector,
  formApi,
  loading,
  isAdminUser,
  t,
}) => {
  return (
    <Form
      initValues={formInitValues}
      getFormApi={(api) => setFormApi(api)}
      onSubmit={refresh}
      allowEmpty={true}
      autoComplete='off'
      layout='vertical'
      trigger='change'
      stopValidateWithError={false}
    >
      <div className='flex flex-col gap-2'>
        <div className='grid grid-cols-1 md:grid-cols-2 lg:grid-cols-4 gap-2'>
          {/* 时间选择器 */}
          <div className='col-span-1 lg:col-span-2'>
            <Form.DatePicker
              field='dateRange'
              className='w-full'
              type='dateTimeRange'
              placeholder={[t('开始时间'), t('结束时间')]}
              showClear
              pure
              size='small'
              presets={DATE_RANGE_PRESETS.map((preset) => ({
                text: t(preset.text),
                start: preset.start(),
                end: preset.end(),
              }))}
            />
          </div>

          {/* 市场 - 仅管理员可见 */}
          {isAdminUser && (
            <Form.Select
              field='market'
              placeholder={t('市场')}
              pure
              size='small'
              optionList={[
                { value: '', label: t('全部') },
                { value: 'domestic', label: t('国内') },
                { value: 'global', label: t('海外') },
                { value: 'enterprise', label: t('企业') },
              ]}
            />
          )}

          {/* 模型名称 */}
          <Form.Input
            field='model_name'
            prefix={<IconSearch />}
            placeholder={t('模型名称')}
            showClear
            pure
            size='small'
          />

          {/* 分组 */}
          <Form.Input
            field='group'
            prefix={<IconSearch />}
            placeholder={t('分组')}
            showClear
            pure
            size='small'
          />

          {/* 任务 ID */}
          <Form.Input
            field='task_id'
            prefix={<IconSearch />}
            placeholder={t('任务 ID')}
            showClear
            pure
            size='small'
          />

          {/* 渠道 ID 与用户名称 - 仅管理员可见 */}
          {isAdminUser && (
            <>
              <Form.Input
                field='channel_id'
                prefix={<IconSearch />}
                placeholder={t('渠道 ID')}
                showClear
                pure
                size='small'
              />
              <Form.Input
                field='username'
                prefix={<IconSearch />}
                placeholder={t('用户名称')}
                showClear
                pure
                size='small'
              />
            </>
          )}
        </div>

        {/* 操作按钮区域 */}
        <div className='flex flex-col sm:flex-row justify-between items-start sm:items-center gap-3'>
          <div className='w-full sm:w-auto'>
            <div className='flex flex-wrap items-center gap-3'>
              <Form.Select
                field='status'
                placeholder={t('任务状态')}
                className='w-full sm:w-auto min-w-[120px]'
                showClear
                pure
                onChange={() => {
                  setTimeout(() => {
                    refresh();
                  }, 0);
                }}
                size='small'
              >
                <Form.Select.Option value=''>{t('全部')}</Form.Select.Option>
                <Form.Select.Option value='FAILURE'>{t('失败')}</Form.Select.Option>
                <Form.Select.Option value='SUCCESS'>{t('成功')}</Form.Select.Option>
                <Form.Select.Option value='IN_PROGRESS'>{t('执行中')}</Form.Select.Option>
                <Form.Select.Option value='QUEUED'>{t('排队中')}</Form.Select.Option>
                <Form.Select.Option value='SUBMITTED'>{t('队列中')}</Form.Select.Option>
                <Form.Select.Option value='NOT_START'>{t('未启动')}</Form.Select.Option>
                <Form.Select.Option value='RECONCILING'>{t('核对中')}</Form.Select.Option>
              </Form.Select>
            </div>
          </div>
          <div className='flex gap-2 w-full sm:w-auto justify-end'>
            <Button
              type='tertiary'
              htmlType='submit'
              loading={loading}
              size='small'
            >
              {t('查询')}
            </Button>
            <Button
              type='tertiary'
              onClick={() => {
                if (formApi) {
                  formApi.reset();
                  // 重置后立即查询，使用setTimeout确保表单重置完成
                  setTimeout(() => {
                    refresh();
                  }, 100);
                }
              }}
              size='small'
            >
              {t('重置')}
            </Button>
            <Button
              type='tertiary'
              onClick={() => setShowColumnSelector(true)}
              size='small'
            >
              {t('列设置')}
            </Button>
          </div>
        </div>
      </div>
    </Form>
  );
};

export default TaskLogsFilters;
