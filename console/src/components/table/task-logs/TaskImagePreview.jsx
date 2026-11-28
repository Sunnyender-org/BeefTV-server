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

import React, { useState } from 'react';
import { ImagePreview } from '@douyinfe/semi-ui';
import { useTranslation } from 'react-i18next';

export default function TaskImagePreview({ src }) {
  const [visible, setVisible] = useState(false);
  const { t } = useTranslation();
  return (
    <span onClick={(event) => event.stopPropagation()}>
      <button
        type='button'
        style={{
          border: 0,
          padding: 0,
          background: 'transparent',
          color: 'var(--semi-color-link)',
          cursor: 'pointer',
        }}
        onClick={(event) => {
          event.stopPropagation();
          setVisible(true);
        }}
      >
        {t('查看图片')}
      </button>
      {visible && (
        <ImagePreview
          src={src}
          visible={visible}
          onVisibleChange={setVisible}
        />
      )}
    </span>
  );
}
