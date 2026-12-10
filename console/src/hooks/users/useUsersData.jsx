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

import { useState, useEffect, useContext, useRef } from 'react';
import { useTranslation } from 'react-i18next';
import { API, showError, showSuccess } from '../../helpers';
import { StatusContext } from '../../context/Status';
import { isDedicatedBeefTVMode } from '../../helpers/site-brand';
import {
  normalizeUserMarket,
  resolveEffectiveUserMarket,
  USER_MARKETS,
} from '../../components/table/users/user-market';
import { ITEMS_PER_PAGE } from '../../constants';
import { useTableCompactMode } from '../common/useTableCompactMode';
import { fetchAdminRechargeDiscounts } from '../../helpers/recharge-discount';

export const useUsersData = () => {
  const { t } = useTranslation();
  const [statusState] = useContext(StatusContext);
  const dedicatedBeefTV = isDedicatedBeefTVMode(statusState?.status);
  const [compactMode, setCompactMode] = useTableCompactMode('users');

  // State management
  const [users, setUsers] = useState([]);
  const [loading, setLoading] = useState(true);
  const [activePage, setActivePage] = useState(1);
  const [pageSize, setPageSize] = useState(ITEMS_PER_PAGE);
  const [searching, setSearching] = useState(false);
  const [groupOptions, setGroupOptions] = useState([]);
  const [userCount, setUserCount] = useState(0);
  const [market, setMarket] = useState(() =>
    resolveEffectiveUserMarket(
      localStorage.getItem('admin-user-market'),
      dedicatedBeefTV,
    ),
  );
  const effectiveMarket = resolveEffectiveUserMarket(market, dedicatedBeefTV);
  const loadedMarketRef = useRef(effectiveMarket);
  const listRequestIdRef = useRef(0);
  const [riskWhitelistTogglingUserId, setRiskWhitelistTogglingUserId] =
    useState(null);
  const [selectedRowKeys, setSelectedRowKeys] = useState([]);
  const [selectedUsers, setSelectedUsers] = useState([]);
  const [discountByUserId, setDiscountByUserId] = useState({});
  const [showGrantRechargeDiscount, setShowGrantRechargeDiscount] =
    useState(false);
  const [grantUsers, setGrantUsers] = useState([]);

  // Modal states
  const [showAddUser, setShowAddUser] = useState(false);
  const [showEditUser, setShowEditUser] = useState(false);
  const [editingUser, setEditingUser] = useState({
    id: undefined,
  });

  // Form initial values
  const formInitValues = {
    searchKeyword: '',
    searchGroup: '',
  };

  // Form API reference
  const [formApi, setFormApi] = useState(null);

  // Get form values helper function
  const getFormValues = () => {
    const formValues = formApi ? formApi.getValues() : {};
    return {
      searchKeyword: formValues.searchKeyword || '',
      searchGroup: formValues.searchGroup || '',
    };
  };

  const clearSelection = () => {
    setSelectedRowKeys([]);
    setSelectedUsers([]);
  };

  const mergeDiscountStatuses = (rows = []) => {
    setDiscountByUserId((current) => {
      const next = { ...current };
      for (const row of rows) {
        if (row?.user_id) next[row.user_id] = row;
      }
      return next;
    });
  };

  const refreshDiscountStatuses = async (userList, requestId) => {
    if (dedicatedBeefTV) {
      setDiscountByUserId({});
      return;
    }
    const ids = (userList || [])
      .map((user) => user?.id)
      .filter((id) => Number.isInteger(id) && id > 0);
    if (!ids.length) {
      setDiscountByUserId({});
      return;
    }
    try {
      const rows = await fetchAdminRechargeDiscounts(API, ids);
      if (requestId !== undefined && requestId !== listRequestIdRef.current) {
        return;
      }
      const next = {};
      for (const row of rows) {
        if (row.user_id) next[row.user_id] = row;
      }
      setDiscountByUserId(next);
    } catch (_) {
      // Confirmation still retries; missing status must not block the table.
    }
  };

  // Set user format with key field
  const setUserFormat = (nextUsers, requestId) => {
    for (let i = 0; i < nextUsers.length; i++) {
      nextUsers[i].key = nextUsers[i].id;
    }
    setUsers(nextUsers);
    refreshDiscountStatuses(nextUsers, requestId);
  };

  const openGrantRechargeDiscount = (targets) => {
    const nextUsers = (Array.isArray(targets) ? targets : [targets]).filter(
      (user) => user && user.DeletedAt == null,
    );
    if (!nextUsers.length) {
      showError(t('请选择要发放的账号'));
      return;
    }
    setGrantUsers(nextUsers);
    setShowGrantRechargeDiscount(true);
  };

  const closeGrantRechargeDiscount = () => {
    setShowGrantRechargeDiscount(false);
    setGrantUsers([]);
  };

  const rowSelection = {
    selectedRowKeys,
    getCheckboxProps: (record) => ({
      disabled: record.DeletedAt != null,
      'aria-label': `${t('选择账号')} ${record.username || record.id}`,
    }),
    onChange: (keys, rows) => {
      setSelectedRowKeys(keys);
      setSelectedUsers((rows || []).filter(Boolean));
    },
  };

  // Load users data
  const loadUsers = async (
    startIdx,
    pageSize,
    marketOverride = effectiveMarket,
  ) => {
    const resolvedMarket = resolveEffectiveUserMarket(
      marketOverride,
      dedicatedBeefTV,
    );
    const requestId = listRequestIdRef.current + 1;
    listRequestIdRef.current = requestId;
    loadedMarketRef.current = resolvedMarket;
    setLoading(true);
    try {
      const res = await API.get(
        `/api/user/?p=${startIdx}&page_size=${pageSize}&market=${encodeURIComponent(resolvedMarket)}`,
      );
      if (requestId !== listRequestIdRef.current) return;
      const { success, message, data } = res.data;
      if (success) {
        const newPageData = data.items;
        setActivePage(data.page);
        setUserCount(data.total);
        setUserFormat(newPageData, requestId);
      } else {
        showError(message);
      }
    } finally {
      if (requestId === listRequestIdRef.current) {
        setLoading(false);
      }
    }
  };

  // Search users with keyword and group
  const searchUsers = async (
    startIdx,
    pageSize,
    searchKeyword = null,
    searchGroup = null,
    marketOverride = effectiveMarket,
  ) => {
    const resolvedMarket = resolveEffectiveUserMarket(
      marketOverride,
      dedicatedBeefTV,
    );
    loadedMarketRef.current = resolvedMarket;
    clearSelection();
    // If no parameters passed, get values from form
    if (searchKeyword === null || searchGroup === null) {
      const formValues = getFormValues();
      searchKeyword = formValues.searchKeyword;
      searchGroup = formValues.searchGroup;
    }

    searchKeyword = searchKeyword.trim();
    if (searchKeyword === '' && searchGroup === '') {
      // If keyword is blank, load files instead
      await loadUsers(startIdx, pageSize, resolvedMarket);
      return;
    }
    const requestId = listRequestIdRef.current + 1;
    listRequestIdRef.current = requestId;
    setSearching(true);
    try {
      const res = await API.get(
        `/api/user/search?keyword=${encodeURIComponent(searchKeyword)}&group=${encodeURIComponent(searchGroup)}&p=${startIdx}&page_size=${pageSize}&market=${encodeURIComponent(resolvedMarket)}`,
      );
      if (requestId !== listRequestIdRef.current) return;
      const { success, message, data } = res.data;
      if (success) {
        const newPageData = data.items;
        setActivePage(data.page);
        setUserCount(data.total);
        setUserFormat(newPageData, requestId);
      } else {
        showError(message);
      }
    } finally {
      if (requestId === listRequestIdRef.current) {
        setSearching(false);
      }
    }
  };

  const changeMarket = async (nextMarket) => {
    clearSelection();
    const normalized = resolveEffectiveUserMarket(nextMarket, dedicatedBeefTV);
    setMarket(normalized);
    if (!dedicatedBeefTV) {
      localStorage.setItem('admin-user-market', normalized);
    }
    setActivePage(1);
    const { searchKeyword, searchGroup } = getFormValues();
    if (searchKeyword === '' && searchGroup === '') {
      await loadUsers(1, pageSize, normalized);
    } else {
      await searchUsers(1, pageSize, searchKeyword, searchGroup, normalized);
    }
  };

  // Manage user operations (promote, demote, enable, disable, delete)
  const manageUser = async (userId, action, record) => {
    // Trigger loading state to force table re-render
    setLoading(true);

    const res = await API.post('/api/user/manage', {
      id: userId,
      action,
    });

    const { success, message } = res.data;
    if (success) {
      showSuccess(t('操作成功完成！'));
      const user = res.data.data;

      // Create a new array and new object to ensure React detects changes
      const newUsers = users.map((u) => {
        if (u.id === userId) {
          if (action === 'delete') {
            return { ...u, DeletedAt: new Date() };
          }
          return { ...u, status: user.status, role: user.role };
        }
        return u;
      });

      setUsers(newUsers);
    } else {
      showError(message);
    }

    setLoading(false);
  };

  const setUserRiskControlWhitelist = async (user, whitelisted) => {
    if (!user?.id) {
      return;
    }
    setRiskWhitelistTogglingUserId(user.id);
    try {
      const res = await API.put(`/api/user/${user.id}/risk_control_whitelist`, {
        whitelisted,
      });
      const { success, message, data } = res.data;
      if (success) {
        const nextWhitelisted =
          data?.risk_control_whitelisted ?? Boolean(whitelisted);
        setUsers((prevUsers) =>
          prevUsers.map((item) =>
            item.id === user.id
              ? {
                  ...item,
                  risk_control_whitelisted: nextWhitelisted,
                }
              : item,
          ),
        );
        showSuccess(
          nextWhitelisted ? t('已加入风控白名单') : t('已移出风控白名单'),
        );
      } else {
        showError(message);
      }
    } catch (error) {
      showError(error.response?.data?.message || error.message);
    } finally {
      setRiskWhitelistTogglingUserId(null);
    }
  };

  const resetUserPasskey = async (user) => {
    if (!user) {
      return;
    }
    try {
      const res = await API.delete(`/api/user/${user.id}/reset_passkey`);
      const { success, message } = res.data;
      if (success) {
        showSuccess(t('Passkey 已重置'));
      } else {
        showError(message || t('操作失败，请重试'));
      }
    } catch (error) {
      showError(t('操作失败，请重试'));
    }
  };

  const resetUserTwoFA = async (user) => {
    if (!user) {
      return;
    }
    try {
      const res = await API.delete(`/api/user/${user.id}/2fa`);
      const { success, message } = res.data;
      if (success) {
        showSuccess(t('二步验证已重置'));
      } else {
        showError(message || t('操作失败，请重试'));
      }
    } catch (error) {
      showError(t('操作失败，请重试'));
    }
  };

  // Handle page change
  const handlePageChange = (page) => {
    clearSelection();
    setActivePage(page);
    const { searchKeyword, searchGroup } = getFormValues();
    if (searchKeyword === '' && searchGroup === '') {
      loadUsers(page, pageSize).then();
    } else {
      searchUsers(page, pageSize, searchKeyword, searchGroup).then();
    }
  };

  // Handle page size change
  const handlePageSizeChange = async (size) => {
    localStorage.setItem('page-size', size + '');
    setPageSize(size);
    setActivePage(1);
    clearSelection();
    const { searchKeyword, searchGroup } = getFormValues();
    try {
      if (searchKeyword === '' && searchGroup === '') {
        await loadUsers(1, size, effectiveMarket);
      } else {
        await searchUsers(1, size, searchKeyword, searchGroup, effectiveMarket);
      }
    } catch (reason) {
      showError(reason);
    }
  };

  // Handle table row styling for disabled/deleted users
  const handleRow = (record, index) => {
    if (record.DeletedAt !== null || record.status !== 1) {
      return {
        style: {
          background: 'var(--semi-color-disabled-border)',
        },
      };
    } else {
      return {};
    }
  };

  // Refresh data
  const refresh = async (page = activePage) => {
    const { searchKeyword, searchGroup } = getFormValues();
    if (searchKeyword === '' && searchGroup === '') {
      await loadUsers(page, pageSize);
    } else {
      await searchUsers(page, pageSize, searchKeyword, searchGroup);
    }
  };

  // Fetch groups data
  const fetchGroups = async () => {
    try {
      let res = await API.get(`/api/group/`);
      if (res === undefined) {
        return;
      }
      setGroupOptions(
        res.data.data.map((group) => ({
          label: group,
          value: group,
        })),
      );
    } catch (error) {
      showError(error.message);
    }
  };

  // Modal control functions
  const closeAddUser = () => {
    setShowAddUser(false);
  };

  const closeEditUser = () => {
    setShowEditUser(false);
    setEditingUser({
      id: undefined,
    });
  };

  // Initialize data on component mount
  useEffect(() => {
    loadUsers(1, pageSize, effectiveMarket)
      .then()
      .catch((reason) => {
        showError(reason);
      });
    fetchGroups().then();
  }, []);

  // Re-lock and reload if /api/status resolves dedicated BeefTV mode after cold mount
  useEffect(() => {
    if (dedicatedBeefTV && loadedMarketRef.current !== USER_MARKETS.enterprise) {
      setMarket(USER_MARKETS.enterprise);
      setActivePage(1);
      const { searchKeyword, searchGroup } = getFormValues();
      const reload =
        searchKeyword === '' && searchGroup === ''
          ? loadUsers(1, pageSize, USER_MARKETS.enterprise)
          : searchUsers(
              1,
              pageSize,
              searchKeyword,
              searchGroup,
              USER_MARKETS.enterprise,
            );
      reload.catch((reason) => {
        showError(reason);
      });
    }
  }, [dedicatedBeefTV]);

  return {
    // Data state
    users,
    loading,
    activePage,
    pageSize,
    userCount,
    market: effectiveMarket,
    dedicatedBeefTV,
    searching,
    groupOptions,
    riskWhitelistTogglingUserId,
    selectedRowKeys,
    selectedUsers,
    rowSelection,
    discountByUserId,
    grantUsers,
    showGrantRechargeDiscount,
    openGrantRechargeDiscount,
    closeGrantRechargeDiscount,
    mergeDiscountStatuses,

    // Modal state
    showAddUser,
    showEditUser,
    editingUser,
    setShowAddUser,
    setShowEditUser,
    setEditingUser,

    // Form state
    formInitValues,
    formApi,
    setFormApi,

    // UI state
    compactMode,
    setCompactMode,
    changeMarket,

    // Actions
    loadUsers,
    searchUsers,
    manageUser,
    setUserRiskControlWhitelist,
    resetUserPasskey,
    resetUserTwoFA,
    handlePageChange,
    handlePageSizeChange,
    handleRow,
    refresh,
    closeAddUser,
    closeEditUser,
    getFormValues,

    // Translation
    t,
  };
};
