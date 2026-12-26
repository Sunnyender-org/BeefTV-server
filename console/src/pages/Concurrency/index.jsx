import React, { useCallback, useContext, useEffect, useMemo, useRef, useState } from 'react';
import {
  Button,
  Empty,
  Input,
  InputNumber,
  Modal,
  Select,
  Space,
  Switch,
  TabPane,
  Table,
  Tabs,
  Tag,
} from '@douyinfe/semi-ui';
import { Plus, RefreshCw, Search } from 'lucide-react';
import { StatusContext } from '../../context/Status';
import { API } from '../../helpers/api';
import { showError, showSuccess } from '../../helpers/utils.jsx';
import './concurrency.css';

const EXTERNAL_API_DISABLED_KEY = 'token_setting.external_api_disabled';
const MANUAL_CREATION_DISABLED_KEY = 'token_setting.manual_token_creation_disabled';
const MAX_CONCURRENT_KEY = 'token_setting.external_api_max_concurrent_per_user';
const IMAGE_IPM_KEY = 'token_setting.external_api_image_ipm_per_user';
const REQUEST_RPM_KEY = 'token_setting.external_api_request_rpm_per_user';

const MAX_CONCURRENT_LIMIT = 10000;
const MAX_RATE_LIMIT = 100000;

const CATEGORY_SELECT_OPTIONS = [
  { value: 'all', label: '全部类型' },
  { value: 'video', label: '视频' },
  { value: 'image', label: '图片' },
  { value: 'audio', label: '音频' },
  { value: 'text', label: '对话' },
  { value: '3d', label: '3D' },
  { value: 'other', label: '其他' },
];

const CATEGORY_LABELS = {
  video: '视频',
  image: '图片',
  audio: '音频',
  text: '对话',
  '3d': '3D',
  other: '其他',
};

function clampInt(raw, max) {
  if (raw === '' || raw === null || raw === undefined) return 0;
  const num = Math.floor(Number(raw));
  if (!Number.isFinite(num) || num <= 0) return 0;
  return max ? Math.min(num, max) : num;
}

function parseDraftInt(raw, max) {
  if (raw === '' || raw === null || raw === undefined) return '';
  return clampInt(raw, max);
}

function formatModelOverrideSummary(entry) {
  const parts = [];
  if (Number(entry?.max_concurrent || 0) > 0) parts.push(`并发 ${entry.max_concurrent}`);
  if (Number(entry?.request_rpm || 0) > 0) parts.push(`RPM ${entry.request_rpm}`);
  return parts.join(' / ');
}

export default function ConcurrencyPage() {
  const statusContext = useContext(StatusContext);
  const statusState = Array.isArray(statusContext) ? statusContext[0] : statusContext?.state;
  const statusDispatch = Array.isArray(statusContext) ? statusContext[1] : statusContext?.dispatch;
  const statusRef = useRef(statusState?.status || {});
  statusRef.current = statusState?.status || {};
  const statusDispatchRef = useRef(statusDispatch);
  statusDispatchRef.current = statusDispatch;

  const [loading, setLoading] = useState(true);
  const [loadFailed, setLoadFailed] = useState(false);
  const [activeTab, setActiveTab] = useState('models');
  const [globalState, setGlobalState] = useState({
    external_api_disabled: false,
    manual_token_creation_disabled: false,
    max_concurrent_per_user: 0,
    image_ipm_per_user: 0,
    request_rpm_per_user: 0,
    can_edit_global_switches: false,
    can_edit_global_limits: false,
    can_edit_model_limits: false,
  });
  const [draftDefaults, setDraftDefaults] = useState({
    max_concurrent_per_user: 0,
    image_ipm_per_user: 0,
    request_rpm_per_user: 0,
  });
  const [models, setModels] = useState([]);
  const [userOverrides, setUserOverrides] = useState([]);
  const [savingGlobalKey, setSavingGlobalKey] = useState('');

  // Model table filters
  const [modelSearch, setModelSearch] = useState('');
  const [scopeFilter, setScopeFilter] = useState('all');
  const [modelCategory, setModelCategory] = useState('all');

  // Inline row editing state
  const [editingModel, setEditingModel] = useState(null);
  const [editingDraft, setEditingDraft] = useState({ max_concurrent: 0, request_rpm: 0 });
  const [modelSaving, setModelSaving] = useState(false);

  // Add custom model modal (only for model IDs not already in table)
  const [modelModalOpen, setModelModalOpen] = useState(false);
  const [modelForm, setModelForm] = useState({ model: '', max_concurrent: '', request_rpm: '' });

  // User override tab filters
  const [userSearch, setUserSearch] = useState('');
  const [userModelFilter, setUserModelFilter] = useState('');

  // User override modal
  const [userModalOpen, setUserModalOpen] = useState(false);
  const [userOptions, setUserOptions] = useState([]);
  const [userSearchLoading, setUserSearchLoading] = useState(false);
  const [userForm, setUserForm] = useState({
    userId: null,
    userLabel: '',
    model: '',
    max_concurrent: '',
    request_rpm: '',
    lockedUser: false,
    isEdit: false,
  });
  const [userSaving, setUserSaving] = useState(false);

  const mountedRef = useRef(true);
  const loadGenRef = useRef(0);
  const searchSeqRef = useRef(0);
  const confirmRef = useRef(null);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      loadGenRef.current += 1;
      confirmRef.current?.destroy?.();
      confirmRef.current = null;
    };
  }, []);

  const syncStatusContext = useCallback(patch => {
    const dispatch = statusDispatchRef.current;
    if (typeof dispatch !== 'function') return;
    const nextStatus = { ...(statusRef.current || {}), ...patch };
    statusRef.current = nextStatus;
    dispatch({ type: 'set', payload: nextStatus });
  }, []);

  const loadData = useCallback(async () => {
    const gen = ++loadGenRef.current;
    setLoading(true);
    setLoadFailed(false);
    try {
      const res = await API.get('/api/admin/external-api-concurrency', { forceRefresh: true });
      if (!mountedRef.current || gen !== loadGenRef.current) return;
      if (!res?.data?.success || !res?.data?.data) {
        setLoadFailed(true);
        showError(res?.data?.message || '并发配置加载失败');
        return;
      }
      const data = res.data.data;
      const g = data.global || {};
      const nextGlobal = {
        external_api_disabled: Boolean(g.external_api_disabled),
        manual_token_creation_disabled: Boolean(g.manual_token_creation_disabled),
        max_concurrent_per_user: Number(g.max_concurrent_per_user || 0),
        image_ipm_per_user: Number(g.image_ipm_per_user || 0),
        request_rpm_per_user: Number(g.request_rpm_per_user || 0),
        can_edit_global_switches: Boolean(g.can_edit_global_switches),
        can_edit_global_limits: Boolean(g.can_edit_global_limits),
        can_edit_model_limits: Boolean(g.can_edit_model_limits),
      };
      setGlobalState(nextGlobal);
      setDraftDefaults({
        max_concurrent_per_user: nextGlobal.max_concurrent_per_user,
        image_ipm_per_user: nextGlobal.image_ipm_per_user,
        request_rpm_per_user: nextGlobal.request_rpm_per_user,
      });
      setModels(Array.isArray(data.models) ? data.models : []);
      setUserOverrides(Array.isArray(data.user_overrides) ? data.user_overrides : []);
    } catch (err) {
      if (mountedRef.current && gen === loadGenRef.current) {
        setLoadFailed(true);
        showError(err?.message || '并发配置加载失败');
      }
    } finally {
      if (mountedRef.current && gen === loadGenRef.current) {
        setLoading(false);
      }
    }
  }, []);

  useEffect(() => {
    loadData();
  }, [loadData]);

  const defaultsDirty =
    clampInt(draftDefaults.max_concurrent_per_user, MAX_CONCURRENT_LIMIT) !== globalState.max_concurrent_per_user ||
    clampInt(draftDefaults.image_ipm_per_user, MAX_RATE_LIMIT) !== globalState.image_ipm_per_user ||
    clampInt(draftDefaults.request_rpm_per_user, MAX_RATE_LIMIT) !== globalState.request_rpm_per_user;

  const updateGlobalSwitch = async (key, nextValue, okMessage) => {
    if (!globalState.can_edit_global_switches || savingGlobalKey) return;
    setSavingGlobalKey(key);
    try {
      const res = await API.put('/api/option/', { key, value: String(Boolean(nextValue)) });
      if (!res?.data?.success) {
        showError(res?.data?.message || '保存失败');
        return;
      }
      const val = Boolean(nextValue);
      if (key === EXTERNAL_API_DISABLED_KEY) {
        setGlobalState(prev => ({ ...prev, external_api_disabled: val }));
        syncStatusContext({ external_api_disabled: val });
      } else if (key === MANUAL_CREATION_DISABLED_KEY) {
        setGlobalState(prev => ({ ...prev, manual_token_creation_disabled: val }));
        syncStatusContext({ manual_token_creation_disabled: val });
      }
      showSuccess(okMessage);
    } catch (err) {
      showError(err?.message || '保存失败');
    } finally {
      if (mountedRef.current) setSavingGlobalKey('');
    }
  };

  const handleTogglePause = checked => {
    if (checked) {
      if (confirmRef.current) return;
      confirmRef.current = Modal.confirm({
        title: '暂停全站外部 API 调用',
        content:
          '开启后外部手动 API Key 无法发起新请求。客户端登录、网页在线体验与已有任务查询不受影响。',
        okText: '确认暂停',
        cancelText: '取消',
        okButtonProps: { type: 'danger' },
        onOk: () => updateGlobalSwitch(EXTERNAL_API_DISABLED_KEY, true, '已暂停外部 API 调用'),
        onCancel: () => {
          confirmRef.current = null;
        },
        afterClose: () => {
          confirmRef.current = null;
        },
      });
      return;
    }
    updateGlobalSwitch(EXTERNAL_API_DISABLED_KEY, false, '已恢复外部 API 调用');
  };

  const handleSaveGlobalDefaults = async () => {
    if (!globalState.can_edit_global_limits || !defaultsDirty || savingGlobalKey) return;
    const nextConc = clampInt(draftDefaults.max_concurrent_per_user, MAX_CONCURRENT_LIMIT);
    const nextIPM = clampInt(draftDefaults.image_ipm_per_user, MAX_RATE_LIMIT);
    const nextRPM = clampInt(draftDefaults.request_rpm_per_user, MAX_RATE_LIMIT);
    const updates = [];
    if (nextConc !== globalState.max_concurrent_per_user) {
      updates.push([MAX_CONCURRENT_KEY, String(nextConc)]);
    }
    if (nextIPM !== globalState.image_ipm_per_user) {
      updates.push([IMAGE_IPM_KEY, String(nextIPM)]);
    }
    if (nextRPM !== globalState.request_rpm_per_user) {
      updates.push([REQUEST_RPM_KEY, String(nextRPM)]);
    }
    if (updates.length === 0) return;

    setSavingGlobalKey('defaults');
    try {
      const results = await Promise.allSettled(
        updates.map(([key, value]) => API.put('/api/option/', { key, value })),
      );
      const failed = results.find(
        item => item.status === 'rejected' || !item.value?.data?.success,
      );
      if (failed) {
        showError(failed.reason?.message || failed.value?.data?.message || '保存失败');
        await loadData();
        return;
      }
      showSuccess('已保存全站默认');
      await loadData();
    } finally {
      if (mountedRef.current) setSavingGlobalKey('');
    }
  };

  const startInlineEdit = record => {
    if (!globalState.can_edit_model_limits || modelSaving) return;
    setEditingModel(record.model);
    setEditingDraft({
      max_concurrent: Number(record.max_concurrent || 0),
      request_rpm: Number(record.request_rpm || 0),
    });
  };

  const cancelInlineEdit = () => {
    if (modelSaving) return;
    setEditingModel(null);
  };

  const openNewModel = () => {
    setModelForm({ model: '', max_concurrent: '', request_rpm: '' });
    setModelModalOpen(true);
  };

  const saveModelLimit = async (payload, { closeModal = false, clearInline = false } = {}) => {
    const modelName = String(payload.model || '').trim().toLowerCase();
    if (!modelName) {
      showError('请填写模型 ID');
      return;
    }
    const maxConc = clampInt(payload.max_concurrent, MAX_CONCURRENT_LIMIT);
    const reqRPM = clampInt(payload.request_rpm, MAX_RATE_LIMIT);
    if (closeModal && maxConc === 0 && reqRPM === 0) {
      showError('请至少填写外部并发或外部 RPM 中的一项（大于 0）');
      return;
    }
    setModelSaving(true);
    try {
      const res = await API.put('/api/admin/external-api-concurrency/models', {
        model: modelName,
        max_concurrent: maxConc,
        request_rpm: reqRPM,
      });
      if (!res?.data?.success) {
        showError(res?.data?.message || '保存失败');
        return;
      }
      const existingModel = models.find(item => item.model === modelName);
      const hadCustomRule = Boolean(
        existingModel && (existingModel.max_concurrent > 0 || existingModel.request_rpm > 0),
      );
      showSuccess(
        maxConc === 0 && reqRPM === 0
          ? hadCustomRule
            ? `已恢复 ${modelName} 跟随全站默认`
            : `${modelName} 保持跟随全站默认`
          : `已保存 ${modelName}`,
      );
      if (closeModal) setModelModalOpen(false);
      if (clearInline) setEditingModel(null);
      await loadData();
    } catch (err) {
      showError(err?.message || '保存失败');
    } finally {
      if (mountedRef.current) setModelSaving(false);
    }
  };

  const handleResetModel = record => {
    Modal.confirm({
      title: `重置 ${record.model}`,
      content: '清除独立并发与 RPM，恢复跟随全站默认。',
      okText: '确认重置',
      cancelText: '取消',
      onOk: () => saveModelLimit({ model: record.model, max_concurrent: 0, request_rpm: 0 }),
    });
  };

  const handleInlineKeyDown = (e, modelName) => {
    if (e.key === 'Enter') {
      e.preventDefault();
      saveModelLimit({ model: modelName, ...editingDraft }, { clearInline: true });
    } else if (e.key === 'Escape') {
      e.preventDefault();
      cancelInlineEdit();
    }
  };

  const searchRemoteUsers = useCallback(async keyword => {
    const q = String(keyword || '').trim();
    const seq = ++searchSeqRef.current;
    if (!q) {
      setUserOptions([]);
      setUserSearchLoading(false);
      return;
    }
    setUserSearchLoading(true);
    try {
      const res = await API.get(
        `/api/user/search?keyword=${encodeURIComponent(q)}&p=1&page_size=20`,
      );
      const items = res?.data?.data?.items || res?.data?.data || [];
      if (mountedRef.current && seq === searchSeqRef.current && Array.isArray(items)) {
        setUserOptions(
          items.map(u => ({
            value: u.id,
            label: `${u.username}${u.email ? ` (${u.email})` : ''}`,
          })),
        );
      }
    } catch {
      // Non-fatal dropdown error
    } finally {
      if (mountedRef.current && seq === searchSeqRef.current) setUserSearchLoading(false);
    }
  }, []);

  const openAddUserOverride = (userRecord = null, presetModel = '', presetEntry = null) => {
    if (userRecord) {
      setUserForm({
        userId: userRecord.id,
        userLabel: `${userRecord.username}${userRecord.email ? ` (${userRecord.email})` : ''}`,
        model: presetModel || '',
        max_concurrent: Number(presetEntry?.max_concurrent || 0) > 0 ? Number(presetEntry.max_concurrent) : '',
        request_rpm: Number(presetEntry?.request_rpm || 0) > 0 ? Number(presetEntry.request_rpm) : '',
        lockedUser: true,
        isEdit: Boolean(presetEntry),
      });
    } else {
      setUserForm({
        userId: null,
        userLabel: '',
        model: presetModel || '',
        max_concurrent: '',
        request_rpm: '',
        lockedUser: false,
        isEdit: false,
      });
      setUserOptions([]);
    }
    setUserModalOpen(true);
  };

  const saveUserModelOverride = async (
    userId,
    modelName,
    maxConc,
    reqRPM,
    closeModal = false,
    isAddMode = false,
  ) => {
    const normModel = String(modelName || '').trim().toLowerCase();
    if (!userId || !normModel) {
      showError('请选择用户并填写模型 ID');
      return;
    }
    const cleanConc = clampInt(maxConc, MAX_CONCURRENT_LIMIT);
    const cleanRPM = clampInt(reqRPM, MAX_RATE_LIMIT);
    const existingUser = userOverrides.find(u => u.id === userId);
    const hadOverride = Boolean(existingUser?.external_api_model_limits?.[normModel]);
    if (isAddMode && cleanConc === 0 && cleanRPM === 0 && !hadOverride) {
      showError('请至少填写外部并发或外部 RPM 中的一项（大于 0）');
      return;
    }
    setUserSaving(true);
    try {
      const res = await API.put(`/api/user/${userId}/concurrency`, {
        external_api_model_limit_patch: {
          model: normModel,
          max_concurrent: cleanConc,
          request_rpm: cleanRPM,
        },
      });
      if (!res?.data?.success) {
        showError(res?.data?.message || '保存失败');
        return;
      }
      showSuccess(
        cleanConc === 0 && cleanRPM === 0
          ? hadOverride
            ? `已撤销 ${normModel} 特例`
            : `${normModel} 保持跟随默认`
          : `已保存 ${normModel} 特例`,
      );
      if (closeModal) setUserModalOpen(false);
      await loadData();
    } catch (err) {
      showError(err?.message || '保存失败');
    } finally {
      if (mountedRef.current) setUserSaving(false);
    }
  };

  const confirmRevokeUserModel = (userRecord, modelName) => {
    Modal.confirm({
      title: `撤销 ${userRecord.username} 的 ${modelName} 特例`,
      content: '撤销后将回落到模型默认或全站默认。',
      okText: '确认撤销',
      cancelText: '取消',
      okButtonProps: { type: 'danger' },
      onOk: () => saveUserModelOverride(userRecord.id, modelName, 0, 0, false, false),
    });
  };

  const scopeCounts = useMemo(() => {
    let selfHosted = 0;
    let commercial = 0;
    let custom = 0;
    for (const item of models) {
      if (item.self_hosted) selfHosted += 1;
      else commercial += 1;
      if (item.max_concurrent > 0 || item.request_rpm > 0) custom += 1;
    }
    return { all: models.length, self_hosted: selfHosted, commercial, custom };
  }, [models]);

  const scopeSegments = useMemo(() => {
    const items = [
      { key: 'all', label: '全部', count: scopeCounts.all },
      { key: 'self_hosted', label: '自部署', count: scopeCounts.self_hosted },
      { key: 'commercial', label: '商业模型', count: scopeCounts.commercial },
    ];
    if (globalState.can_edit_global_limits || scopeCounts.custom > 0) {
      items.push({ key: 'custom', label: '已单独设置', count: scopeCounts.custom });
    }
    return items;
  }, [scopeCounts, globalState.can_edit_global_limits]);

  const filteredModels = useMemo(() => {
    const q = modelSearch.trim().toLowerCase();
    return models.filter(item => {
      if (scopeFilter === 'self_hosted' && !item.self_hosted) return false;
      if (scopeFilter === 'commercial' && item.self_hosted) return false;
      if (scopeFilter === 'custom' && !(item.max_concurrent > 0 || item.request_rpm > 0)) {
        return false;
      }
      if (modelCategory !== 'all' && item.category !== modelCategory) return false;
      if (!q) return true;
      return (
        String(item.model || '').toLowerCase().includes(q) ||
        String(item.display_name || '').toLowerCase().includes(q)
      );
    });
  }, [models, scopeFilter, modelCategory, modelSearch]);

  const filteredUsers = useMemo(() => {
    const q = userSearch.trim().toLowerCase();
    const modelFilter = userModelFilter.trim().toLowerCase();
    return userOverrides.filter(u => {
      const modelKeys = Object.keys(u.external_api_model_limits || {});
      if (modelFilter && !modelKeys.includes(modelFilter)) return false;
      if (!q) return true;
      return (
        String(u.username || '').toLowerCase().includes(q) ||
        String(u.display_name || '').toLowerCase().includes(q) ||
        String(u.email || '').toLowerCase().includes(q) ||
        modelKeys.some(m => m.includes(q))
      );
    });
  }, [userOverrides, userModelFilter, userSearch]);

  const modelSelectOptions = useMemo(
    () =>
      models.map(m => ({
        value: m.model,
        label: m.display_name ? `${m.model} (${m.display_name})` : m.model,
      })),
    [models],
  );
  const modelSelectOptionsKey = useMemo(
    () => modelSelectOptions.map(o => o.value).join('\n'),
    [modelSelectOptions],
  );

  const renderLimitCell = (record, field, unit, globalDefault) => {
    const isEditing = editingModel === record.model && globalState.can_edit_model_limits;
    if (isEditing) {
      return (
        <div className='concurrency-inline-input'>
          <InputNumber
            size='small'
            value={editingDraft[field]}
            min={0}
            max={field === 'max_concurrent' ? MAX_CONCURRENT_LIMIT : MAX_RATE_LIMIT}
            precision={0}
            disabled={modelSaving}
            onKeyDown={e => handleInlineKeyDown(e, record.model)}
            onChange={v =>
              setEditingDraft(prev => ({
                ...prev,
                [field]: parseDraftInt(
                  v,
                  field === 'max_concurrent' ? MAX_CONCURRENT_LIMIT : MAX_RATE_LIMIT,
                ),
              }))
            }
          />
          <span className='concurrency-inline-unit'>{unit}</span>
        </div>
      );
    }
    if (!globalState.can_edit_global_limits) {
      return <span className='concurrency-muted'>仅超管可见</span>;
    }
    const val = Number(record[field] || 0);
    const content =
      val > 0 ? (
        <span className='concurrency-custom-val'>
          <span className='concurrency-custom-dot' aria-hidden='true' />
          {val} {unit}
        </span>
      ) : (
        <span className='concurrency-muted'>
          {globalDefault > 0 ? `默认 ${globalDefault}` : '默认不限'}
        </span>
      );
    if (!globalState.can_edit_model_limits) return content;
    return (
      <button
        type='button'
        className='concurrency-cell-trigger'
        title='点击直接修改'
        onClick={() => startInlineEdit(record)}
      >
        {content}
      </button>
    );
  };

  const modelColumns = [
    {
      title: '模型',
      dataIndex: 'model',
      render: (_, record) => {
        const metaParts = [];
        if (record.display_name) metaParts.push(record.display_name);
        metaParts.push(CATEGORY_LABELS[record.category] || '其他');
        return (
          <div className='concurrency-model-cell'>
            <div className='concurrency-model-row'>
              <span className='concurrency-model-id'>{record.model}</span>
              {record.self_hosted ? (
                <span className='concurrency-badge concurrency-badge--self'>自部署</span>
              ) : null}
              {record.channel_external_api_disabled ? (
                <span className='concurrency-badge concurrency-badge--danger'>已禁外部</span>
              ) : null}
            </div>
            <div className='concurrency-model-meta'>{metaParts.join(' · ')}</div>
          </div>
        );
      },
    },
    {
      title: '外部并发',
      dataIndex: 'max_concurrent',
      width: 136,
      render: (_, record) =>
        renderLimitCell(record, 'max_concurrent', '并发', globalState.max_concurrent_per_user),
    },
    {
      title: '外部 RPM',
      dataIndex: 'request_rpm',
      width: 144,
      render: (_, record) =>
        renderLimitCell(record, 'request_rpm', '次/分', globalState.request_rpm_per_user),
    },
    {
      title: '特例',
      dataIndex: 'user_override_count',
      width: 68,
      render: (count, record) =>
        count > 0 ? (
          <button
            type='button'
            className='concurrency-link-btn'
            onClick={() => {
              setUserModelFilter(record.model);
              setActiveTab('users');
            }}
          >
            {count} 人
          </button>
        ) : (
          <span className='concurrency-muted'>-</span>
        ),
    },
    {
      title: '操作',
      dataIndex: 'actions',
      width: 126,
      render: (_, record) => {
        if (!globalState.can_edit_model_limits) {
          return <span className='concurrency-muted'>仅超管可改</span>;
        }
        if (editingModel === record.model) {
          return (
            <Space spacing={6}>
              <Button
                size='small'
                theme='solid'
                className='concurrency-primary-btn'
                loading={modelSaving}
                onClick={() =>
                  saveModelLimit({ model: record.model, ...editingDraft }, { clearInline: true })
                }
              >
                保存
              </Button>
              <Button size='small' type='tertiary' disabled={modelSaving} onClick={cancelInlineEdit}>
                取消
              </Button>
            </Space>
          );
        }
        const hasCustom = record.max_concurrent > 0 || record.request_rpm > 0;
        return (
          <Space spacing={6}>
            <Button size='small' onClick={() => startInlineEdit(record)}>
              编辑
            </Button>
            {hasCustom ? (
              <Button size='small' type='tertiary' onClick={() => handleResetModel(record)}>
                重置
              </Button>
            ) : null}
          </Space>
        );
      },
    },
  ];

  const userColumns = [
    {
      title: '用户',
      dataIndex: 'username',
      width: 190,
      render: (_, record) => (
        <div className='concurrency-model-cell'>
          <span className='concurrency-user-name'>
            {record.username}
            {record.display_name && record.display_name !== record.username
              ? ` (${record.display_name})`
              : ''}
          </span>
          <span className='concurrency-muted'>{record.email || `ID ${record.id}`}</span>
        </div>
      ),
    },
    {
      title: '通用覆盖',
      dataIndex: 'generic',
      width: 110,
      render: (_, record) => {
        const items = [];
        if (record.external_api_max_concurrent > 0) {
          items.push(`并发 ${record.external_api_max_concurrent}`);
        }
        if (record.external_api_image_ipm > 0) {
          items.push(`IPM ${record.external_api_image_ipm}`);
        }
        if (record.external_api_request_rpm > 0) {
          items.push(`RPM ${record.external_api_request_rpm}`);
        }
        if (items.length === 0) return <span className='concurrency-muted'>跟随默认</span>;
        return (
          <div className='concurrency-generic-list'>
            {items.map(label => (
              <span key={label} className='concurrency-generic-val'>
                {label}
              </span>
            ))}
          </div>
        );
      },
    },
    {
      title: '按模型覆盖',
      dataIndex: 'external_api_model_limits',
      render: (_, record) => {
        const entries = Object.entries(record.external_api_model_limits || {}).sort(([a], [b]) =>
          a.localeCompare(b),
        );
        if (entries.length === 0) return <span className='concurrency-muted'>-</span>;
        return (
          <div className='concurrency-tag-list'>
            {entries.map(([modelName, entry]) => (
              <span key={modelName} className='concurrency-model-chip'>
                <button
                  type='button'
                  className='concurrency-chip-trigger'
                  disabled={!record.can_manage}
                  title={record.can_manage ? '编辑该模型特例' : '无权修改同级或更高级账号'}
                  onClick={() => openAddUserOverride(record, modelName, entry)}
                >
                  <code>{modelName}</code>
                  <span className='concurrency-chip-meta'>
                    <span className='concurrency-chip-sep'>·</span>
                    <span>{formatModelOverrideSummary(entry)}</span>
                  </span>
                </button>
                <button
                  type='button'
                  className='concurrency-chip-close'
                  aria-label={`撤销 ${record.username} 的 ${modelName} 特例`}
                  disabled={!record.can_manage}
                  onClick={() => confirmRevokeUserModel(record, modelName)}
                >
                  ×
                </button>
              </span>
            ))}
          </div>
        );
      },
    },
    {
      title: '操作',
      dataIndex: 'actions',
      width: 96,
      render: (_, record) => (
        <Button
          size='small'
          disabled={!record.can_manage}
          onClick={() => openAddUserOverride(record, '', null)}
        >
          加特例
        </Button>
      ),
    },
  ];

  const switchesDisabled =
    loading || !globalState.can_edit_global_switches || Boolean(savingGlobalKey);
  const defaultsDisabled =
    loading || !globalState.can_edit_global_limits || Boolean(savingGlobalKey);

  return (
    <div className='concurrency-page'>
      <header className='concurrency-header'>
        <h1 className='concurrency-title'>并发管理</h1>
        <Button icon={<RefreshCw size={15} />} loading={loading} onClick={loadData}>
          刷新
        </Button>
      </header>

      <section className='concurrency-global-card' aria-labelledby='concurrency-global-title'>
        <div className='concurrency-global-row'>
          <div className='concurrency-global-heading'>
            <h2 id='concurrency-global-title'>全站外部 API</h2>
            {!globalState.can_edit_global_switches ? (
              <span className='concurrency-badge'>仅超管可改</span>
            ) : null}
            {loadFailed ? (
              <span className='concurrency-badge concurrency-badge--danger'>加载失败</span>
            ) : null}
          </div>

          <div className='concurrency-switches'>
            <div className='concurrency-switch-item'>
              <span id='concurrency-pause-label'>暂停外部调用</span>
              <Switch
                size='small'
                aria-labelledby='concurrency-pause-label'
                checked={globalState.external_api_disabled}
                loading={savingGlobalKey === EXTERNAL_API_DISABLED_KEY}
                disabled={switchesDisabled}
                onChange={handleTogglePause}
              />
            </div>
            <div className='concurrency-switch-item'>
              <span id='concurrency-create-label'>禁止网页建 Key</span>
              <Switch
                size='small'
                aria-labelledby='concurrency-create-label'
                checked={globalState.manual_token_creation_disabled}
                loading={savingGlobalKey === MANUAL_CREATION_DISABLED_KEY}
                disabled={switchesDisabled}
                onChange={checked =>
                  updateGlobalSwitch(
                    MANUAL_CREATION_DISABLED_KEY,
                    checked,
                    checked ? '已禁止网页端创建 API Key' : '已恢复网页端创建 API Key',
                  )
                }
              />
            </div>
          </div>
        </div>

        <div className='concurrency-global-row'>
          <div className='concurrency-default-fields'>
            {globalState.can_edit_global_limits ? (
              <>
                <label className='concurrency-field'>
                  <span>默认并发</span>
                  <div className='concurrency-field-input'>
                    <InputNumber
                      value={draftDefaults.max_concurrent_per_user}
                      min={0}
                      max={MAX_CONCURRENT_LIMIT}
                      precision={0}
                      disabled={defaultsDisabled}
                      style={{ width: 108 }}
                      onChange={v =>
                        setDraftDefaults(prev => ({
                          ...prev,
                          max_concurrent_per_user: parseDraftInt(v, MAX_CONCURRENT_LIMIT),
                        }))
                      }
                    />
                  </div>
                </label>
                <label className='concurrency-field'>
                  <span>生图 IPM</span>
                  <div className='concurrency-field-input'>
                    <InputNumber
                      value={draftDefaults.image_ipm_per_user}
                      min={0}
                      max={MAX_RATE_LIMIT}
                      precision={0}
                      disabled={defaultsDisabled}
                      style={{ width: 108 }}
                      onChange={v =>
                        setDraftDefaults(prev => ({
                          ...prev,
                          image_ipm_per_user: parseDraftInt(v, MAX_RATE_LIMIT),
                        }))
                      }
                    />
                    <span className='concurrency-field-unit'>张/分</span>
                  </div>
                </label>
                <label className='concurrency-field'>
                  <span>总请求 RPM</span>
                  <div className='concurrency-field-input'>
                    <InputNumber
                      value={draftDefaults.request_rpm_per_user}
                      min={0}
                      max={MAX_RATE_LIMIT}
                      precision={0}
                      disabled={defaultsDisabled}
                      style={{ width: 108 }}
                      onChange={v =>
                        setDraftDefaults(prev => ({
                          ...prev,
                          request_rpm_per_user: parseDraftInt(v, MAX_RATE_LIMIT),
                        }))
                      }
                    />
                    <span className='concurrency-field-unit'>次/分</span>
                  </div>
                </label>
                <span className='concurrency-zero-hint'>0 为不限</span>
              </>
            ) : (
              <span className='concurrency-muted'>仅超管可见全站默认数值与全局模型规则</span>
            )}
          </div>

          {globalState.can_edit_global_limits ? (
            <Button
              theme='solid'
              className={defaultsDirty ? 'concurrency-primary-btn' : undefined}
              loading={savingGlobalKey === 'defaults'}
              disabled={defaultsDisabled || !defaultsDirty}
              onClick={handleSaveGlobalDefaults}
            >
              保存默认
            </Button>
          ) : null}
        </div>

        {globalState.external_api_disabled ? (
          <div className='concurrency-danger-banner' role='status'>
            已全站暂停外部 API 调用，客户端与网页不受影响
          </div>
        ) : null}
      </section>

      <Tabs activeKey={activeTab} onChange={key => setActiveTab(key)} type='line'>
        <TabPane tab={`按模型配置 (${models.length})`} itemKey='models'>
          <div className='concurrency-toolbar'>
            <div className='concurrency-filters'>
              <div className='concurrency-segments' role='tablist' aria-label='模型来源筛选'>
                {scopeSegments.map(seg => (
                  <button
                    key={seg.key}
                    type='button'
                    role='tab'
                    aria-selected={scopeFilter === seg.key}
                    className={`concurrency-segment${scopeFilter === seg.key ? ' is-active' : ''}`}
                    onClick={() => setScopeFilter(seg.key)}
                  >
                    <span>{seg.label}</span>
                    <span className='concurrency-segment-count'>{seg.count}</span>
                  </button>
                ))}
              </div>
              <Select
                value={modelCategory}
                optionList={CATEGORY_SELECT_OPTIONS}
                onChange={v => setModelCategory(v || 'all')}
                style={{ width: 112 }}
                aria-label='按类型筛选'
              />
              <Input
                className='concurrency-search'
                prefix={<Search size={14} />}
                placeholder='搜索模型'
                value={modelSearch}
                onChange={setModelSearch}
                showClear
                style={{ width: 200 }}
              />
            </div>

            {globalState.can_edit_model_limits ? (
              <Button
                theme='solid'
                className='concurrency-primary-btn'
                icon={<Plus size={15} />}
                onClick={openNewModel}
              >
                新增规则
              </Button>
            ) : null}
          </div>

          <div className='concurrency-table-wrap'>
            <Table
              rowKey='model'
              loading={loading}
              columns={modelColumns}
              dataSource={filteredModels}
              pagination={{ pageSize: 20, showSizeChanger: false }}
              empty={<Empty description='无匹配模型' />}
            />
          </div>
        </TabPane>

        <TabPane tab={`用户特例总览 (${userOverrides.length})`} itemKey='users'>
          <div className='concurrency-toolbar'>
            <div className='concurrency-filters'>
              <Input
                className='concurrency-search'
                prefix={<Search size={14} />}
                placeholder='搜索用户或模型'
                value={userSearch}
                onChange={setUserSearch}
                showClear
                style={{ width: 240 }}
              />
              {userModelFilter ? (
                <Tag closable color='grey' onClose={() => setUserModelFilter('')}>
                  {userModelFilter}
                </Tag>
              ) : null}
            </div>
            <Button
              theme='solid'
              className='concurrency-primary-btn'
              icon={<Plus size={15} />}
              onClick={() => openAddUserOverride(null, userModelFilter, null)}
            >
              添加用户特例
            </Button>
          </div>

          <div className='concurrency-table-wrap'>
            <Table
              rowKey='id'
              loading={loading}
              columns={userColumns}
              dataSource={filteredUsers}
              pagination={{ pageSize: 20, showSizeChanger: false }}
              empty={<Empty description='暂无用户特例' />}
            />
          </div>
        </TabPane>
      </Tabs>

      <Modal
        title='新增模型规则'
        visible={modelModalOpen}
        confirmLoading={modelSaving}
        okText='保存'
        cancelText='取消'
        okButtonProps={{ className: 'concurrency-primary-btn' }}
        onOk={() => saveModelLimit(modelForm, { closeModal: true })}
        onCancel={() => setModelModalOpen(false)}
      >
        <div className='concurrency-modal-form'>
          <label className='concurrency-modal-field'>
            <span>模型 ID</span>
            <Input
              value={modelForm.model}
              placeholder='例如：video-depth-anything-small-beeftv'
              onChange={v => setModelForm(prev => ({ ...prev, model: v }))}
            />
          </label>
          <div className='concurrency-modal-grid'>
            <label className='concurrency-modal-field'>
              <span>外部并发（0 跟随默认）</span>
              <InputNumber
                value={modelForm.max_concurrent}
                placeholder='跟随默认'
                min={0}
                max={MAX_CONCURRENT_LIMIT}
                precision={0}
                style={{ width: '100%' }}
                onChange={v =>
                  setModelForm(prev => ({
                    ...prev,
                    max_concurrent: parseDraftInt(v, MAX_CONCURRENT_LIMIT),
                  }))
                }
              />
            </label>
            <label className='concurrency-modal-field'>
              <span>外部 RPM（次/分，0 跟随默认）</span>
              <InputNumber
                value={modelForm.request_rpm}
                placeholder='跟随默认'
                min={0}
                max={MAX_RATE_LIMIT}
                precision={0}
                style={{ width: '100%' }}
                onChange={v =>
                  setModelForm(prev => ({
                    ...prev,
                    request_rpm: parseDraftInt(v, MAX_RATE_LIMIT),
                  }))
                }
              />
            </label>
          </div>
        </div>
      </Modal>

      <Modal
        title={userForm.lockedUser ? `${userForm.userLabel} 特例` : '添加用户特例'}
        visible={userModalOpen}
        confirmLoading={userSaving}
        okText='保存'
        cancelText='取消'
        okButtonProps={{ className: 'concurrency-primary-btn' }}
        onOk={() =>
          saveUserModelOverride(
            userForm.userId,
            userForm.model,
            userForm.max_concurrent,
            userForm.request_rpm,
            true,
            !userForm.isEdit,
          )
        }
        onCancel={() => setUserModalOpen(false)}
      >
        <div className='concurrency-modal-form'>
          <label className='concurrency-modal-field'>
            <span>用户</span>
            {userForm.lockedUser ? (
              <Input value={userForm.userLabel} disabled />
            ) : (
              <Select
                filter
                remote
                loading={userSearchLoading}
                placeholder='输入用户名或邮箱'
                optionList={userOptions}
                value={userForm.userId}
                onSearch={searchRemoteUsers}
                onChange={v => setUserForm(prev => ({ ...prev, userId: v }))}
                style={{ width: '100%' }}
              />
            )}
          </label>
          <label className='concurrency-modal-field'>
            <span>模型 ID</span>
            <Select
              key={`user-override-model-select:${modelSelectOptionsKey}`}
              filter
              allowCreate
              placeholder='选择或输入模型 ID'
              optionList={modelSelectOptions}
              value={userForm.model || undefined}
              onChange={v => setUserForm(prev => ({ ...prev, model: v || '' }))}
              style={{ width: '100%' }}
            />
          </label>
          <div className='concurrency-modal-grid'>
            <label className='concurrency-modal-field'>
              <span>外部并发（0 跟随上级）</span>
              <InputNumber
                value={userForm.max_concurrent}
                placeholder='跟随上级'
                min={0}
                max={MAX_CONCURRENT_LIMIT}
                precision={0}
                style={{ width: '100%' }}
                onChange={v =>
                  setUserForm(prev => ({
                    ...prev,
                    max_concurrent: parseDraftInt(v, MAX_CONCURRENT_LIMIT),
                  }))
                }
              />
            </label>
            <label className='concurrency-modal-field'>
              <span>外部 RPM（0 跟随上级）</span>
              <InputNumber
                value={userForm.request_rpm}
                placeholder='跟随上级'
                min={0}
                max={MAX_RATE_LIMIT}
                precision={0}
                style={{ width: '100%' }}
                onChange={v =>
                  setUserForm(prev => ({
                    ...prev,
                    request_rpm: parseDraftInt(v, MAX_RATE_LIMIT),
                  }))
                }
              />
            </label>
          </div>
        </div>
      </Modal>
    </div>
  );
}
