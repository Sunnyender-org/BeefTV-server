import { useTranslation } from 'react-i18next';
import './global-trial.css';
import React, { useEffect, useState } from 'react';
import {
  Button,
  Modal,
  Switch,
  Table,
  Tag,
  Space,
  Typography,
  Input,
} from '@douyinfe/semi-ui';
import { API } from '../../helpers/api';
import { showError, showSuccess } from '../../helpers/utils';
async function read(id) {
  const r = await API.get(`/api/user/${id}/tester`, {
    params: {
      refresh: Date.now(),
    },
  });
  if (!r.data.success) throw new Error(r.data.message || '读取失败');
  return r.data.data;
}
export function TrialEnableModal({ visible, onCancel, user, onSuccess }) {
  const { t } = useTranslation();
  const [state, setState] = useState(null),
    [busy, setBusy] = useState(false),
    [error, setError] = useState('');
  async function refresh() {
    try {
      setState(await read(user.id));
      setError('');
    } catch (e) {
      setError(e.message);
    }
  }
  useEffect(() => {
    setState(null);
    if (visible && user?.id) refresh();
  }, [visible, user?.id]);
  async function act(action, confirmRelated) {
    setBusy(true);
    try {
      const r = await API.post(`/api/user/${user.id}/tester`, {
        action,
        confirm_related: !!confirmRelated,
      });
      if (!r.data.success) {
        if (
          action === 'enroll' &&
          !confirmRelated &&
          r.data.data?.related?.length
        ) {
          setState(r.data.data);
          askRelatedConfirm(r.data.data.related);
          return;
        }
        throw new Error(r.data.message || '操作失败');
      }
      setState(r.data.data);
      onSuccess?.();
    } catch (e) {
      setError(e.message);
    } finally {
      setBusy(false);
    }
  }
  function askRelatedConfirm(items) {
    Modal.confirm({
      title: t('发现关联账号'),
      content: (
        <div>
          <p>
            {t(
              '这些账号和当前账号同一网络，或邮箱、名字相近。确定还要发放 $10 吗？',
            )}
          </p>
          <RelatedAccountList items={items} t={t} />
        </div>
      ),
      okText: t('仍然发放 $10'),
      cancelText: t('取消'),
      onOk: () => act('enroll', true),
    });
  }
  return (
    <Modal
      title='海外测试额度'
      visible={visible}
      onCancel={onCancel}
      footer={null}
      width={480}
    >
      <Space
        vertical
        align='start'
        spacing={16}
        style={{
          width: '100%',
        }}
      >
        <Typography.Text strong>
          {user?.username || '用户'} {t('· ID')} {user?.id}
        </Typography.Text>
        <Typography.Text type='tertiary'>{user?.email}</Typography.Text>
        {error && (
          <p role='alert'>
            {error} <Button onClick={refresh}>{t('重试读取')}</Button>
          </p>
        )}
        {!state ? (
          <p>{t('正在读取开通状态…')}</p>
        ) : state.enrolled ? (
          <>
            <Tag color='green'>{t('已开通')}</Tag>
            <p>
              {t('海外累计消费 $')}
              {state.spent.toFixed(2)} {t('· 已到账 $')}
              {state.granted}
            </p>
            <p>{t('首笔已发放，不会重复开通或重复赠送。')}</p>
            <Table
              size='small'
              rowKey='at'
              pagination={false}
              dataSource={state.records}
              columns={[
                {
                  title: '发放条件',
                  dataIndex: 'at',
                  render: (v) => (v ? `消费满 $${v}` : '首次开通'),
                },
                {
                  title: '海外到账',
                  dataIndex: 'amount',
                  render: (v) => `$${v}`,
                },
                {
                  title: '时间',
                  dataIndex: 'time',
                  render: (v) => new Date(v).toLocaleString(),
                },
              ]}
            />
            <RelatedAccountList items={state.related} t={t} />
            <Space>
              {state.pending && (
                <Button loading={busy} onClick={() => act('settle')}>
                  {t('重试缺失奖励')}
                </Button>
              )}
              <Button
                disabled={state.granted >= 10}
                loading={busy}
                onClick={() => act(state.paused ? 'resume' : 'pause')}
              >
                {state.paused ? '恢复后续发放' : '暂停后续发放'}
              </Button>
            </Space>
            <Typography.Text type='tertiary'>
              {t('已到账额度保留。')}
            </Typography.Text>
          </>
        ) : (
          <>
            <p>{t('确认已核对 Discord Claim 工单及账户信息。')}</p>
            <div className='trial-admin-confirm'>
              <p>
                {t('立即向')}
                <b>{t('海外美元钱包')}</b>
                {t('发放')} <b>$10</b>
              </p>
              <p>{t('每个账号仅发放一次 $10，不再按消费追加额度。')}</p>
              <p>
                {t('总计')}
                <b>$10</b>
                {t('。国内钱包不受影响。')}
              </p>
            </div>
            <RelatedAccountList items={state.related} t={t} />
            <Button
              theme='solid'
              loading={busy}
              disabled={!state.enabled}
              onClick={() => {
                if (state.related?.length) {
                  askRelatedConfirm(state.related);
                  return;
                }
                act('enroll');
              }}
            >
              {t('确认开通并发放 $10')}
            </Button>
            {!state.enabled && <p>{t('活动已暂停，请先在运营设置开启。')}</p>}
          </>
        )}
      </Space>
    </Modal>
  );
}
export default function GlobalTrialAdmin() {
  const { t } = useTranslation();
  const [enabled, setEnabled] = useState(false),
    [invite, setInvite] = useState(''),
    [busy, setBusy] = useState(false),
    [loaded, setLoaded] = useState(false),
    [manage, setManage] = useState(false),
    [items, setItems] = useState([]),
    [page, setPage] = useState(1),
    [total, setTotal] = useState(0),
    [user, setUser] = useState(null);
  async function load() {
    try {
      const r = await API.get('/api/option/');
      if (!r.data.success) throw new Error(r.data.message);
      const map = Object.fromEntries(r.data.data.map((o) => [o.key, o.value]));
      setEnabled(map.GlobalTesterEnabled === 'true');
      setInvite(map.GlobalTesterInviteURL || '');
      setLoaded(true);
    } catch (e) {
      showError(e.message);
    }
  }
  useEffect(() => {
    load();
  }, []);
  async function list(p = page) {
    try {
      const r = await API.get('/api/user/testers', {
        params: {
          page: p,
          refresh: Date.now(),
        },
      });
      if (!r.data.success) throw new Error(r.data.message);
      setItems(r.data.data.items);
      setTotal(r.data.data.total);
      setPage(p);
    } catch (e) {
      showError(e.message);
    }
  }
  async function save() {
    setBusy(true);
    try {
      const fields = [
        ['GlobalTesterInviteURL', invite.trim()],
        ['GlobalTesterEnabled', String(enabled)],
      ];
      if (!enabled) fields.reverse();
      for (const [key, value] of fields) {
        const r = await API.put('/api/option/', {
          key,
          value,
        });
        if (!r.data.success) throw new Error(r.data.message || '保存失败');
      }
      showSuccess('海外内测配置已保存');
    } catch (e) {
      showError(e.message);
    } finally {
      setBusy(false);
    }
  }
  return (
    <div id='trial-operations'>
      <Typography.Title heading={5}>{t('海外内测额度')}</Typography.Title>
      <Space
        vertical
        align='start'
        spacing={16}
        style={{
          width: '100%',
        }}
      >
        <Space>
          <Typography.Text>{t('自动发放')}</Typography.Text>
          <Switch checked={enabled} onChange={setEnabled} disabled={!loaded} />
        </Space>
        <label
          style={{
            width: '100%',
            maxWidth: 600,
          }}
        >
          {t('Discord 邀请链接')}
          <Input
            aria-label='Discord 邀请链接'
            value={invite}
            onChange={setInvite}
            placeholder='https://discord.gg/…'
            disabled={!loaded}
          />
        </label>
        <Typography.Text type='tertiary'>
          {t('链接失效时在此更新。留空时前端暂停显示 Discord 跳转。')}
        </Typography.Text>
        <Space>
          <Button
            theme='solid'
            loading={busy}
            disabled={!loaded}
            onClick={save}
          >
            {t('保存内测配置')}
          </Button>
          <Button
            onClick={() => {
              setManage(!manage);
              if (!manage) list(1);
            }}
          >
            {t('管理参与用户')}
          </Button>
          <a href='/console/user'>{t('前往用户管理')}</a>
        </Space>
        <Typography.Text>
          {t(
            '每个账号仅发放一次 $10，只进入海外美元钱包。已到账的历史额度保留。',
          )}
        </Typography.Text>
      </Space>
      {manage && (
        <Table
          style={{
            marginTop: 20,
          }}
          size='small'
          rowKey='user_id'
          dataSource={items}
          pagination={{
            currentPage: page,
            pageSize: 50,
            total,
            onPageChange: list,
          }}
          columns={[
            {
              title: '用户 ID',
              dataIndex: 'user_id',
            },
            {
              title: '状态',
              dataIndex: 'paused',
              render: (v) => (v ? '已暂停' : '已开通'),
            },
            {
              title: '开通时间',
              dataIndex: 'created_at',
              render: (v) => new Date(v * 1000).toLocaleString(),
            },
            {
              title: '操作',
              render: (_, r) => (
                <Button
                  onClick={async () => {
                    try {
                      setUser({
                        id: r.user_id,
                      });
                    } catch (e) {
                      showError(e.message);
                    }
                  }}
                >
                  {t('进度与发放记录')}
                </Button>
              ),
            },
          ]}
        />
      )}
      <TrialEnableModal
        visible={!!user}
        onCancel={() => setUser(null)}
        user={user}
        onSuccess={async () => {
          list();
        }}
      />
    </div>
  );
}

function RelatedAccountList({ items, t }) {
  if (!items?.length) {
    return null;
  }
  return (
    <div className='trial-related'>
      <p>{t('同一网络或名字相近的账号')}</p>
      <ul>
        {items.map((item) => {
          const marks = [
            item.enrolled
              ? `${t('已开通内测')}${item.granted ? ` $${item.granted}` : ''}`
              : t('未开通内测'),
            item.status === 2 ? t('已停用') : '',
            item.same_network ? t('同一网络') : '',
            item.same_name ? t('名字相近') : '',
          ].filter(Boolean);
          return (
            <li key={item.user_id}>
              <span>
                {item.email || item.username} {t('· ID')} {item.user_id}
              </span>
              <span>{marks.join(' · ')}</span>
            </li>
          );
        })}
      </ul>
    </div>
  );
}
