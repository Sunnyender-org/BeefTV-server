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

export const OPENAI_PRICING_GROUPS = ['gpt-plus', 'gpt-pro'];
export const ANTHROPIC_PRICING_GROUPS = [
  'claude 特惠',
  'claude-vip',
  'claude max',
];

const hasOwn = (obj, key) => Object.prototype.hasOwnProperty.call(obj, key);

const normalize = (value) =>
  String(value || '')
    .trim()
    .toLowerCase();

const normalizeGroupList = (groups) =>
  Array.isArray(groups)
    ? groups.filter((group) => typeof group === 'string' && group)
    : null;

const filterToMapKeys = (groups, map) => {
  if (!map || Object.keys(map).length === 0) {
    return groups;
  }
  return groups.filter((group) => hasOwn(map, group));
};

const filterToModelEnableGroups = (groups, record) => {
  const enableGroups = normalizeGroupList(record?.enable_groups);
  if (!enableGroups || enableGroups.length === 0) {
    return groups;
  }
  if (enableGroups.includes('all')) {
    return groups;
  }
  return groups.filter((group) => enableGroups.includes(group));
};

export const getModelPricingPolicyGroups = (record, vendor) => {
  const vendorName = normalize(vendor?.name || record?.vendor_name);
  const modelName = normalize(record?.model_name);

  if (
    vendorName.includes('openai') ||
    /^(gpt|chatgpt|codex|dall-e|o[0-9])/.test(modelName)
  ) {
    return OPENAI_PRICING_GROUPS;
  }

  if (vendorName.includes('anthropic') || modelName.startsWith('claude')) {
    return ANTHROPIC_PRICING_GROUPS;
  }

  return null;
};

const sortGroupsByRatio = (groups, groupRatio) =>
  [...groups].sort((left, right) => {
    const leftRatio = Number(groupRatio?.[left]);
    const rightRatio = Number(groupRatio?.[right]);
    const leftFinite = Number.isFinite(leftRatio);
    const rightFinite = Number.isFinite(rightRatio);
    if (leftFinite && rightFinite && leftRatio !== rightRatio) {
      return leftRatio - rightRatio;
    }
    if (leftFinite !== rightFinite) {
      return leftFinite ? -1 : 1;
    }
    return String(left).localeCompare(String(right), 'zh');
  });

export const getModelPricingAvailableGroups = ({
  record,
  groupRatio,
  usableGroup,
} = {}) => {
  const enableGroups = normalizeGroupList(record?.enable_groups);
  const source =
    enableGroups &&
    enableGroups.length > 0 &&
    !enableGroups.includes('all')
      ? enableGroups
      : Object.keys(
          usableGroup && Object.keys(usableGroup).length > 0
            ? usableGroup
            : groupRatio || {},
        );

  return sortGroupsByRatio(
    filterToMapKeys(
      filterToMapKeys(
        source.filter((group) => group && group !== 'all'),
        groupRatio,
      ),
      usableGroup,
    ),
    groupRatio,
  );
};

export const getModelPricingCandidateGroups = ({
  record,
  vendor,
  groupRatio,
  usableGroup,
} = {}) => {
  const policyGroups = getModelPricingPolicyGroups(record, vendor);
  if (!policyGroups || policyGroups.length === 0) {
    return getModelPricingAvailableGroups({
      record,
      groupRatio,
      usableGroup,
    });
  }

  return filterToMapKeys(
    filterToMapKeys(
      filterToModelEnableGroups(policyGroups, record),
      groupRatio,
    ),
    usableGroup,
  );
};

export const isModelPricingGroupAvailable = ({
  record,
  group,
  groupRatio,
  usableGroup,
} = {}) => {
  if (!group || group === 'all') return false;

  const enableGroups = normalizeGroupList(record?.enable_groups);
  if (
    enableGroups &&
    enableGroups.length > 0 &&
    !enableGroups.includes('all') &&
    !enableGroups.includes(group)
  ) {
    return false;
  }

  if (
    groupRatio &&
    Object.keys(groupRatio).length > 0 &&
    !hasOwn(groupRatio, group)
  ) {
    return false;
  }

  if (
    usableGroup &&
    Object.keys(usableGroup).length > 0 &&
    !hasOwn(usableGroup, group)
  ) {
    return false;
  }

  return true;
};

const getModelPricingExtraGroups = ({
  brandedGroups,
  record,
  groupRatio,
  usableGroup,
} = {}) => {
  const enableGroups = normalizeGroupList(record?.enable_groups);
  if (
    !enableGroups ||
    enableGroups.length === 0 ||
    enableGroups.includes('all')
  ) {
    return [];
  }

  const brandedGroupSet = new Set(brandedGroups || []);
  return enableGroups.filter(
    (group) =>
      !brandedGroupSet.has(group) &&
      isModelPricingGroupAvailable({
        record,
        group,
        groupRatio,
        usableGroup,
      }),
  );
};

export const getModelPricingDisplayGroups = ({
  brandedGroups,
  selectedGroup,
  record,
  groupRatio,
  usableGroup,
} = {}) => {
  if (!Array.isArray(brandedGroups)) return null;

  const baseGroups = brandedGroups.filter(
    (group) => typeof group === 'string' && group,
  );
  const displayGroups = [
    ...baseGroups,
    ...getModelPricingExtraGroups({
      brandedGroups: baseGroups,
      record,
      groupRatio,
      usableGroup,
    }),
  ];

  if (!selectedGroup || selectedGroup === 'all') {
    return {
      candidateGroups: displayGroups,
      visibleGroups: displayGroups,
    };
  }

  if (baseGroups.includes(selectedGroup)) {
    return {
      candidateGroups: displayGroups,
      visibleGroups: [selectedGroup],
    };
  }

  if (
    isModelPricingGroupAvailable({
      record,
      group: selectedGroup,
      groupRatio,
      usableGroup,
    })
  ) {
    const candidateGroups = displayGroups.includes(selectedGroup)
      ? displayGroups
      : [...displayGroups, selectedGroup];

    return {
      candidateGroups,
      visibleGroups: [selectedGroup],
    };
  }

  return {
    candidateGroups: baseGroups,
    visibleGroups: [],
  };
};

export const getModelPricingGroupTone = (group) => {
  const normalizedGroup = normalize(group);
  if (normalizedGroup.includes('max')) {
    return 'max';
  }
  if (
    normalizedGroup === 'gpt-plus' ||
    normalizedGroup.includes('特惠') ||
    normalizedGroup.includes('残血')
  ) {
    return 'plus';
  }
  return 'pro';
};

export const pickModelPricingGroup = ({
  selectedGroup,
  groupRatio,
  candidateGroups,
  enableGroups,
} = {}) => {
  const ratioMap = groupRatio || {};
  const scopedGroups =
    Array.isArray(candidateGroups) && candidateGroups.length > 0
      ? candidateGroups.filter((group) => typeof group === 'string' && group)
      : null;
  const selectedGroupAllowed =
    !scopedGroups ||
    selectedGroup === 'all' ||
    scopedGroups.includes(selectedGroup);

  let usedGroup = selectedGroupAllowed ? selectedGroup : 'all';
  let usedGroupRatio =
    selectedGroupAllowed && selectedGroup !== 'all'
      ? ratioMap[selectedGroup]
      : undefined;

  if (selectedGroup === 'all' || usedGroupRatio === undefined) {
    let minRatio = Number.POSITIVE_INFINITY;
    const selectableGroups =
      scopedGroups ||
      (Array.isArray(enableGroups) && enableGroups.length > 0
        ? enableGroups
        : []);

    selectableGroups.forEach((group) => {
      const ratio = ratioMap[group];
      if (ratio !== undefined && ratio < minRatio) {
        minRatio = ratio;
        usedGroup = group;
        usedGroupRatio = ratio;
      }
    });
  }

  return {
    usedGroup,
    usedGroupRatio: usedGroupRatio === undefined ? 1 : usedGroupRatio,
  };
};
