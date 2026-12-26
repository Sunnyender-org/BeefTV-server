import React, { forwardRef, useCallback, useEffect, useMemo, useRef } from 'react';
import { Select, withField } from '@douyinfe/semi-ui';

function primitiveSignaturePart(value) {
  if (value === null || value === undefined) return '';
  if (typeof value === 'string' || typeof value === 'number' || typeof value === 'boolean') {
    return String(value);
  }
  return '';
}

function optionSignature(option) {
  if (!option || typeof option !== 'object') return '';
  const valuePart = primitiveSignaturePart(option.value);
  const labelPart =
    primitiveSignaturePart(option.label) || primitiveSignaturePart(option.text);
  const disabledPart = option.disabled ? '1' : '0';
  return `${valuePart}\u0000${labelPart}\u0000${disabledPart}`;
}

function normalizeCreatedValue(option) {
  if (option && typeof option === 'object' && 'value' in option) {
    return option.value;
  }
  return option;
}

/**
 * Wrapper around Semi UI Select for `allowCreate` + controlled `value` + dynamic `optionList`.
 *
 * Semi UI 2.72.2 runs `handleOptionListChange()` (async `setState`) and immediately calls
 * `handleValueChange(props.value)` in `componentDidUpdate`. When `allowCreate` and controlled
 * `value` are both set, `handleValueChange` reads the stale `state.options` (`[]`) and wipes
 * freshly loaded options back to empty ("暂无数据").
 *
 * Remounting only the inner `<Select>` when external options change avoids that race while
 * keeping `withField` (`FormAllowCreateSelect`) mounted so Form values and validation state
 * are never unregistered or cleared.
 */
const AllowCreateSelect = forwardRef(function AllowCreateSelect(
  { allowCreate = true, optionList, onCreate, ...rest },
  ref,
) {
  const createdValuesRef = useRef(new Set());
  const prevExternalSigRef = useRef(null);
  const mountVersionRef = useRef(0);

  const externalOptionSignature = useMemo(() => {
    if (!Array.isArray(optionList) || optionList.length === 0) return '';
    const parts = [];
    for (const option of optionList) {
      if (option && typeof option === 'object' && createdValuesRef.current.has(option.value)) {
        continue;
      }
      parts.push(optionSignature(option));
    }
    return parts.join('\u0001');
  }, [optionList]);

  useEffect(() => {
    if (createdValuesRef.current.size === 0) return;
    const present = new Set(
      Array.isArray(optionList)
        ? optionList
            .filter((option) => option && typeof option === 'object')
            .map((option) => option.value)
        : [],
    );
    for (const value of createdValuesRef.current) {
      if (!present.has(value)) {
        createdValuesRef.current.delete(value);
      }
    }
  }, [optionList]);

  if (prevExternalSigRef.current === null) {
    prevExternalSigRef.current = externalOptionSignature;
  } else if (prevExternalSigRef.current !== externalOptionSignature) {
    prevExternalSigRef.current = externalOptionSignature;
    mountVersionRef.current += 1;
  }

  const handleCreate = useCallback(
    (option) => {
      const value = normalizeCreatedValue(option);
      if (value !== undefined && value !== null && value !== '') {
        createdValuesRef.current.add(value);
      }
      onCreate?.(option);
    },
    [onCreate],
  );

  return (
    <Select
      ref={ref}
      key={mountVersionRef.current}
      allowCreate={allowCreate}
      optionList={optionList}
      onCreate={handleCreate}
      {...rest}
    />
  );
});

AllowCreateSelect.displayName = 'AllowCreateSelect';

export const FormAllowCreateSelect = withField(AllowCreateSelect);

export default AllowCreateSelect;
