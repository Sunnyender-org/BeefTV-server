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
import { Modal } from '@douyinfe/semi-ui';
import { UserContext } from '../../context/User';
import { StatusContext } from '../../context/Status';
import {
  API,
  copy,
  isAdmin,
  renderQuotaForGroup,
  showError,
  showSuccess,
  timestamp2string,
} from '../../helpers';
import { buildTaskLogExpandItems } from '../../helpers/task-log-billing';
import { ITEMS_PER_PAGE } from '../../constants';
import { CHANNEL_OPTIONS } from '../../constants/channel.constants';
import { useTableCompactMode } from '../common/useTableCompactMode';

const taskLogPlatformLabel = (platform) => {
  const raw = String(platform || '').trim();
  if (!raw) return '';
  const option = CHANNEL_OPTIONS.find((opt) => String(opt.value) === raw);
  return option?.label || raw;
};

export const useTaskLogsData = () => {
  const { t } = useTranslation();

  // Define column keys for selection
  const COLUMN_KEYS = {
    SUBMIT_TIME: 'submit_time',
    FINISH_TIME: 'finish_time',
    DURATION: 'duration',
    CHANNEL: 'channel',
    USERNAME: 'username',
    MODEL: 'model',
    PLATFORM: 'platform',
    TYPE: 'type',
    TASK_ID: 'task_id',
    OFFICIAL_TASK_ID: 'official_task_id',
    TASK_STATUS: 'task_status',
    PROGRESS: 'progress',
    COST: 'cost',
    FAIL_REASON: 'fail_reason',
    RESULT_URL: 'result_url',
  };

  // Basic state
  const [logs, setLogs] = useState([]);
  const [loading, setLoading] = useState(false);
  const [activePage, setActivePage] = useState(1);
  const [logCount, setLogCount] = useState(0);
  const [pageSize, setPageSize] = useState(ITEMS_PER_PAGE);

  // User and admin
  const [userState] = useContext(UserContext);
  useContext(StatusContext);
  const sessionRole = userState?.user?.role;
  const isAdminUser =
    typeof sessionRole === 'number' ? sessionRole >= 10 : isAdmin();
  const requestSeqRef = useRef(0);
  // Role-specific storage key to prevent different roles from overwriting each other
  const STORAGE_KEY = isAdminUser
    ? 'task-logs-table-columns-admin-v2'
    : 'task-logs-table-columns-user-v2';

  // Modal state
  const [isModalOpen, setIsModalOpen] = useState(false);
  const [modalContent, setModalContent] = useState('');

  // 新增：视频预览弹窗状态
  const [isVideoModalOpen, setIsVideoModalOpen] = useState(false);
  const [videoUrl, setVideoUrl] = useState('');

  // Audio preview modal state
  const [isAudioModalOpen, setIsAudioModalOpen] = useState(false);
  const [audioClips, setAudioClips] = useState([]);

  // User info modal state
  const [showUserInfo, setShowUserInfoModal] = useState(false);
  const [userInfoData, setUserInfoData] = useState(null);

  // Form state
  const [formApi, setFormApi] = useState(null);
  let now = new Date();
  let zeroNow = new Date(now.getFullYear(), now.getMonth(), now.getDate());

  const formInitValues = {
    market: '',
    channel_id: '',
    task_id: '',
    model_name: '',
    group: '',
    username: '',
    status: '',
    dateRange: [
      timestamp2string(zeroNow.getTime() / 1000),
      timestamp2string(now.getTime() / 1000 + 3600),
    ],
  };

  // Column visibility state
  const [visibleColumns, setVisibleColumns] = useState({});
  const [showColumnSelector, setShowColumnSelector] = useState(false);

  // Compact mode
  const [compactMode, setCompactMode] = useTableCompactMode('taskLogs');

  // Load saved column preferences from localStorage
  useEffect(() => {
    const savedColumns = localStorage.getItem(STORAGE_KEY);
    if (savedColumns) {
      try {
        const parsed = JSON.parse(savedColumns);
        const defaults = getDefaultColumnVisibility();
        const merged = { ...defaults, ...parsed };

        // For non-admin users, force-hide admin-only columns (does not touch admin settings)
        if (!isAdminUser) {
          merged[COLUMN_KEYS.CHANNEL] = false;
          merged[COLUMN_KEYS.USERNAME] = false;
          merged[COLUMN_KEYS.OFFICIAL_TASK_ID] = false;
        }
        setVisibleColumns(merged);
      } catch (e) {
        console.error('Failed to parse saved column preferences', e);
        initDefaultColumns();
      }
    } else {
      initDefaultColumns();
    }
  }, []);

  // Get default column visibility based on user role
  const getDefaultColumnVisibility = () => {
    return {
      [COLUMN_KEYS.SUBMIT_TIME]: true,
      [COLUMN_KEYS.FINISH_TIME]: false,
      [COLUMN_KEYS.DURATION]: false,
      [COLUMN_KEYS.CHANNEL]: isAdminUser,
      [COLUMN_KEYS.USERNAME]: isAdminUser,
      [COLUMN_KEYS.MODEL]: true,
      [COLUMN_KEYS.PLATFORM]: false,
      [COLUMN_KEYS.TYPE]: true,
      [COLUMN_KEYS.TASK_ID]: false,
      [COLUMN_KEYS.OFFICIAL_TASK_ID]: false,
      [COLUMN_KEYS.TASK_STATUS]: true,
      [COLUMN_KEYS.PROGRESS]: false,
      [COLUMN_KEYS.COST]: true,
      [COLUMN_KEYS.FAIL_REASON]: true,
      [COLUMN_KEYS.RESULT_URL]: true,
    };
  };

  // Initialize default column visibility
  const initDefaultColumns = () => {
    const defaults = getDefaultColumnVisibility();
    setVisibleColumns(defaults);
    localStorage.setItem(STORAGE_KEY, JSON.stringify(defaults));
  };

  // Handle column visibility change
  const handleColumnVisibilityChange = (columnKey, checked) => {
    const updatedColumns = { ...visibleColumns, [columnKey]: checked };
    setVisibleColumns(updatedColumns);
  };

  // Handle "Select All" checkbox
  const handleSelectAll = (checked) => {
    const allKeys = Object.keys(COLUMN_KEYS).map((key) => COLUMN_KEYS[key]);
    const updatedColumns = {};

    allKeys.forEach((key) => {
      if (
        (key === COLUMN_KEYS.CHANNEL ||
          key === COLUMN_KEYS.USERNAME ||
          key === COLUMN_KEYS.OFFICIAL_TASK_ID) &&
        !isAdminUser
      ) {
        updatedColumns[key] = false;
      } else {
        updatedColumns[key] = checked;
      }
    });

    setVisibleColumns(updatedColumns);
  };

  // Persist column settings to the role-specific STORAGE_KEY
  useEffect(() => {
    if (Object.keys(visibleColumns).length > 0) {
      localStorage.setItem(STORAGE_KEY, JSON.stringify(visibleColumns));
    }
  }, [visibleColumns]);

  // Get form values helper function
  const getFormValues = () => {
    const formValues = formApi ? formApi.getValues() : {};

    // 处理时间范围
    let start_timestamp = timestamp2string(zeroNow.getTime() / 1000);
    let end_timestamp = timestamp2string(now.getTime() / 1000 + 3600);

    if (
      formValues.dateRange &&
      Array.isArray(formValues.dateRange) &&
      formValues.dateRange.length === 2
    ) {
      start_timestamp = formValues.dateRange[0];
      end_timestamp = formValues.dateRange[1];
    }

    return {
      market: formValues.market || '',
      channel_id: formValues.channel_id || '',
      task_id: formValues.task_id || '',
      model_name: formValues.model_name || '',
      group: formValues.group || '',
      username: formValues.username || '',
      status: formValues.status || '',
      start_timestamp,
      end_timestamp,
    };
  };

  // Enrich logs data
  const enrichLogs = (items) => {
    return items.map((log) => ({
      ...log,
      timestamp2string: timestamp2string(log.created_at),
      key: '' + log.id,
    }));
  };

  const expandData = {};
  logs.forEach((log) => {
    expandData[log.key] = buildTaskLogExpandItems({
      record: {
        ...log,
        platform: taskLogPlatformLabel(log.platform),
      },
      formatQuota: (quota) =>
        renderQuotaForGroup(quota, log.market || log.group, 2),
      t,
      isAdminUser,
    });
  });

  const hasExpandableRows = () =>
    Object.values(expandData).some((items) => items && items.length > 0);

  // Sync page data
  const syncPageData = (payload) => {
    const items = enrichLogs(payload.items || []);
    setLogs(items);
    setLogCount(payload.total || 0);
    setActivePage(payload.page || 1);
    setPageSize(payload.page_size || pageSize);
  };

  // Load logs function
  const loadLogs = async (page = 1, size = pageSize) => {
    const seq = ++requestSeqRef.current;
    setLoading(true);
    try {
      const {
        market,
        channel_id,
        task_id,
        model_name,
        group,
        username,
        status,
        start_timestamp,
        end_timestamp,
      } = getFormValues();
      let localStartTimestamp = parseInt(Date.parse(start_timestamp) / 1000);
      let localEndTimestamp = parseInt(Date.parse(end_timestamp) / 1000);
      const params = new URLSearchParams({
        p: String(page),
        page_size: String(size),
        task_id,
        model_name,
        group,
        status,
        start_timestamp: String(localStartTimestamp),
        end_timestamp: String(localEndTimestamp),
      });
      if (isAdminUser) {
        params.set('channel_id', channel_id);
        params.set('username', username);
        if (market) {
          params.set('market', market);
        }
      }
      let url = isAdminUser
        ? `/api/task/?${params.toString()}`
        : `/api/task/self?${params.toString()}`;
      const res = await API.get(url);
      if (seq !== requestSeqRef.current) return;
      const { success, message, data } = res.data;
      if (success) {
        syncPageData(data);
      } else {
        showError(message);
      }
    } catch {
      // Error toast is already handled by API interceptor.
    } finally {
      if (seq === requestSeqRef.current) {
        setLoading(false);
      }
    }
  };

  // Page handlers
  const handlePageChange = (page) => {
    loadLogs(page, pageSize).then();
  };

  const handlePageSizeChange = async (size) => {
    localStorage.setItem('task-page-size', size + '');
    await loadLogs(1, size);
  };

  // Refresh function
  const refresh = async () => {
    await loadLogs(1, pageSize);
  };

  // Copy text function
  const copyText = async (text) => {
    if (await copy(text)) {
      showSuccess(t('已复制：') + text);
    } else {
      Modal.error({ title: t('无法复制到剪贴板，请手动复制'), content: text });
    }
  };

  // Modal handlers
  const openContentModal = (content) => {
    setModalContent(content);
    setIsModalOpen(true);
  };

  // 新增：打开视频预览弹窗
  const openVideoModal = (url) => {
    setVideoUrl(url);
    setIsVideoModalOpen(true);
  };

  const openAudioModal = (clips) => {
    setAudioClips(clips);
    setIsAudioModalOpen(true);
  };

  // User info function
  const showUserInfoFunc = async (record) => {
    if (!isAdminUser) {
      return;
    }
    const res = await API.get(`/api/user/${record.user_id}`);
    const { success, message, data } = res.data;
    if (success) {
      setUserInfoData({
        ...data,
        // Match the clicked task's wallet, even if the account group changed.
        market:
          record.market || (record.group === 'global' ? 'global' : 'domestic'),
      });
      setShowUserInfoModal(true);
    } else {
      showError(message);
    }
  };

  // Initialize data
  useEffect(() => {
    const localPageSize =
      parseInt(localStorage.getItem('task-page-size')) || ITEMS_PER_PAGE;
    setPageSize(localPageSize);
    loadLogs(1, localPageSize).then();
  }, []);

  return {
    // Basic state
    logs,
    expandData,
    hasExpandableRows,
    loading,
    activePage,
    logCount,
    pageSize,
    isAdminUser,

    // Modal state
    isModalOpen,
    setIsModalOpen,
    modalContent,

    // 新增：视频弹窗状态
    isVideoModalOpen,
    setIsVideoModalOpen,
    videoUrl,

    // Audio preview modal
    isAudioModalOpen,
    setIsAudioModalOpen,
    audioClips,

    // Form state
    formApi,
    setFormApi,
    formInitValues,
    getFormValues,

    // Column visibility
    visibleColumns,
    showColumnSelector,
    setShowColumnSelector,
    handleColumnVisibilityChange,
    handleSelectAll,
    initDefaultColumns,
    COLUMN_KEYS,

    // Compact mode
    compactMode,
    setCompactMode,

    // User info modal
    showUserInfo,
    setShowUserInfoModal,
    userInfoData,
    showUserInfoFunc,

    // Functions
    loadLogs,
    handlePageChange,
    handlePageSizeChange,
    refresh,
    copyText,
    openContentModal,
    openVideoModal,
    openAudioModal,
    enrichLogs,
    syncPageData,

    // Translation
    t,
  };
};
