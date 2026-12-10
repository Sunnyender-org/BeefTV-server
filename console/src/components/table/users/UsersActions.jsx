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
import { Button } from '@douyinfe/semi-ui';

const UsersActions = ({
  setShowAddUser,
  selectedUsers = [],
  onGrantRechargeDiscount,
  dedicatedBeefTV = false,
  t,
}) => {
  const handleAddUser = () => {
    setShowAddUser(true);
  };

  return (
    <div className='flex gap-2 w-full md:w-auto order-2 md:order-1'>
      <Button className='w-full md:w-auto' onClick={handleAddUser} size='small'>
        {t('添加用户')}
      </Button>
      {!dedicatedBeefTV && (
        <Button
          className='w-full md:w-auto'
          size='small'
          disabled={!selectedUsers.length}
          onClick={onGrantRechargeDiscount}
        >
          {t('发放永久 8 折')}
        </Button>
      )}
    </div>
  );
};

export default UsersActions;
