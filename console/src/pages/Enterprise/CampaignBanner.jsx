import { useLayoutEffect, useRef } from 'react';
import { renderCampaignBanner, enhanceCampaignBanner } from './campaign-banner-content.js';
import './campaign-banner.css';

const markup = { __html: renderCampaignBanner() };

export default function CampaignBanner() {
  const host = useRef(null);
  useLayoutEffect(() => enhanceCampaignBanner(host.current?.firstElementChild), []);
  return <div ref={host} dangerouslySetInnerHTML={markup} />;
}
