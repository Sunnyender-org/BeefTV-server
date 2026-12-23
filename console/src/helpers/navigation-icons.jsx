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

import {
  LayoutDashboard,
  TerminalSquare,
  MessageSquare,
  Key,
  BarChart3,
  Image as ImageIcon,
  CheckSquare,
  CreditCard,
  Layers,
  Gift,
  HandHeart,
  User,
  Settings,
  CircleUser,
  Package,
  Server,
  CalendarClock,
  ShieldAlert,
  Sparkles,
  Activity,
  Tags,
  BookOpen,
  ScrollText,
  ListChecks,
  Receipt,
  PieChart,
  Cpu,
  Cloud,
  Users,
  Film,
  Gauge,
} from 'lucide-react';

// 获取侧边栏Lucide图标组件
export function getLucideIcon(key, selected = false) {
  const size = 16;
  const strokeWidth = 2;
  const SELECTED_COLOR = 'var(--semi-color-primary)';
  const iconColor = selected ? SELECTED_COLOR : 'currentColor';
  const commonProps = {
    size,
    strokeWidth,
    className: `transition-colors duration-200 ${selected ? 'transition-transform duration-200 scale-105' : ''}`,
  };

  // 根据不同的key返回不同的图标
  switch (key) {
    case 'detail':
      return <LayoutDashboard {...commonProps} color={iconColor} />;
    case 'playground':
      return <TerminalSquare {...commonProps} color={iconColor} />;
    case 'chat':
      return <MessageSquare {...commonProps} color={iconColor} />;
    case 'token':
      return <Key {...commonProps} color={iconColor} />;
    case 'log':
      return <BarChart3 {...commonProps} color={iconColor} />;
    case 'midjourney':
      return <ImageIcon {...commonProps} color={iconColor} />;
    case 'task':
      return <CheckSquare {...commonProps} color={iconColor} />;
    case 'compute':
      return <Cpu {...commonProps} color={iconColor} />;
    case 'topup':
      return <CreditCard {...commonProps} color={iconColor} />;
    case 'membership':
      return <Sparkles {...commonProps} color={iconColor} />;
    case 'cloud_space':
      return <Cloud {...commonProps} color={iconColor} />;
    case 'team':
      return <Users {...commonProps} color={iconColor} />;
    case 'invitation':
      return <HandHeart {...commonProps} color={iconColor} />;
    case 'channel':
      return <Layers {...commonProps} color={iconColor} />;
    case 'concurrency':
      return <Gauge {...commonProps} color={iconColor} />;
    case 'risk':
      return <ShieldAlert {...commonProps} color={iconColor} />;
    case 'redemption':
      return <Gift {...commonProps} color={iconColor} />;
    case 'user':
    case 'personal':
      return <User {...commonProps} color={iconColor} />;
    case 'models':
      return <Package {...commonProps} color={iconColor} />;
    case 'deployment':
      return <Server {...commonProps} color={iconColor} />;
    case 'subscription':
      return <CalendarClock {...commonProps} color={iconColor} />;
    case 'business':
      return <BarChart3 {...commonProps} color={iconColor} />;
    case 'admin_data':
      return <PieChart {...commonProps} color={iconColor} />;
    case 'admin_showcase':
      return <Film {...commonProps} color={iconColor} />;
    case 'admin_log':
      return <ScrollText {...commonProps} color={iconColor} />;
    case 'admin_task':
      return <ListChecks {...commonProps} color={iconColor} />;
    case 'admin_topup':
      return <Receipt {...commonProps} color={iconColor} />;
    case 'setting':
      return <Settings {...commonProps} color={iconColor} />;
    case 'status':
      return <Activity {...commonProps} color={iconColor} />;
    case 'pricing':
      return <Tags {...commonProps} color={iconColor} />;
    case 'docs':
      return <BookOpen {...commonProps} color={iconColor} />;
    default:
      return <CircleUser {...commonProps} color={iconColor} />;
  }
}
