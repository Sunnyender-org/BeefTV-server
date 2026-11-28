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

import { useState, useCallback } from 'react';

const KEY = 'default_collapse_sidebar';

export const useSidebarCollapsed = ({ fixedExpanded = false } = {}) => {
  const [collapsed, setCollapsed] = useState(
    () => !fixedExpanded && localStorage.getItem(KEY) === 'true',
  );

  const toggle = useCallback(() => {
    if (fixedExpanded) return;
    setCollapsed((prev) => {
      const next = !prev;
      localStorage.setItem(KEY, next.toString());
      return next;
    });
  }, [fixedExpanded]);

  const set = useCallback((value) => {
    if (fixedExpanded) return;
    setCollapsed(value);
    localStorage.setItem(KEY, value.toString());
  }, [fixedExpanded]);

  return [fixedExpanded ? false : collapsed, toggle, set];
};
