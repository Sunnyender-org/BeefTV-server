const BEEFTV_PAYMENT_METHOD_LABELS = {
  wechat_native: '微信支付',
  alipay_direct: '支付宝',
  anyway_card: 'Card (Visa / Mastercard)',
};

const BEEFTV_LIMIT_REASON_LABELS = {
  sync_quota_exceeded: '云空间容量已满（413）',
  sync_member_storage_quota_exceeded: '成员云空间子上限已满（413）',
  sync_download_quota_exceeded: '本月下载流量已用尽（429）',
};

const BEEFTV_DIRECTION_LABELS = {
  to_team: '个人转入团队',
  to_personal: '团队转回个人',
};

const formatCloudBytes = (bytes) => {
  const n = Number(bytes);
  if (!Number.isFinite(n) || n <= 0) return '0 B';
  const kb = 1024;
  const mb = kb * 1024;
  const gb = mb * 1024;
  const tb = gb * 1024;
  const trim = (val, digits) => val.toFixed(digits).replace(/\.?0+$/, '');
  if (n >= tb) return `${trim(n / tb, 2)} TB`;
  if (n >= gb) return `${trim(n / gb, 2)} GB`;
  if (n >= mb) return `${trim(n / mb, 1)} MB`;
  if (n >= kb) return `${trim(n / kb, 1)} KB`;
  return `${Math.round(n)} B`;
};

export const resolveBeefTVLogTypeBadge = (type, other, t = (s) => s) => {
  const category = other?.category;
  if (!category) return null;
  if (type === 1 && category === 'beeftv_membership_purchase') {
    return { color: 'blue', label: t('会员购买') };
  }
  if (type === 3) {
    switch (category) {
      case 'beeftv_cloud_sync':
        return { color: 'indigo', label: t('云空间') };
      case 'beeftv_cloud_sync_limit':
        return { color: 'amber', label: t('云空间限额') };
      case 'beeftv_team':
        return { color: 'orange', label: t('团队管理') };
      case 'beeftv_membership':
        return { color: 'purple', label: t('会员管理') };
      default:
        return null;
    }
  }
  return null;
};

export const formatBeefTVMembershipPurchaseAmount = (record, other) => {
  if (
    record?.type !== 1 ||
    other?.category !== 'beeftv_membership_purchase'
  ) {
    return null;
  }
  const currency = String(other?.currency || 'CNY').trim().toUpperCase();
  if (currency === 'USD') {
    const usdStr = String(other?.amount_usd || '').trim();
    const usdNum = Number(usdStr);
    if (usdStr && Number.isFinite(usdNum) && usdNum > 0) {
      return `$${usdNum.toFixed(2)}`;
    }
    const minor = Number(other?.amount_minor ?? other?.amount_fen);
    if (Number.isFinite(minor) && minor > 0) {
      return `$${(minor / 100).toFixed(2)}`;
    }
    return null;
  }
  const fen = Number(other?.amount_fen);
  if (!Number.isFinite(fen) || fen <= 0) {
    return null;
  }
  return `¥${(fen / 100).toFixed(2)}`;
};

export const buildBeefTVLogExpandItems = (record, other, t = (s) => s) => {
  const category = other?.category;
  if (
    category !== 'beeftv_membership_purchase' &&
    category !== 'beeftv_cloud_sync' &&
    category !== 'beeftv_cloud_sync_limit' &&
    category !== 'beeftv_team' &&
    category !== 'beeftv_membership'
  ) {
    return [];
  }

  const items = [];
  const pushIf = (key, value) => {
    if (value !== undefined && value !== null && String(value).trim() !== '') {
      items.push({ key: t(key), value: String(value) });
    }
  };

  if (category === 'beeftv_membership_purchase') {
    pushIf('订单号', other.trade_no);
    pushIf('套餐', other.plan_name || other.plan_code);
    const payLabel =
      BEEFTV_PAYMENT_METHOD_LABELS[other.payment_method] ||
      other.payment_method;
    pushIf('支付方式', payLabel);
    const amountText = formatBeefTVMembershipPurchaseAmount(record, other);
    pushIf('实付金额', amountText);
    if (other.team_public_id) {
      pushIf(
        '归属空间',
        other.team_name
          ? `${other.team_name}（${other.team_public_id}）`
          : other.team_public_id,
      );
    } else {
      pushIf('归属空间', t('个人空间'));
    }
    if (Number(other.add_seats) > 0) {
      pushIf('增购席位', `${Number(other.add_seats)} ${t('席')}`);
    }
    return items;
  }

  if (other.team_public_id) {
    pushIf(
      '归属空间',
      other.team_name
        ? `${other.team_name}（${other.team_public_id}）`
        : other.team_public_id,
    );
  } else if (other.space_type === 'personal') {
    pushIf('归属空间', t('个人空间'));
  }

  if (Number(other.target_user_id) > 0) {
    pushIf('目标用户 ID', `#${Number(other.target_user_id)}`);
  }

  if (category === 'beeftv_cloud_sync' || category === 'beeftv_cloud_sync_limit') {
    pushIf('画布 ID', other.canvas_id);
    if (Number(other.cloud_revision) > 0) {
      pushIf('版本', `v${Number(other.cloud_revision)}`);
    }
    const errCode = other.error_code || other.code;
    if (errCode) {
      pushIf(
        '拦截原因',
        BEEFTV_LIMIT_REASON_LABELS[errCode] || errCode,
      );
    }
    const limitBytes = Number(other.quota_bytes || other.monthly_limit_bytes || 0);
    if (limitBytes > 0) {
      const usedStr = formatCloudBytes(other.used_bytes);
      const limitStr = formatCloudBytes(limitBytes);
      const reqBytes = Number(other.requested_bytes || 0);
      const usageLine =
        reqBytes > 0
          ? `${usedStr} / ${limitStr}（${t('本次请求')} ${formatCloudBytes(reqBytes)}）`
          : `${usedStr} / ${limitStr}`;
      pushIf('限额用量', usageLine);
    }
    if (other.custom_storage_limit_bytes !== undefined) {
      const bytes = Number(other.custom_storage_limit_bytes || 0);
      pushIf(
        '个人空间覆盖',
        bytes > 0 ? formatCloudBytes(bytes) : t('跟随套餐默认'),
      );
    }
    if (other.device_name) {
      pushIf('操作设备', other.device_name);
    }
    const purgedCanvases = Number(
      other.purged_canvases ?? other.purged_trash_canvases ?? 0,
    );
    const freedBlobs = Number(
      other.freed_blobs ?? other.deleted_cos_blobs ?? 0,
    );
    if (purgedCanvases > 0 || freedBlobs > 0) {
      const freedBytes = Number(other.freed_bytes || 0);
      const suffix =
        freedBytes > 0 ? `，${t('释放')} ${formatCloudBytes(freedBytes)}` : '';
      pushIf(
        '清理明细',
        `${purgedCanvases} ${t('个画布')} / ${freedBlobs} ${t('个素材')}${suffix}`,
      );
    }
    return items;
  }

  if (other.plan_code) {
    pushIf('套餐', other.plan_code);
  }
  if (other.role) {
    pushIf('角色', other.role);
  }
  if (other.status) {
    pushIf('状态', other.status);
  }
  if (other.direction) {
    pushIf('划拨方向', BEEFTV_DIRECTION_LABELS[other.direction] || other.direction);
  }
  if (other.amount_cny) {
    pushIf('划拨金额', `¥${other.amount_cny}`);
  }
  if (other.storage_limit_bytes !== undefined) {
    const bytes = Number(other.storage_limit_bytes || 0);
    pushIf('成员空间上限', bytes > 0 ? formatCloudBytes(bytes) : t('不限制'));
  }
  if (Number(other.invite_id) > 0) {
    pushIf('邀请 ID', `#${Number(other.invite_id)}`);
  }
  if (other.note) {
    pushIf('备注', other.note);
  }
  return items;
};
