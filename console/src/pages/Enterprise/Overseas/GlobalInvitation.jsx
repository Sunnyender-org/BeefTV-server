import './enterprise-invitation.css';
import { API } from './runtime';
import {
  InvitationWorkspace,
  ENTERPRISE_INVITATION_COPY,
} from '../../GlobalConsole/GlobalInvitation';

export default function GlobalInvitation() {
  return <InvitationWorkspace copy={ENTERPRISE_INVITATION_COPY} api={API} />;
}
