import React, { useState } from 'react';
import AdminPlansTab from './AdminPlansTab';
import AdminTeamsTab from './AdminTeamsTab';
import AdminCloudSyncTab from './AdminCloudSyncTab';
import './beeftv-admin-hub.css';

const TABS = [
  { key: 'plans', label: '套餐配置' },
  { key: 'teams', label: '团队与空间总览' },
  { key: 'cloud_sync', label: '云同步控制与监控' },
];

export default function BeefTVAdminHub() {
  const [activeTab, setActiveTab] = useState('plans');

  return (
    <div className='btv-admin-hub'>
      <header className='btv-admin-hub-header'>
        <div>
          <h1>会员与云同步</h1>
          <p>统一管理 Free / Pro / Studio 套餐价格与配额、团队云空间及全站云同步运行开关。</p>
        </div>
      </header>

      <div className='btv-admin-tabs-row'>
        <div className='btv-admin-segmented' role='tablist' aria-label='会员与云同步后台分区'>
          {TABS.map((tab) => (
            <button
              key={tab.key}
              type='button'
              role='tab'
              aria-selected={activeTab === tab.key}
              className={activeTab === tab.key ? 'is-selected' : ''}
              onClick={() => setActiveTab(tab.key)}
            >
              {tab.label}
            </button>
          ))}
        </div>
      </div>

      {activeTab === 'plans' && <AdminPlansTab />}
      {activeTab === 'teams' && <AdminTeamsTab />}
      {activeTab === 'cloud_sync' && <AdminCloudSyncTab />}
    </div>
  );
}
