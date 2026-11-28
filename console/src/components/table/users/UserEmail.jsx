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

import React from 'react';
import { Typography } from '@douyinfe/semi-ui';

const UserEmail = ({ email, t }) => {
  const value = typeof email === 'string' ? email.trim() : '';
  return (
    <Typography.Text
      size='small'
      type={value ? 'secondary' : 'tertiary'}
      copyable={value ? { content: value } : false}
      style={{ overflowWrap: 'anywhere', whiteSpace: 'normal' }}
    >
      {value || t('未设置邮箱')}
    </Typography.Text>
  );
};

export default UserEmail;
