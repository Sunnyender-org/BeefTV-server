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
import { Modal, Tag } from '@douyinfe/semi-ui';
import { API, showError, showSuccess } from '../../../../helpers';
import {
  fetchAdminRechargeDiscounts,
  grantRechargeDiscounts,
} from '../../../../helpers/recharge-discount';

const GrantRechargeDiscountModal = ({
  visible,
  users = [],
  t,
  onCancel,
  onSuccess,
}) => {
  const [loadingStatus, setLoadingStatus] = useState(false);
  const [statusError, setStatusError] = useState(false);
  const [statusById, setStatusById] = useState({});
  const [granting, setGranting] = useState(false);
  const userKey = users.map((user) => user?.id).join(',');

  useEffect(() => {
    if (!visible) {
      setLoadingStatus(false);
      setStatusError(false);
      setGranting(false);
      return undefined;
    }
    const ids = users.map((user) => user?.id);
    let cancelled = false;
    setLoadingStatus(true);
    setStatusById({});
    setStatusError(false);
    fetchAdminRechargeDiscounts(API, ids)
      .then((rows) => {
        if (cancelled) return;
        const next = {};
        for (const row of rows) {
          if (row.user_id) next[row.user_id] = row;
        }
        setStatusById(next);
      })
      .catch(() => {
        if (!cancelled) {
          setStatusById({});
          setStatusError(true);
        }
      })
      .finally(() => {
        if (!cancelled) setLoadingStatus(false);
      });
    return () => {
      cancelled = true;
    };
  }, [visible, userKey]);

  const handleConfirm = async () => {
    if (granting || !users.length) return;
    setGranting(true);
    try {
      const result = await grantRechargeDiscounts(
        API,
        users.map((user) => user.id),
      );
      if (!result.ok) {
        if (result.message === 'empty') {
          showError(t('请选择要发放的账号'));
        } else if (result.message === 'batch') {
          showError(t('一次最多发放 200 个账号'));
        } else {
          showError(result.message || t('发放失败，请重试'));
        }
        return;
      }
      showSuccess(t('已发放永久 8 折'));
      onSuccess?.(result.statuses);
      onCancel?.();
    } catch (error) {
      showError(error?.response?.data?.message || t('发放失败，请重试'));
    } finally {
      setGranting(false);
    }
  };

  return (
    <Modal
      title={t('发放永久 8 折')}
      visible={visible}
      onCancel={onCancel}
      onOk={handleConfirm}
      confirmLoading={granting}
      okText={t('确定发放')}
      okButtonProps={{ disabled: !users.length || granting }}
    >
      <div className='space-y-3 px-1 py-1 text-sm leading-6 text-[var(--semi-color-text-0)]'>
        <p>{t('将对所选账号发放海外充值永久 8 折。不限期，不限次数。')}</p>
        <p>{t('已看过说明的账号不会再次弹窗。')}</p>
        <p>{t('无优惠总额上限。')}</p>
        {loadingStatus ? <p>{t('正在查询发放状态')}</p> : null}
        {statusError ? (
          <p>
            {t(
              '暂时无法确认是否已发放，仍可发放。再次发放不会取消已有优惠，也不会重新弹窗。',
            )}
          </p>
        ) : null}
        <ul className='space-y-2'>
          {users.map((user) => {
            const granted = statusById[user.id]?.enabled === true;
            return (
              <li
                key={user.id}
                className='flex flex-wrap items-center justify-between gap-2 rounded-md px-3 py-2'
                style={{ background: 'var(--semi-color-fill-0)' }}
              >
                <span>
                  {user.username || user.email || user.id}
                  <span className='ml-2 text-[var(--semi-color-text-2)]'>
                    {t('ID')} {user.id}
                  </span>
                </span>
                <Tag
                  color={granted ? 'red' : 'grey'}
                  shape='circle'
                  size='small'
                >
                  {loadingStatus
                    ? t('正在查询发放状态')
                    : statusError
                      ? t('状态暂不可用')
                      : granted
                        ? t('已有永久 8 折')
                        : t('尚未发放')}
                </Tag>
              </li>
            );
          })}
        </ul>
      </div>
    </Modal>
  );
};

export default GrantRechargeDiscountModal;
